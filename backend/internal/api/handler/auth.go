package handler

import (
	"encoding/base32"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/johnwmail/e2mail/backend/internal/api/middleware"
	"github.com/johnwmail/e2mail/backend/internal/auth"
	"github.com/johnwmail/e2mail/backend/internal/config"
	"github.com/johnwmail/e2mail/backend/internal/crypto"
	"github.com/johnwmail/e2mail/backend/internal/imap"
	"github.com/johnwmail/e2mail/backend/internal/ldap"
	"github.com/johnwmail/e2mail/backend/internal/session"
	"github.com/johnwmail/e2mail/backend/internal/storage"
	"github.com/johnwmail/e2mail/backend/pkg/response"
)

// AuthHandler 處理登入、登出與身分校驗
type AuthHandler struct {
	store        session.Store
	storage      storage.Store
	poolMgr      *imap.PoolManager
	idleMgr      *imap.IdleManager
	pendingLogin *auth.PendingLoginStore
	cfg          *config.ServerConfig
	sessionTTL   time.Duration
	pwChanger    passwordChanger
	pwLimiter    *auth.AttemptLimiter
	webauthn     *auth.WebAuthnService // nil = passkey 功能停用
}

// passwordChanger 抽象 ldap.Client，方便測試注入
type passwordChanger interface {
	UserDN(email string) (string, error)
	VerifyUserBind(userDN, password string) error
	ChangePassword(userDN, newPassword string) error
}

// NewAuthHandler 初始化 AuthHandler
func NewAuthHandler(store session.Store, storageStore storage.Store, poolMgr *imap.PoolManager, idleMgr *imap.IdleManager, cfg *config.ServerConfig, sessionTTL time.Duration) *AuthHandler {
	if sessionTTL <= 0 {
		sessionTTL = 24 * time.Hour
	}
	return &AuthHandler{
		store:        store,
		storage:      storageStore,
		poolMgr:      poolMgr,
		idleMgr:      idleMgr,
		pendingLogin: auth.NewPendingLoginStore(3 * time.Minute),
		cfg:          cfg,
		sessionTTL:   sessionTTL,
		pwLimiter:    auth.NewAttemptLimiter(),
	}
}

// SetPasswordChanger 注入 LDAP 密碼變更客戶端（LDAP 未啟用時保持 nil）
func (h *AuthHandler) SetPasswordChanger(c passwordChanger) {
	h.pwChanger = c
}

// SetWebAuthnService 注入 passkey service（WEBAUTHN_* 未設定時保持 nil，功能停用）
func (h *AuthHandler) SetWebAuthnService(s *auth.WebAuthnService) {
	h.webauthn = s
}

// webauthnReady 回報 passkey 功能是否可用
func (h *AuthHandler) webauthnReady() bool {
	return h.webauthn != nil && h.cfg != nil && h.cfg.WebAuthn.Ready()
}

// cookieSecure 根據 COOKIE_SECURE 設定決定 Secure flag（預設 true）
// 若 cfg 為 nil 則 fallback 到 r.TLS 判斷，支援反向代理場景
func (h *AuthHandler) cookieSecure(r *http.Request) bool {
	if h.cfg != nil {
		return h.cfg.CookieSecure
	}
	return r.TLS != nil
}

