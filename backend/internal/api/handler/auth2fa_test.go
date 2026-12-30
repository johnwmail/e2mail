package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/johnwmail/e2mail/backend/internal/api/middleware"
	"github.com/johnwmail/e2mail/backend/internal/auth"
	"github.com/johnwmail/e2mail/backend/internal/config"
	"github.com/johnwmail/e2mail/backend/internal/crypto"
	"github.com/johnwmail/e2mail/backend/internal/imap"
	"github.com/johnwmail/e2mail/backend/internal/session"
	"github.com/johnwmail/e2mail/backend/internal/storage"
	"github.com/pquerna/otp/totp"
)

const testMasterPassword = "test-master-password"

// seedMasterCredential 建立與正式登入流程相同嘅 wrapped DEK，用於 step-up 驗證。
func seedMasterCredential(t *testing.T, h *AuthHandler, email, password string) {
	t.Helper()
	salt, err := crypto.GenerateSalt()
	if err != nil {
		t.Fatalf("GenerateSalt: %v", err)
	}
	dek, err := crypto.GenerateDEK()
	if err != nil {
		t.Fatalf("GenerateDEK: %v", err)
	}
	wrapped, err := crypto.Encrypt(crypto.DeriveMasterKey(password, salt), dek)
	if err != nil {
		t.Fatalf("Encrypt DEK: %v", err)
	}
	if err := h.storage.CreateUserCredential(&storage.UserCredential{
		UserEmail:  email,
		Salt:       salt,
		WrappedDEK: wrapped,
	}); err != nil {
		t.Fatalf("CreateUserCredential: %v", err)
	}
}

func newTestAuthHandler(t *testing.T) *AuthHandler {
	t.Helper()
	store, err := session.NewMemoryStore(10*time.Minute, nil)
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	storageStore, err := storage.NewSQLiteStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = storageStore.Close() })

	return NewAuthHandler(store, storageStore, imap.NewPoolManager(), imap.NewIdleManager(), nil, 10*time.Minute)
}

func sessionContext(email string) context.Context {
	ctx := context.WithValue(context.Background(), middleware.SessionContextKey, &session.Session{Email: email})
	return ctx
}

func call(t *testing.T, h func(w http.ResponseWriter, r *http.Request), ctx context.Context, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/", &buf)
	if ctx != nil {
		r = r.WithContext(ctx)
	}
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

func decodeStandard(t *testing.T, w *httptest.ResponseRecorder) (bool, json.RawMessage) {
	t.Helper()
	var resp struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
		Error   string          `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON %q: %v", w.Body.String(), err)
	}
	return resp.Success, resp.Data
}

func twoFASetupData(t *testing.T, data json.RawMessage) TwoFASetupResponse {
	t.Helper()
	var r TwoFASetupResponse
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatalf("decode setup data: %v", err)
	}
	return r
}

func twoFAEnableData(t *testing.T, data json.RawMessage) (bool, []string) {
	t.Helper()
	var r struct {
		Enabled     bool     `json:"enabled"`
		BackupCodes []string `json:"backupCodes"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatalf("decode enable data: %v", err)
	}
	return r.Enabled, r.BackupCodes
}

// enable2FA 完整走 setup -> enable 流程，回傳 secret
func enable2FA(t *testing.T, h *AuthHandler, ctx context.Context) string {
	t.Helper()
	seedMasterCredential(t, h, "test@example.com", testMasterPassword)
	w := call(t, h.TwoFASetup, ctx, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("TwoFASetup status = %d, body %s", w.Code, w.Body.String())
	}
	_, data := decodeStandard(t, w)
	setup := twoFASetupData(t, data)

	code, err := totp.GenerateCode(setup.Secret, time.Now())
	if err != nil {
		t.Fatalf("GenerateCode: %v", err)
	}
	w = call(t, h.TwoFAEnable, ctx, TwoFAEnableRequest{Secret: setup.Secret, Code: code, Password: testMasterPassword})
	if w.Code != http.StatusOK {
		t.Fatalf("TwoFAEnable status = %d, body %s", w.Code, w.Body.String())
	}
	return setup.Secret
}