// setSessionCookie 統一設定 session cookie（TTL 與 Secure 由 env 控制）
func (h *AuthHandler) setSessionCookie(w http.ResponseWriter, r *http.Request, sessionID string) {
	http.SetCookie(w, &http.Cookie{
		Name:     "e2Mail_session",
		Value:    sessionID,
		Path:     "/",
		Expires:  time.Now().Add(h.sessionTTL),
		MaxAge:   int(h.sessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   h.cookieSecure(r),
	})
}

// requestIP 回傳可信任嘅客戶端 IP（唔直接讀 RemoteAddr，見 middleware.ClientIP）。
func requestIP(r *http.Request) string {
	return middleware.ClientIP(r)
}

func (h *AuthHandler) loginIPKey(r *http.Request) string {
	return "login:ip:" + requestIP(r)
}

func (h *AuthHandler) loginEmailKey(email string) string {
	return "login:email:" + normalizeEmail(email)
}

func (h *AuthHandler) totpIPKey(r *http.Request) string {
	return "totp:ip:" + requestIP(r)
}

func (h *AuthHandler) totpEmailKey(email string) string {
	return "totp:email:" + normalizeEmail(email)
}

// loginEmailIPKey 以 email + IP 組合計數：攻擊者只可以鎖住自己 IP 嘅組合，
// 唔會影響受害者由其他 IP 正常登入。
func (h *AuthHandler) loginEmailIPKey(r *http.Request, email string) string {
	return "login:emailip:" + normalizeEmail(email) + "|" + requestIP(r)
}

func (h *AuthHandler) loginBlocked(w http.ResponseWriter, r *http.Request, email string) bool {
	if h.pwLimiter.Blocked(h.loginIPKey(r), loginMaxIP, loginFailureWindow) ||
		h.pwLimiter.Blocked(h.loginEmailIPKey(r, email), loginMaxEmailIP, loginFailureWindow) ||
		h.pwLimiter.Blocked(h.loginEmailKey(email), loginMaxEmail, loginEmailWindow) {
		response.Error(w, http.StatusTooManyRequests, "too many failed login attempts, try again later")
		return true
	}
	return false
}

func (h *AuthHandler) totpBlocked(w http.ResponseWriter, r *http.Request, email string) bool {
	if h.pwLimiter.Blocked(h.totpIPKey(r), totpMaxFailures, totpFailureWindow) {
		response.Error(w, http.StatusTooManyRequests, "too many failed 2FA attempts, try again later")
		return true
	}
	if email != "" && h.pwLimiter.Blocked(h.totpEmailKey(email), totpMaxFailures, totpFailureWindow) {
		response.Error(w, http.StatusTooManyRequests, "too many failed 2FA attempts, try again later")
		return true
	}
	return false
}

func (h *AuthHandler) recordLoginFailure(r *http.Request, email string) {
	h.pwLimiter.RecordFailure(h.loginIPKey(r))
	if email != "" {
		h.pwLimiter.RecordFailure(h.loginEmailIPKey(r, email))
		h.pwLimiter.RecordFailure(h.loginEmailKey(email))
	}
}

func (h *AuthHandler) resetLoginFailures(r *http.Request, email string) {
	h.pwLimiter.Reset(h.loginIPKey(r))
	if email != "" {
		h.pwLimiter.Reset(h.loginEmailIPKey(r, email))
		h.pwLimiter.Reset(h.loginEmailKey(email))
	}
}

func (h *AuthHandler) recordTOTPFailure(r *http.Request, email string) {
	h.pwLimiter.RecordFailure(h.totpIPKey(r))
	if email != "" {
		h.pwLimiter.RecordFailure(h.totpEmailKey(email))
	}
}

func (h *AuthHandler) resetTOTPFailures(r *http.Request, email string) {
	h.pwLimiter.Reset(h.totpIPKey(r))
	if email != "" {
		h.pwLimiter.Reset(h.totpEmailKey(email))
	}
}

// step-up（進階確認）限流：敏感操作要求重新輸入登入密碼，避免 session
// 被騎劫後被任意改動保安設定。
const (
	stepUpMaxFailures   = 10
	stepUpFailureWindow = 10 * time.Minute
)

func (h *AuthHandler) stepUpIPKey(r *http.Request) string {
	return "stepup:ip:" + requestIP(r)
}

func (h *AuthHandler) stepUpEmailKey(email string) string {
	return "stepup:email:" + normalizeEmail(email)
}

func (h *AuthHandler) stepUpBlocked(w http.ResponseWriter, r *http.Request, email string) bool {
	if h.pwLimiter.Blocked(h.stepUpIPKey(r), stepUpMaxFailures, stepUpFailureWindow) ||
		(email != "" && h.pwLimiter.Blocked(h.stepUpEmailKey(email), stepUpMaxFailures, stepUpFailureWindow)) {
		response.Error(w, http.StatusTooManyRequests, "too many failed confirmation attempts, try again later")
		return true
	}
	return false
}

func (h *AuthHandler) recordStepUpFailure(r *http.Request, email string) {
	h.pwLimiter.RecordFailure(h.stepUpIPKey(r))
	if email != "" {
		h.pwLimiter.RecordFailure(h.stepUpEmailKey(email))
	}
}

func (h *AuthHandler) resetStepUpFailures(r *http.Request, email string) {
	h.pwLimiter.Reset(h.stepUpIPKey(r))
	if email != "" {
		h.pwLimiter.Reset(h.stepUpEmailKey(email))
	}
}

// verifyMasterPassword 以 Argon2id 解開 wrapped DEK 驗證登入（master）密碼。
// 與登入流程使用同一條路徑，因此密碼經 LDAP 更改並 re-wrap 後仍然有效。
func (h *AuthHandler) verifyMasterPassword(email, password string) bool {
	if password == "" {
		return false
	}
	cred, err := h.storage.GetUserCredential(normalizeEmail(email))
	if err != nil || cred == nil {
		return false
	}
	_, err = crypto.Decrypt(crypto.DeriveMasterKey(password, cred.Salt), cred.WrappedDEK)
	return err == nil
}

// checkStepUp 驗證已解析的登入密碼；失敗會計入限流並已寫入回應。
func (h *AuthHandler) checkStepUp(w http.ResponseWriter, r *http.Request, email, password string) bool {
	if h.stepUpBlocked(w, r, email) {
		return false
	}
	if !h.verifyMasterPassword(email, password) {
		h.recordStepUpFailure(r, email)
		response.Unauthorized(w, "登入密碼不正確")
		return false
	}
	h.resetStepUpFailures(r, email)
	return true
}

// requireStepUpPassword 由 JSON body 讀取 {"password":"..."} 並驗證。
// 空 body 或缺少 password 會回 400；密碼錯誤回 401；連續失敗回 429。
func (h *AuthHandler) requireStepUpPassword(w http.ResponseWriter, r *http.Request, email string) bool {
	var body struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		respondBodyParseError(w, err, "invalid request body format")
		return false
	}
	if body.Password == "" {
		response.BadRequest(w, "password is required for this action")
		return false
	}
	return h.checkStepUp(w, r, email, body.Password)
}

// LoginRequest 登入參數結構
type LoginRequest struct {
	Email                string `json:"email"`
	Username             string `json:"username,omitempty"`
	Password             string `json:"password"`
	IMAPHost             string `json:"imapHost"`
	IMAPPort             int    `json:"imapPort,omitempty"`
	IMAPUseTLS           *bool  `json:"imapUseTls,omitempty"`
	IMAPAllowInsecureTLS bool   `json:"imapAllowInsecureTls,omitempty"`
	SMTPHost             string `json:"smtpHost"`
	SMTPPort             int    `json:"smtpPort,omitempty"`
	SMTPUseTLS           *bool  `json:"smtpUseTls,omitempty"`
	SMTPAllowInsecureTLS bool   `json:"smtpAllowInsecureTls,omitempty"`
}

// LoginResponse 登入成功回應結構
type LoginResponse struct {
	Token       string           `json:"token,omitempty"`
	Session     *session.Session `json:"session,omitempty"`
	Requires2FA bool             `json:"requires2fa,omitempty"`
	Challenge   string           `json:"challenge,omitempty"`
	// Methods 列出該帳號可用嘅第二因素方法："totp"、"webauthn"（可並存）
	Methods []string `json:"methods,omitempty"`
}

// Verify2FARequest 2FA 驗證參數結構
type Verify2FARequest struct {
	Challenge string `json:"challenge"`
	Code      string `json:"code"`
}

// applyFixedServers 當部署同時設定了 MAIL_IMAP_HOST/MAIL_SMTP_HOST（或 MAIL_SERVER）時，
// 強制使用該組 server，忽略 client 傳來的 host/port/TLS 值。呢個係登入頁
// 「server 由管理員固定」的 server-side 防線（前端隱藏 advanced 只係 UX）。
func (h *AuthHandler) applyFixedServers(req *LoginRequest) {
	if h.cfg == nil || !h.cfg.HasFixedServers() {
		return
	}
	req.IMAPHost = h.cfg.DefaultIMAPHost
	req.IMAPPort = h.cfg.DefaultIMAPPort
	req.SMTPHost = h.cfg.DefaultSMTPHost
	req.SMTPPort = h.cfg.DefaultSMTPPort
	req.IMAPAllowInsecureTLS = h.cfg.DefaultAllowInsecureTLS
	req.SMTPAllowInsecureTLS = h.cfg.DefaultAllowInsecureTLS
}

// applyTLSPolicy 無論是否固定伺服器，都以伺服器設定（MAIL_ALLOW_INSECURE_TLS）覆寫
// 客戶端傳入嘅「允許自簽／未驗證 TLS」旗標。否則用戶可自行關閉憑證驗證，令密碼經 MITM 外洩。
func (h *AuthHandler) applyTLSPolicy(req *LoginRequest) {
	allow := h.cfg != nil && h.cfg.DefaultAllowInsecureTLS
	req.IMAPAllowInsecureTLS = allow
	req.SMTPAllowInsecureTLS = allow
}

// Login 處理使用者登入並驗證 IMAP 連線
func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	var req LoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondBodyParseError(w, err, "invalid request body format")
		return
	}

	h.applyFixedServers(&req)
	h.applyTLSPolicy(&req)

	if req.Email == "" || req.Password == "" || req.IMAPHost == "" || req.SMTPHost == "" {
		response.BadRequest(w, "email, password, imapHost, and smtpHost are required")
		return
	}

	ownerEmail := normalizeEmail(req.Email)
	if !validEmailAddress(ownerEmail) {
		response.BadRequest(w, "invalid email address")
		return
	}

	if !h.cfg.LoginDomainAllowed(ownerEmail) {
		response.BadRequest(w, "email domain is not allowed on this server")
		return
	}

	imapPort := req.IMAPPort
	if imapPort <= 0 {
		imapPort = 993
	}
	smtpPort := req.SMTPPort
	if smtpPort <= 0 {
		smtpPort = 587
	}

	// 未固定 mail server 時，唔允許任意 IMAP/SMTP host/port（否則可用自建
	// IMAP server 搶佔任意未註冊 email，亦可作公開端口探測）。只接受管理員
	// 設定嘅預設 host，或與 email 同網域（或其子網域）嘅標準 mail port。
	if err := h.validateLoginEndpoints(ownerEmail, req.IMAPHost, req.SMTPHost, imapPort, smtpPort); err != nil {
		response.BadRequest(w, err.Error())
		return
	}

	if h.loginBlocked(w, r, req.Email) {
		return
	}

	// 登入身分一律用 email，唔接受 client 指定其他 IMAP username，
	// 否則可用自己嘅 mailbox 憑證為受害人 email 建立 credential。
	username := ownerEmail

	imapUseTLS := true
	if req.IMAPUseTLS != nil {
		imapUseTLS = *req.IMAPUseTLS
	}

	smtpUseTLS := true
	if req.SMTPUseTLS != nil {
		smtpUseTLS = *req.SMTPUseTLS
	}

	log.Printf("[AUTH] Login attempt for email: %s, IMAP: %s:%d (TLS: %v, AllowInsecure: %v), SMTP: %s:%d",
		req.Email, req.IMAPHost, imapPort, imapUseTLS, req.IMAPAllowInsecureTLS, req.SMTPHost, smtpPort)

	// 1. 嘗試連線並驗證 IMAP 憑證
	testClient, err := imap.NewClient(imap.ConnectionConfig{
		Host:             req.IMAPHost,
		Port:             imapPort,
		UseTLS:           imapUseTLS,
		AllowInsecureTLS: req.IMAPAllowInsecureTLS,
		Username:         username,
		Password:         req.Password,
	})
	if err != nil {
		log.Printf("[AUTH ERROR] IMAP auth failed for %s: %v", req.Email, err)
		h.recordLoginFailure(r, req.Email)
		response.Unauthorized(w, "authentication failed")
		return
	}
	_ = testClient.Close()

	// 1.5 若使用者已啟用第二因素（TOTP 或 passkey），先建立 pending challenge
	twoFA, _ := h.storage.GetTwoFA(ownerEmail)
	passkeyCount, _ := h.storage.CountWebAuthnCredentials(ownerEmail)
	if twoFA != nil || passkeyCount > 0 {
		challenge := h.pendingLogin.Create(&auth.PendingLogin{
			Email:                ownerEmail,
			Username:             username,
			Password:             req.Password,
			IMAPHost:             req.IMAPHost,
			IMAPPort:             imapPort,
			IMAPUseTLS:           imapUseTLS,
			IMAPAllowInsecureTLS: req.IMAPAllowInsecureTLS,
			SMTPHost:             req.SMTPHost,
			SMTPPort:             smtpPort,
			SMTPUseTLS:           smtpUseTLS,
			SMTPAllowInsecureTLS: req.SMTPAllowInsecureTLS,
		})
		log.Printf("[AUTH] 2FA required for %s (challenge created, methods=%s)", req.Email, strings.Join(secondFactorMethods(twoFA != nil, passkeyCount > 0), "+"))
		response.Success(w, LoginResponse{
			Requires2FA: true,
			Challenge:   challenge,
			Methods:     secondFactorMethods(twoFA != nil, passkeyCount > 0),
		})
		return
	}

	// 2. 建立或解鎖憑證（MasterKey = 首帳號 IMAP 密碼，wrap DEK）
	cred, dek, err := h.resolveCredential(ownerEmail, req.Password)
	if err != nil {
		log.Printf("[AUTH ERROR] credential resolve failed for %s: %v", req.Email, err)
		h.recordLoginFailure(r, req.Email)
		response.Unauthorized(w, "authentication failed")
		return
	}

	// 3. 建立首帳號（若呢個 user 仲未有 account）
	accounts, err := h.accountsWithPassword(ownerEmail, cred, dek)
	if err != nil {
		log.Printf("[AUTH ERROR] accounts load failed for %s: %v", req.Email, err)
		response.InternalServerError(w, "failed to load accounts")
		return
	}
	if len(accounts) == 0 {
		// 首登入：用登入表單資料建立首帳號
		acc := &storage.Account{
			UserEmail:            ownerEmail,
			Label:                ownerEmail,
			Email:                ownerEmail,
			IMAPHost:             req.IMAPHost,
			IMAPPort:             imapPort,
			IMAPUseTLS:           imapUseTLS,
			IMAPAllowInsecureTLS: req.IMAPAllowInsecureTLS,
			SMTPHost:             req.SMTPHost,
			SMTPPort:             smtpPort,
			SMTPUseTLS:           smtpUseTLS,
			SMTPAllowInsecureTLS: req.SMTPAllowInsecureTLS,
			Username:             username,
			EncIMAPPassword:      req.Password,
			EncSMTPPassword:      req.Password,
			IsDefault:            true,
			SortOrder:            0,
		}
		if err := h.encryptAccountPasswords(acc, dek); err != nil {
			log.Printf("[AUTH ERROR] encrypt account passwords failed: %v", err)
			response.InternalServerError(w, "failed to encrypt account credentials")
			return
		}
		if err := h.storage.CreateAccount(acc, dek); err != nil {
			log.Printf("[AUTH ERROR] create account failed for %s: %v", req.Email, err)
			response.InternalServerError(w, "failed to create account")
			return
		}
		accounts = append(accounts, *acc)
	}

	// 4. 一次性遷移：若 2FA secret 仍明文，立即用 DEK 加密（手動塞明文後下次登入自動轉密文）
	h.maybeMigrateTwoFA(ownerEmail, dek)

	// 5. 建立 Session（自帶 accounts + 加密 DEK）
	newSess := &session.Session{
		Email:    ownerEmail,
		Username: username,
		Accounts: accounts,
	}
	savedSess, err := h.store.Create(newSess, dek)
	if err != nil {
		log.Printf("[AUTH ERROR] Session create failed: %v", err)
		response.InternalServerError(w, "failed to create session")
		return
	}

	// 6. 啟動背景 IDLE 監聽（所有帳號）
	h.startIdleForAccounts(savedSess, dek, accounts)

	// 6. 設定 HttpOnly Cookie（TTL 與 Secure 由 env 控制）
	h.setSessionCookie(w, r, savedSess.ID)
	h.resetLoginFailures(r, req.Email)

	log.Printf("[AUTH SUCCESS] Login successful for %s", req.Email)

	response.Success(w, LoginResponse{
		Token:   savedSess.ID,
		Session: savedSess,
	})
}