func TestTwoFASetup(t *testing.T) {
	h := newTestAuthHandler(t)
	ctx := sessionContext("test@example.com")

	w := call(t, h.TwoFASetup, ctx, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	ok, data := decodeStandard(t, w)
	if !ok {
		t.Fatalf("expected success, body %s", w.Body.String())
	}
	setup := twoFASetupData(t, data)
	if setup.Secret == "" || setup.OTPAuthURL == "" {
		t.Fatalf("secret/otpauth empty: %+v", setup)
	}
	if setup.Issuer != auth.Issuer {
		t.Fatalf("issuer = %q, want %q", setup.Issuer, auth.Issuer)
	}
	if setup.Account != "test@example.com" {
		t.Fatalf("account = %q", setup.Account)
	}
}

func TestTwoFASetupUnauthorized(t *testing.T) {
	h := newTestAuthHandler(t)
	w := call(t, h.TwoFASetup, nil, nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
}

func TestTwoFAEnableWrongCode(t *testing.T) {
	h := newTestAuthHandler(t)
	ctx := sessionContext("test@example.com")
	seedMasterCredential(t, h, "test@example.com", testMasterPassword)

	w := call(t, h.TwoFAEnable, ctx, TwoFAEnableRequest{Secret: auth.GenerateSecret(), Code: "000000", Password: testMasterPassword})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
}

func TestTwoFAEnableRequiresPassword(t *testing.T) {
	h := newTestAuthHandler(t)
	ctx := sessionContext("test@example.com")
	seedMasterCredential(t, h, "test@example.com", testMasterPassword)

	secret := auth.GenerateSecret()
	w := call(t, h.TwoFAEnable, ctx, TwoFAEnableRequest{Secret: secret, Code: "000000"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing password status = %d, want 400", w.Code)
	}

	w = call(t, h.TwoFAEnable, ctx, TwoFAEnableRequest{Secret: secret, Code: "000000", Password: "wrong-password"})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d, want 401", w.Code)
	}
}

func TestTwoFAEnableMissingFields(t *testing.T) {
	h := newTestAuthHandler(t)
	ctx := sessionContext("test@example.com")

	w := call(t, h.TwoFAEnable, ctx, TwoFAEnableRequest{})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestTwoFAFullFlow(t *testing.T) {
	h := newTestAuthHandler(t)
	ctx := sessionContext("test@example.com")

	// 初始未啟用
	w := call(t, h.TwoFAStatus, ctx, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	_, data := decodeStandard(t, w)
	var st TwoFAStatusResponse
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if st.Enabled {
		t.Fatal("2FA should start disabled")
	}
	if !strings.Contains(string(data), `"ldapEnabled"`) {
		t.Fatal("2FA status should include authenticated ldapEnabled capability")
	}

	secret := enable2FA(t, h, ctx)

	// 啟用後：再次 enable 會被拒（不可覆寫既有 2FA）
	code, _ := totp.GenerateCode(secret, time.Now())
	w = call(t, h.TwoFAEnable, ctx, TwoFAEnableRequest{Secret: secret, Code: code, Password: testMasterPassword})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("re-enable status = %d, want 400 body %s", w.Code, w.Body.String())
	}

	w = call(t, h.TwoFASetup, ctx, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("setup while enabled status = %d, want 400", w.Code)
	}

	w = call(t, h.TwoFAStatus, ctx, nil)
	_, data = decodeStandard(t, w)
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if !st.Enabled {
		t.Fatal("2FA should now be enabled")
	}

	// 停用：缺密碼 → 400；錯誤 code → 401
	w = call(t, h.TwoFADisable, ctx, TwoFAEnableRequest{Secret: secret, Code: "000000"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("disable without password = %d, want 400", w.Code)
	}
	w = call(t, h.TwoFADisable, ctx, TwoFAEnableRequest{Secret: secret, Code: "000000", Password: testMasterPassword})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("disable with wrong code = %d, want 401", w.Code)
	}

	// 正確 code + 密碼 → 停用成功，status 轉為 disabled
	code, _ = totp.GenerateCode(secret, time.Now())
	w = call(t, h.TwoFADisable, ctx, TwoFAEnableRequest{Secret: secret, Code: code, Password: testMasterPassword})
	if w.Code != http.StatusOK {
		t.Fatalf("disable status = %d, body %s", w.Code, w.Body.String())
	}

	w = call(t, h.TwoFAStatus, ctx, nil)
	_, data = decodeStandard(t, w)
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if st.Enabled {
		t.Fatal("2FA should be disabled after disable")
	}
}

func TestTwoFAEnableCannotOverwriteExisting(t *testing.T) {
	h := newTestAuthHandler(t)
	ctx := sessionContext("test@example.com")
	enable2FA(t, h, ctx)

	attackerSecret := auth.GenerateSecret()
	code, _ := totp.GenerateCode(attackerSecret, time.Now())
	w := call(t, h.TwoFAEnable, ctx, TwoFAEnableRequest{
		Secret: attackerSecret, Code: code, Password: testMasterPassword,
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("overwrite status = %d, want 400 body=%s", w.Code, w.Body.String())
	}

	stored, err := h.storage.GetTwoFA("test@example.com")
	if err != nil || stored == nil {
		t.Fatalf("GetTwoFA: %v / %v", stored, err)
	}
	got := decryptTwoFASecret(httptest.NewRequest(http.MethodPost, "/", nil), stored)
	// 測試 ctx 冇 DEK，secret 存密文／原值；無論如何唔應該變成 attackerSecret
	if got == attackerSecret {
		t.Fatal("existing 2FA secret was overwritten by attacker")
	}
}

func TestTwoFAEnableRejectsInvalidSecret(t *testing.T) {
	h := newTestAuthHandler(t)
	ctx := sessionContext("test@example.com")
	seedMasterCredential(t, h, "test@example.com", testMasterPassword)
	w := call(t, h.TwoFAEnable, ctx, TwoFAEnableRequest{
		Secret: "not-base32!", Code: "123456", Password: testMasterPassword,
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid secret status = %d, want 400", w.Code)
	}
}

func TestTwoFATOTPReplayRejected(t *testing.T) {
	h := newTestAuthHandler(t)
	ctx := sessionContext("test@example.com")
	secret := enable2FA(t, h, ctx)

	code, _ := totp.GenerateCode(secret, time.Now())
	w := call(t, h.TwoFARegenerateBackupCodes, ctx, TwoFARegenerateRequest{Code: code, Password: testMasterPassword})
	if w.Code != http.StatusOK {
		t.Fatalf("regenerate status = %d: %s", w.Code, w.Body.String())
	}
	// 同一組 TOTP 重放必須被拒
	w = call(t, h.TwoFARegenerateBackupCodes, ctx, TwoFARegenerateRequest{Code: code, Password: testMasterPassword})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("replayed regenerate status = %d, want 401", w.Code)
	}
	w = call(t, h.TwoFADisable, ctx, TwoFAEnableRequest{Code: code, Password: testMasterPassword})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("replayed disable status = %d, want 401", w.Code)
	}
}

func TestTwoFADisableNotEnabled(t *testing.T) {
	h := newTestAuthHandler(t)
	ctx := sessionContext("test@example.com")
	w := call(t, h.TwoFADisable, ctx, TwoFAEnableRequest{Code: "123456"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestTwoFADisableRateLimited(t *testing.T) {
	h := newTestAuthHandler(t)
	email := "test@example.com"
	ctx := sessionContext(email)
	secret := enable2FA(t, h, ctx)

	for i := 0; i < totpMaxFailures; i++ {
		w := call(t, h.TwoFADisable, ctx, TwoFAEnableRequest{Secret: secret, Code: "000000", Password: testMasterPassword})
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401", i+1, w.Code)
		}
	}

	w := call(t, h.TwoFADisable, ctx, TwoFAEnableRequest{Secret: secret, Code: "000000", Password: testMasterPassword})
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("status after %d failures = %d, want 429", totpMaxFailures, w.Code)
	}
}

func TestTwoFARegenerateBackupCodes(t *testing.T) {
	h := newTestAuthHandler(t)
	ctx := sessionContext("test@example.com")

	secret := enable2FA(t, h, ctx)
	before, err := h.storage.GetTwoFA("test@example.com")
	if err != nil || before == nil {
		t.Fatalf("GetTwoFA: %v / %v", before, err)
	}
	oldHashes := before.BackupHashes
	if len(oldHashes) != auth.BackupCodeCount {
		t.Fatalf("initial hashes = %d", len(oldHashes))
	}

	code, _ := totp.GenerateCode(secret, time.Now())
	w := call(t, h.TwoFARegenerateBackupCodes, ctx, TwoFARegenerateRequest{Code: code, Password: testMasterPassword})
	if w.Code != http.StatusOK {
		t.Fatalf("regenerate status = %d, body %s", w.Code, w.Body.String())
	}
	_, data := decodeStandard(t, w)
	var reg TwoFARegenerateResponse
	if err := json.Unmarshal(data, &reg); err != nil {
		t.Fatalf("decode regenerate: %v", err)
	}
	if len(reg.BackupCodes) != auth.BackupCodeCount {
		t.Fatalf("backup codes = %d, want %d", len(reg.BackupCodes), auth.BackupCodeCount)
	}

	after, _ := h.storage.GetTwoFA("test@example.com")
	if len(after.BackupHashes) != auth.BackupCodeCount {
		t.Fatalf("hashes after regenerate = %d", len(after.BackupHashes))
	}
	// 舊 backup code 唔應該再 match
	if auth.ValidateBackupCode(auth.HashCode(reg.BackupCodes[0]), oldHashes) >= 0 {
		t.Fatal("regenerated code should not match old hashes")
	}
}

func TestTwoFARegenerateWrongCode(t *testing.T) {
	h := newTestAuthHandler(t)
	ctx := sessionContext("test@example.com")
	enable2FA(t, h, ctx)

	w := call(t, h.TwoFARegenerateBackupCodes, ctx, TwoFARegenerateRequest{Code: "000000", Password: testMasterPassword})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
}

func TestValidateLoginEndpointsRejectsForeignHostAndPort(t *testing.T) {
	h := &AuthHandler{cfg: &config.ServerConfig{
		DefaultIMAPHost: "imap.trusted.example",
		DefaultSMTPHost: "smtp.trusted.example",
	}}

	cases := []struct {
		name string
		host string
		port int
		ok   bool
	}{
		{"matching imap host", "imap.victim.example", 993, true},
		{"subdomain host", "mail.victim.example", 143, true},
		{"exact domain", "victim.example", 993, true},
		{"foreign host", "evil.example", 993, false},
		{"suffix trick", "victim.example.evil.com", 993, false},
		{"nonstandard port", "imap.victim.example", 8080, false},
		{"trusted default host custom port", "imap.trusted.example", 8443, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := h.validateLoginEndpoints("user@victim.example", tc.host, "smtp.victim.example", tc.port, 587)
			if tc.ok && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !tc.ok && err == nil {
				t.Fatal("expected rejection")
			}
		})
	}

	if err := h.validateLoginEndpoints("user@victim.example", "imap.victim.example", "evil.example", 993, 587); err == nil {
		t.Fatal("foreign SMTP host should be rejected")
	}
	if err := h.validateLoginEndpoints("not-an-email", "imap.victim.example", "smtp.victim.example", 993, 587); err == nil {
		t.Fatal("invalid email should be rejected")
	}
	if err := h.validateLoginEndpoints("user@outlook.com", "outlook.office365.com", "smtp.office365.com", 993, 587); err != nil {
		t.Fatalf("known provider hosts should be allowed: %v", err)
	}
	if err := h.validateLoginEndpoints("user@victim.example", "outlook.office365.com", "smtp.office365.com", 993, 587); err == nil {
		t.Fatal("known provider host must not be allowed for another domain")
	}
}

func TestVerify2FAWithTOTP(t *testing.T) {
	h := newTestAuthHandler(t)

	secret := auth.GenerateSecret()
	plain, hashed := auth.GenerateBackupCodes()
	_ = plain
	if err := h.storage.SaveTwoFA(&storage.TwoFA{
		OwnerEmail:   "user@example.com",
		Secret:       secret,
		BackupHashes: hashed,
	}); err != nil {
		t.Fatalf("SaveTwoFA: %v", err)
	}

	challenge := h.pendingLogin.Create(&auth.PendingLogin{
		Email: "user@example.com", Password: "pw",
		IMAPHost: "imap.example.com", SMTPHost: "smtp.example.com",
		IMAPPort: 993, SMTPPort: 587,
	})

	code, _ := totp.GenerateCode(secret, time.Now())
	w := call(t, h.Verify2FA, nil, Verify2FARequest{Challenge: challenge, Code: code})
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}

	// challenge 已消耗
	if h.pendingLogin.Get(challenge) != nil {
		t.Fatal("challenge should be consumed after successful verify")
	}
}

func TestVerify2FAWithBackupCodeConsumesIt(t *testing.T) {
	h := newTestAuthHandler(t)

	secret := auth.GenerateSecret()
	plain, hashed := auth.GenerateBackupCodes()
	if err := h.storage.SaveTwoFA(&storage.TwoFA{
		OwnerEmail:   "user@example.com",
		Secret:       secret,
		BackupHashes: hashed,
	}); err != nil {
		t.Fatalf("SaveTwoFA: %v", err)
	}

	challenge := h.pendingLogin.Create(&auth.PendingLogin{
		Email: "user@example.com", Password: "pw",
		IMAPHost: "imap.example.com", SMTPHost: "smtp.example.com",
		IMAPPort: 993, SMTPPort: 587,
	})

	w := call(t, h.Verify2FA, nil, Verify2FARequest{Challenge: challenge, Code: plain[0]})
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}

	// backup code 已消耗：hashes 少一個
	tf, _ := h.storage.GetTwoFA("user@example.com")
	if len(tf.BackupHashes) != auth.BackupCodeCount-1 {
		t.Fatalf("hashes after backup use = %d, want %d", len(tf.BackupHashes), auth.BackupCodeCount-1)
	}
	if auth.ValidateBackupCode(plain[0], tf.BackupHashes) >= 0 {
		t.Fatal("used backup code should no longer validate")
	}
}

func TestVerify2FAInvalidCode(t *testing.T) {
	h := newTestAuthHandler(t)
	secret := auth.GenerateSecret()
	if err := h.storage.SaveTwoFA(&storage.TwoFA{
		OwnerEmail:   "user@example.com",
		Secret:       secret,
		BackupHashes: []string{},
	}); err != nil {
		t.Fatalf("SaveTwoFA: %v", err)
	}

	challenge := h.pendingLogin.Create(&auth.PendingLogin{
		Email: "user@example.com", Password: "pw",
		IMAPHost: "imap.example.com", SMTPHost: "smtp.example.com",
		IMAPPort: 993, SMTPPort: 587,
	})

	w := call(t, h.Verify2FA, nil, Verify2FARequest{Challenge: challenge, Code: "000000"})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
	pl := h.pendingLogin.Get(challenge)
	if pl == nil || pl.FailedAttempts != 1 {
		t.Fatalf("FailedAttempts = %+v, want 1", pl)
	}
}

func TestVerify2FAUnknownChallenge(t *testing.T) {
	h := newTestAuthHandler(t)
	w := call(t, h.Verify2FA, nil, Verify2FARequest{Challenge: "nope", Code: "123456"})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
}

func TestVerify2FAWhenNotEnabled(t *testing.T) {
	h := newTestAuthHandler(t)
	challenge := h.pendingLogin.Create(&auth.PendingLogin{Email: "user@example.com"})
	w := call(t, h.Verify2FA, nil, Verify2FARequest{Challenge: challenge, Code: "123456"})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
}

func TestLoginRateLimited(t *testing.T) {
	h := newTestAuthHandler(t)
	for i := 0; i < loginMaxIP; i++ {
		h.pwLimiter.RecordFailure("login:ip:192.0.2.1")
	}
	w := call(t, h.Login, nil, LoginRequest{
		Email: "a@b.com", Password: "x", IMAPHost: "imap.b.com", SMTPHost: "smtp.b.com",
	})
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429 body=%s", w.Code, w.Body.String())
	}
}