// resolveCredential 取得使用者憑證包同 DEK。首次（無 credential）則生成。
func (h *AuthHandler) resolveCredential(ownerEmail, masterPassword string) (*storage.UserCredential, []byte, error) {
	cred, err := h.storage.GetUserCredential(ownerEmail)
	if err != nil {
		return nil, nil, err
	}

	if cred == nil {
		// 首次登入：生成 salt + DEK + wrapped_dek
		salt, err := crypto.GenerateSalt()
		if err != nil {
			return nil, nil, err
		}
		dek, err := crypto.GenerateDEK()
		if err != nil {
			return nil, nil, err
		}
		masterKey := crypto.DeriveMasterKey(masterPassword, salt)
		wrappedDEK, err := crypto.Encrypt(masterKey, dek)
		if err != nil {
			return nil, nil, err
		}
		cred = &storage.UserCredential{
			UserEmail:  ownerEmail,
			Salt:       salt,
			WrappedDEK: wrappedDEK,
		}
		if err := h.storage.CreateUserCredential(cred); err != nil {
			// 並發首次登入：INSERT 被另一個請求搶先。重新讀取並用同一個密碼解 wrap。
			if existing, getErr := h.storage.GetUserCredential(ownerEmail); getErr == nil && existing != nil {
				dek2, decErr := crypto.Decrypt(crypto.DeriveMasterKey(masterPassword, existing.Salt), existing.WrappedDEK)
				if decErr != nil {
					return nil, nil, errors.New("credentials unlock failed — 登入密碼不正確")
				}
				return existing, dek2, nil
			}
			return nil, nil, err
		}
		return cred, dek, nil
	}

	// 已存在：解 wrap DEK
	dek, err := crypto.Decrypt(crypto.DeriveMasterKey(masterPassword, cred.Salt), cred.WrappedDEK)
	if err != nil {
		return nil, nil, errors.New("credentials unlock failed — 登入密碼不正確")
	}
	return cred, dek, nil
}

// accountsWithPassword 載入 user 嘅所有帳號（保留加密密碼欄位，由 middleware 解密）
func (h *AuthHandler) accountsWithPassword(ownerEmail string, cred *storage.UserCredential, dek []byte) ([]storage.Account, error) {
	accounts, err := h.storage.ListAccounts(ownerEmail, dek)
	if err != nil {
		return nil, err
	}
	return accounts, nil
}

// encryptAccountPasswords 用 DEK 加密帳號密碼（寫入 Enc 欄位）
func (h *AuthHandler) encryptAccountPasswords(acc *storage.Account, dek []byte) error {
	imapEnc, err := crypto.Encrypt(dek, []byte(acc.EncIMAPPassword))
	if err != nil {
		return err
	}
	smtpEnc, err := crypto.Encrypt(dek, []byte(acc.EncSMTPPassword))
	if err != nil {
		return err
	}
	acc.EncIMAPPassword = imapEnc
	acc.EncSMTPPassword = smtpEnc
	return nil
}

// startIdleForAccounts 為每個帳號啟動 IDLE 監聽
func (h *AuthHandler) startIdleForAccounts(sess *session.Session, dek []byte, accounts []storage.Account) {
	for i := range accounts {
		acc := &accounts[i]
		imapPass, err := crypto.Decrypt(dek, acc.EncIMAPPassword)
		if err != nil {
			log.Printf("[IDLE] failed to decrypt password for account %s: %v", acc.ID, err)
			continue
		}
		config := imap.ConnectionConfig{
			Host:             acc.IMAPHost,
			Port:             acc.IMAPPort,
			UseTLS:           acc.IMAPUseTLS,
			AllowInsecureTLS: acc.IMAPAllowInsecureTLS,
			Username:         acc.Username,
			Password:         string(imapPass),
		}
		_ = h.idleMgr.GetOrStartListener(sess.ID, acc.ID, config, string(imapPass))
	}
}

// Verify2FA 驗證 TOTP 或備份碼，完成第二階段登入
func (h *AuthHandler) Verify2FA(w http.ResponseWriter, r *http.Request) {
	var req Verify2FARequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondBodyParseError(w, err, "invalid request body format")
		return
	}
	if req.Challenge == "" || req.Code == "" {
		response.BadRequest(w, "challenge and code are required")
		return
	}

	plPeek := h.pendingLogin.Get(req.Challenge)
	emailHint := ""
	if plPeek != nil {
		emailHint = plPeek.Email
	}
	if h.totpBlocked(w, r, emailHint) {
		return
	}

	pl := plPeek
	if pl == nil {
		h.recordTOTPFailure(r, "")
		response.Unauthorized(w, "驗證已逾時或無效，請重新登入")
		return
	}

	twoFA, err := h.storage.GetTwoFA(normalizeEmail(pl.Email))
	if err != nil {
		response.InternalServerError(w, "failed to load 2FA settings")
		return
	}
	if twoFA == nil {
		h.pendingLogin.Delete(req.Challenge)
		response.Unauthorized(w, "此帳號未啟用兩步驟驗證")
		return
	}

	code := strings.TrimSpace(req.Code)

	// 用 master password unwrap DEK → 解密 TOTP secret（zero-knowledge at rest）
	secret := twoFA.Secret
	if _, dek, err := h.resolveCredential(normalizeEmail(pl.Email), pl.Password); err == nil && len(dek) > 0 {
		if dec, dErr := crypto.Decrypt(dek, twoFA.Secret); dErr == nil {
			secret = string(dec)
		}
		// decrypt 失敗則保留原值（backward compat：舊明文 secret）
	}

	// 驗證 TOTP code，並以 time step 做重放防護（同一組碼只可成功一次）
	if step, ok := auth.ValidateCodeStep(secret, code, time.Now()); ok {
		accepted, err := h.storage.ConsumeTOTPStep(normalizeEmail(pl.Email), step)
		if err != nil {
			log.Printf("[AUTH ERROR] failed to record totp step for %s: %v", pl.Email, err)
			response.InternalServerError(w, "failed to verify 2FA code")
			return
		}
		if accepted {
			h.completeLogin(w, r, pl, req.Challenge)
			return
		}
		// 同一 step 已用過（重放）：視為失敗，繼續落到失敗分支
	}

	// 驗證備份碼（一次性使用，原子消耗；寫回失敗必須拒絕登入，唔可以 fail-open）
	if idx := auth.ValidateBackupCode(code, twoFA.BackupHashes); idx >= 0 {
		consumed, err := h.storage.ConsumeBackupCode(normalizeEmail(pl.Email), twoFA.BackupHashes[idx])
		if err != nil {
			log.Printf("[AUTH ERROR] failed to consume backup code for %s: %v", pl.Email, err)
			response.InternalServerError(w, "failed to verify 2FA code")
			return
		}
		if consumed {
			h.completeLogin(w, r, pl, req.Challenge)
			return
		}
	}

	h.pendingLogin.MarkFailed(req.Challenge)
	h.recordTOTPFailure(r, pl.Email)
	log.Printf("[AUTH] 2FA code verification failed for %s", pl.Email)
	response.Unauthorized(w, "驗證碼錯誤，請重試")
}

// completeLogin 建立正式 Session 並返回登入成功
func (h *AuthHandler) completeLogin(w http.ResponseWriter, r *http.Request, pl *auth.PendingLogin, challenge string) {
	ownerEmail := normalizeEmail(pl.Email)

	cred, dek, err := h.resolveCredential(ownerEmail, pl.Password)
	if err != nil {
		log.Printf("[AUTH ERROR] credential resolve failed after 2FA for %s: %v", pl.Email, err)
		response.Unauthorized(w, "authentication failed")
		return
	}
	h.maybeMigrateTwoFA(ownerEmail, dek)

	accounts, err := h.accountsWithPassword(ownerEmail, cred, dek)
	if err != nil {
		log.Printf("[AUTH ERROR] accounts load failed after 2FA for %s: %v", pl.Email, err)
		response.InternalServerError(w, "failed to load accounts")
		return
	}
	if len(accounts) == 0 {
		acc := &storage.Account{
			UserEmail:            ownerEmail,
			Label:                ownerEmail,
			Email:                ownerEmail,
			IMAPHost:             pl.IMAPHost,
			IMAPPort:             pl.IMAPPort,
			IMAPUseTLS:           pl.IMAPUseTLS,
			IMAPAllowInsecureTLS: pl.IMAPAllowInsecureTLS,
			SMTPHost:             pl.SMTPHost,
			SMTPPort:             pl.SMTPPort,
			SMTPUseTLS:           pl.SMTPUseTLS,
			SMTPAllowInsecureTLS: pl.SMTPAllowInsecureTLS,
			Username:             pl.Username,
			EncIMAPPassword:      pl.Password,
			EncSMTPPassword:      pl.Password,
			IsDefault:            true,
			SortOrder:            0,
		}
		if err := h.encryptAccountPasswords(acc, dek); err != nil {
			response.InternalServerError(w, "failed to encrypt account credentials")
			return
		}
		if err := h.storage.CreateAccount(acc, dek); err != nil {
			log.Printf("[AUTH ERROR] create account failed after 2FA: %v", err)
			response.InternalServerError(w, "failed to create account")
			return
		}
		accounts = append(accounts, *acc)
	}

	newSess := &session.Session{
		Email:    ownerEmail,
		Username: pl.Username,
		Accounts: accounts,
	}

	savedSess, err := h.store.Create(newSess, dek)
	if err != nil {
		log.Printf("[AUTH ERROR] Session create failed after 2FA: %v", err)
		response.InternalServerError(w, "failed to create session")
		return
	}

	h.startIdleForAccounts(savedSess, dek, accounts)
	h.pendingLogin.Delete(challenge)

	h.setSessionCookie(w, r, savedSess.ID)
	h.resetLoginFailures(r, pl.Email)
	h.resetTOTPFailures(r, pl.Email)

	log.Printf("[AUTH SUCCESS] Login successful for %s (via 2FA)", pl.Email)
	response.Success(w, LoginResponse{
		Token:   savedSess.ID,
		Session: savedSess,
	})
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// validEmailAddress 只接受單一 bare email（唔接受 "Name <addr>" 或控制字元）。
func validEmailAddress(email string) bool {
	if email == "" || len(email) > 254 || strings.ContainsAny(email, "\r\n\x00") {
		return false
	}
	if strings.ContainsAny(email, " \t") {
		return false
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr == nil {
		return false
	}
	if !strings.EqualFold(addr.Address, email) {
		return false
	}
	at := strings.LastIndex(email, "@")
	return at > 0 && at < len(email)-1
}

var (
	allowedIMAPPorts = map[int]bool{993: true, 143: true}
	allowedSMTPPorts = map[int]bool{587: true, 465: true, 25: true}

	// 已知公眾郵件供應商嘅 email domain → 對應 mail host。
	// 容許唔同 registrable domain 嘅官方 host（例：@outlook.com → outlook.office365.com），
	// 同時阻止用自建 IMAP server 冒充其他網域。
	knownProviderHosts = map[string][]string{
		"gmail.com":      {"imap.gmail.com", "smtp.gmail.com"},
		"googlemail.com": {"imap.gmail.com", "smtp.gmail.com"},
		"outlook.com":    {"outlook.office365.com", "smtp.office365.com"},
		"hotmail.com":    {"outlook.office365.com", "smtp.office365.com"},
		"live.com":       {"outlook.office365.com", "smtp.office365.com"},
		"office365.com":  {"outlook.office365.com", "smtp.office365.com"},
		"yahoo.com":      {"imap.mail.yahoo.com", "smtp.mail.yahoo.com"},
		"yahoo.com.hk":   {"imap.mail.yahoo.com", "smtp.mail.yahoo.com"},
		"icloud.com":     {"imap.mail.me.com", "smtp.mail.me.com"},
		"me.com":         {"imap.mail.me.com", "smtp.mail.me.com"},
		"fastmail.com":   {"imap.fastmail.com", "smtp.fastmail.com"},
		"qq.com":         {"imap.qq.com", "smtp.qq.com"},
		"163.com":        {"imap.163.com", "smtp.163.com"},
	}
)

func isKnownProviderHost(domain, host string) bool {
	for _, h := range knownProviderHosts[domain] {
		if h == host {
			return true
		}
	}
	return false
}

// validateLoginEndpoints 限制 client 自選 IMAP/SMTP host/port：
//   - 管理員設定的預設 host 永遠允許（任何 port）；
//   - 否則 host 必須同 email 網域相同或係其子網域（避免用自建 mail server
//     冒充其它網域），且 port 必須係標準 mail port（收窄未認證端口探測）。
func (h *AuthHandler) validateLoginEndpoints(email, imapHost, smtpHost string, imapPort, smtpPort int) error {
	domain := emailDomain(email)
	if domain == "" {
		return errors.New("invalid email address")
	}
	check := func(kind, host string, port int, trusted bool, allowed map[int]bool) error {
		if trusted {
			return nil
		}
		host = normalizeHostForCompare(host)
		if host != domain && !strings.HasSuffix(host, "."+domain) && !isKnownProviderHost(domain, host) {
			return errors.New(kind + " host must match the email domain or be configured by the server")
		}
		if !allowed[port] {
			return errors.New(kind + " port is not allowed for user-supplied hosts")
		}
		return nil
	}
	if err := check("IMAP", imapHost, imapPort, h.cfg.IsTrustedIMAPHost(imapHost), allowedIMAPPorts); err != nil {
		return err
	}
	if err := check("SMTP", smtpHost, smtpPort, h.cfg.IsTrustedSMTPHost(smtpHost), allowedSMTPPorts); err != nil {
		return err
	}
	return nil
}

func emailDomain(email string) string {
	at := strings.LastIndex(email, "@")
	if at <= 0 || at >= len(email)-1 {
		return ""
	}
	d := strings.ToLower(strings.TrimSpace(email[at+1:]))
	d = strings.TrimPrefix(d, ".")
	return d
}

func normalizeHostForCompare(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	host = strings.TrimSuffix(host, ".")
	host = strings.TrimPrefix(host, "[")
	host = strings.TrimSuffix(host, "]")
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = strings.Trim(h, "[]")
	}
	return host
}

// maybeMigrateTwoFA 若 two_fa.secret 仍明文（能 base32 decode 且 Decrypt 失敗），即用 DEK 加密並回寫
// 用於手動塞明文後下次登入自動轉密文（值不變，只加密）
func (h *AuthHandler) maybeMigrateTwoFA(ownerEmail string, dek []byte) {
	if len(dek) == 0 {
		return
	}
	twoFA, err := h.storage.GetTwoFA(ownerEmail)
	if err != nil || twoFA == nil {
		return
	}
	// 已加密則 Decrypt 成功，無需遷移
	if _, err := crypto.Decrypt(dek, twoFA.Secret); err == nil {
		return
	}
	// 嘗試當明文 base32 驗證（需符合 TOTP secret 格式）
	trimmed := strings.ToUpper(strings.TrimSpace(twoFA.Secret))
	trimmed = strings.ReplaceAll(trimmed, " ", "")
	trimmed = strings.ReplaceAll(trimmed, "-", "")
	trimmed = strings.TrimRight(trimmed, "=")
	if len(trimmed) < 16 {
		return
	}
	if _, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(trimmed); err != nil {
		return
	}
	enc, err := crypto.Encrypt(dek, []byte(twoFA.Secret))
	if err != nil {
		log.Printf("[2FA MIGRATE] encrypt failed for %s: %v", ownerEmail, err)
		return
	}
	twoFA.Secret = enc
	if err := h.storage.SaveTwoFA(twoFA); err != nil {
		log.Printf("[2FA MIGRATE] save failed for %s: %v", ownerEmail, err)
		return
	}
	log.Printf("[2FA MIGRATE] migrated plaintext 2FA secret to encrypted for %s", ownerEmail)
}

// Logout 登出並清理連線池與 IDLE
func (h *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	sess, ok := middleware.GetSessionFromContext(r.Context())
	if ok && sess != nil {
		h.idleMgr.StopSessionListeners(sess.ID)
		h.poolMgr.DestroySessionPools(sess.ID)
		_ = h.store.Delete(sess.ID)
	}

	// 清除 Cookie
	http.SetCookie(w, &http.Cookie{
		Name:     "e2Mail_session",
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   h.cookieSecure(r),
	})

	response.Success(w, map[string]string{"message": "logged out successfully"})
}

// VerifyPassword 用於前端鎖定畫面解鎖：驗證目前使用者的登入（master）密碼。
// 與其他敏感操作共用 step-up 限流，唔會建立新 session 或洩露憑證內容。
func (h *AuthHandler) VerifyPassword(w http.ResponseWriter, r *http.Request) {
	sess, ok := middleware.GetSessionFromContext(r.Context())
	if !ok || sess == nil {
		response.Unauthorized(w, "unauthorized")
		return
	}
	if !h.requireStepUpPassword(w, r, sess.Email) {
		return
	}
	response.Success(w, map[string]bool{"verified": true})
}

// Me 取得當前會話資訊
func (h *AuthHandler) Me(w http.ResponseWriter, r *http.Request) {
	sess, ok := middleware.GetSessionFromContext(r.Context())
	if !ok || sess == nil {
		response.Unauthorized(w, "unauthorized")
		return
	}

	response.Success(w, sess)
}

// ChangePasswordRequest 變更密碼請求體
type ChangePasswordRequest struct {
	OldPassword     string `json:"oldPassword"`
	NewPassword     string `json:"newPassword"`
	ConfirmPassword string `json:"confirmPassword"`
	// Account 可選：目標帳號 ID（多帳號）。留空則沿用登入身分帳號（舊行為）。
	Account string `json:"account,omitempty"`
}

const (
	minNewPasswordLen     = 8
	pwChangeMaxFailures   = 10
	pwChangeFailureWindow = 10 * time.Minute
	loginMaxIP            = 20 // 每 IP（15 分鐘）
	loginMaxEmailIP       = 10 // 每 email + IP（15 分鐘）：攻擊者換 IP 唔可以鎖死受害者
	loginMaxEmail         = 30 // 每 email（1 小時）全局上限：防分散式暴力破解
	loginFailureWindow    = 15 * time.Minute
	loginEmailWindow      = time.Hour
	totpMaxFailures       = 8
	totpFailureWindow     = 10 * time.Minute
)

// ChangePassword 將新密碼寫入 OpenBSD ldapd（rootdn Modify userPassword={SSHA}），
// 再同步本地儲存。順序與回滾設計見 docs/LDAP.md：
// self-bind 驗證舊密 → 預算本地新值 → LDAP 改密 → 本地寫入（失敗即回滾 LDAP）。
// 多帳號：req.Account 指定目標帳號；若該帳號即登入身分（email == session.Email），
// 會一併 re-wrap 本地 DEK（改 Master Password）；否則只更新該帳號嘅儲存密碼，
// 不動 DEK。Session DEK 由 server key 加密，故改密成功後當前 session 繼續有效（不強制登出）。
//
//nolint:gocyclo // 密碼變更流程含多段校驗與回滾分支，拆分會降低可讀性；複雜度與 address_contacts 匯入邏輯同級
func (h *AuthHandler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	authCtx := middleware.GetAccountContext(r.Context())
	if authCtx == nil || authCtx.Session == nil || len(authCtx.DEK) == 0 {
		response.Unauthorized(w, "unauthorized")
		return
	}
	if h.pwChanger == nil || h.cfg == nil || !h.cfg.LDAP.Ready() {
		response.Forbidden(w, "LDAP password change is not enabled on this server")
		return
	}

	var req ChangePasswordRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondBodyParseError(w, err, "invalid request body format")
		return
	}
	if req.OldPassword == "" || req.NewPassword == "" {
		response.BadRequest(w, "oldPassword and newPassword are required")
		return
	}
	if req.NewPassword != req.ConfirmPassword {
		response.BadRequest(w, "新密碼與確認密碼不一致")
		return
	}
	if len(req.NewPassword) < minNewPasswordLen {
		response.BadRequest(w, "新密碼至少 8 個字元")
		return
	}
	if req.NewPassword == req.OldPassword {
		response.BadRequest(w, "新密碼與舊密碼相同")
		return
	}

	ownerEmail := authCtx.Session.Email

	// 解析目標帳號：指定 account 時必須屬於本使用者；未指定則沿用登入身分帳號
	accounts, err := h.storage.ListAccounts(ownerEmail, authCtx.DEK)
	if err != nil {
		log.Printf("[PWCHANGE] list accounts failed for %s: %v", ownerEmail, err)
		response.InternalServerError(w, "failed to load accounts")
		return
	}
	var acc *storage.Account
	for i := range accounts {
		if req.Account != "" {
			if accounts[i].ID == req.Account {
				acc = &accounts[i]
				break
			}
		} else if normalizeEmail(accounts[i].Email) == ownerEmail {
			acc = &accounts[i]
			break
		}
	}
	if req.Account != "" && acc == nil {
		response.BadRequest(w, "找不到指定的帳號")
		return
	}
	isLoginIdentity := acc == nil || normalizeEmail(acc.Email) == ownerEmail

	// 改密目標：登入身分用 session email（即使無帳號 row），否則用該帳號 email
	pwEmail := ownerEmail
	if !isLoginIdentity {
		pwEmail = acc.Email
	}

	limiterKey := authCtx.Session.ID + "|" + normalizeEmail(pwEmail)
	if h.pwLimiter.Blocked(limiterKey, pwChangeMaxFailures, pwChangeFailureWindow) {
		response.Error(w, http.StatusTooManyRequests, "失敗次數過多，請等待幾分鐘後再試")
		return
	}

	userDN, err := h.pwChanger.UserDN(pwEmail)
	if err != nil {
		log.Printf("[PWCHANGE] build user DN failed for %s: %v", pwEmail, err)
		response.InternalServerError(w, "failed to resolve LDAP user")
		return
	}

	// 1. 舊密碼權威驗證（用戶 self-bind；即使密碼曾喺 e2mail 之外改過都正確）
	if err := h.pwChanger.VerifyUserBind(userDN, req.OldPassword); err != nil {
		if errors.Is(err, ldap.ErrInvalidCredentials) {
			h.pwLimiter.RecordFailure(limiterKey)
			log.Printf("[PWCHANGE] old password verification failed for %s", pwEmail)
			response.Unauthorized(w, "舊密碼不正確")
			return
		}
		log.Printf("[PWCHANGE] ldap verify error for %s: %v", pwEmail, err)
		response.Error(w, http.StatusBadGateway, "無法連線至 LDAP 伺服器")
		return
	}

	// 2. 預算本地新憑證（DEK 不變，只換 wrap；減少 LDAP 已改而本地未同步嘅窗口）
	var newSalt []byte
	var newWrappedDEK string
	if isLoginIdentity {
		var err error
		newSalt, err = crypto.GenerateSalt()
		if err != nil {
			response.InternalServerError(w, "failed to derive credentials")
			return
		}
		newWrappedDEK, err = crypto.Encrypt(crypto.DeriveMasterKey(req.NewPassword, newSalt), authCtx.DEK)
		if err != nil {
			response.InternalServerError(w, "failed to derive credentials")
			return
		}
	}
	newEncIMAP, err := crypto.Encrypt(authCtx.DEK, []byte(req.NewPassword))
	if err != nil {
		response.InternalServerError(w, "failed to encrypt credentials")
		return
	}
	newEncSMTP, err := crypto.Encrypt(authCtx.DEK, []byte(req.NewPassword))
	if err != nil {
		response.InternalServerError(w, "failed to encrypt credentials")
		return
	}

	// 3. 寫入 ldapd
	if err := h.pwChanger.ChangePassword(userDN, req.NewPassword); err != nil {
		log.Printf("[PWCHANGE] ldap change failed for %s: %v", pwEmail, err) // codeql[go/clear-text-logging] - err contains only result code, not password
		if errors.Is(err, ldap.ErrInvalidCredentials) {
			response.Error(w, http.StatusBadGateway, "LDAP 服務帳號認證失敗，請聯絡管理員")
			return
		}
		response.Error(w, http.StatusBadGateway, "LDAP 伺服器拒絕了密碼變更")
		return
	}

	// 4. 本地同步（先帳號列、後憑證包；任何一步失敗都回滾先前寫入與 LDAP 端）
	origAcc := storage.Account{}
	accUpdated := false
	if acc != nil {
		origAcc = *acc // 回滾用副本
		acc.EncIMAPPassword = newEncIMAP
		acc.EncSMTPPassword = newEncSMTP
		if err := h.storage.UpdateAccount(acc, authCtx.DEK); err != nil {
			log.Printf("[PWCHANGE] update account failed for %s: %v", pwEmail, err)
			*acc = origAcc
			h.rollbackLDAP(userDN, req.OldPassword, pwEmail, "account update failed")
			response.InternalServerError(w, "failed to sync password change（已回滾）")
			return
		}
		accUpdated = true
	} else {
		log.Printf("[PWCHANGE] no LDAP-identity account row for %s; only DEK re-wrap applied", ownerEmail)
	}

	if isLoginIdentity {
		oldCred, err := h.storage.GetUserCredential(ownerEmail)
		if err != nil {
			log.Printf("[PWCHANGE] get old credential failed for %s: %v", ownerEmail, err)
		}
		newCred := &storage.UserCredential{UserEmail: ownerEmail, Salt: newSalt, WrappedDEK: newWrappedDEK}
		if oldCred != nil {
			err = h.storage.UpdateUserCredential(newCred)
		} else {
			err = h.storage.CreateUserCredential(newCred)
		}
		if err != nil {
			log.Printf("[PWCHANGE] re-wrap DEK failed for %s: %v", ownerEmail, err)
			if accUpdated {
				if rErr := h.storage.UpdateAccount(&origAcc, authCtx.DEK); rErr != nil {
					log.Printf("[CRITICAL][PWCHANGE] account rollback failed for %s: %v", ownerEmail, rErr)
				}
			}
			if oldCred != nil {
				if rErr := h.storage.UpdateUserCredential(oldCred); rErr != nil {
					log.Printf("[CRITICAL][PWCHANGE] credential rollback failed for %s: %v", ownerEmail, rErr)
				}
			}
			h.rollbackLDAP(userDN, req.OldPassword, ownerEmail, "DEK re-wrap failed")
			response.InternalServerError(w, "failed to sync password change（已回滾）")
			return
		}
	}

	// 5. 記憶體 session 同步 + 背景連線以新密碼重連
	if updated, uErr := h.store.UpdateAccounts(authCtx.Session.ID, accounts); uErr == nil {
		authCtx.Session = updated
	} else if uErr == session.ErrSessionNotFound || uErr == session.ErrSessionExpired {
		// 單元測試直接注入未存入 store 嘅 Session。
		authCtx.Session.Accounts = accounts
	} else {
		log.Printf("[PWCHANGE] update session accounts failed for %s: %v", ownerEmail, uErr)
		response.InternalServerError(w, "failed to update session")
		return
	}
	newPasswords := make(map[string]string, len(accounts))
	for i := range accounts {
		if pass, dErr := crypto.Decrypt(authCtx.DEK, accounts[i].EncIMAPPassword); dErr == nil {
			newPasswords[accounts[i].ID] = string(pass)
		}
	}
	authCtx.Passwords = newPasswords
	if acc != nil {
		h.restartAccountConnections(authCtx.Session, acc, req.NewPassword)
	}

	// 6. 撤銷同一使用者嘅其他既有 session（只保留當前 session）。
	revoked := h.store.DeleteOtherSessions(ownerEmail, authCtx.Session.ID)
	for _, id := range revoked {
		h.idleMgr.StopSessionListeners(id)
		h.poolMgr.DestroySessionPools(id)
	}
	if len(revoked) > 0 {
		log.Printf("[PWCHANGE] revoked %d other session(s) for %s", len(revoked), ownerEmail)
	}

	h.pwLimiter.Reset(limiterKey)
	log.Printf("[PWCHANGE] password changed successfully for %s (account=%v, loginIdentity=%v)", pwEmail, req.Account, isLoginIdentity)
	response.Success(w, map[string]bool{"changed": true})
}

// rollbackLDAP 嘗試將 ldapd 端密碼恢復為舊值（best-effort，失敗只 log CRITICAL）
func (h *AuthHandler) rollbackLDAP(userDN, oldPassword, ownerEmail, reason string) {
	if err := h.pwChanger.ChangePassword(userDN, oldPassword); err != nil {
		log.Printf("[CRITICAL][PWCHANGE] %s for %s AND LDAP rollback failed: %v — 用戶需以新密碼登入或聯絡管理員", reason, ownerEmail, err) // codeql[go/clear-text-logging] - err contains only result code, not password
		return
	}
	log.Printf("[PWCHANGE] %s for %s; LDAP password rolled back to old value", reason, ownerEmail)
}

// restartAccountConnections 作廢連線池並用新密碼重啟 IDLE
func (h *AuthHandler) restartAccountConnections(sess *session.Session, acc *storage.Account, plainPassword string) {
	h.poolMgr.DestroyPool(sess.ID, acc.ID)
	h.idleMgr.StopListener(sess.ID, acc.ID)
	config := imap.ConnectionConfig{
		Host:             acc.IMAPHost,
		Port:             acc.IMAPPort,
		UseTLS:           acc.IMAPUseTLS,
		AllowInsecureTLS: acc.IMAPAllowInsecureTLS,
		Username:         acc.Username,
		Password:         plainPassword,
	}
	_ = h.idleMgr.GetOrStartListener(sess.ID, acc.ID, config, plainPassword)
}
