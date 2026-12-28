package session

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/johnwmail/e2mail/backend/internal/storage"
)

var (
	ErrSessionNotFound = errors.New("session not found")
	ErrSessionExpired  = errors.New("session expired")
)

// DefaultMaxAge 是會話的絕對壽命上限：即使持續活躍，超過此時間亦必須重新登入。
// 防止被盜 token 長期續命；可用 NewMemoryStoreWithMaxAge 覆寫。
const DefaultMaxAge = 7 * 24 * time.Hour

// Session 儲存使用者於記憶體中的會話。密碼一律加密存 DB（見 storage.Account），
// Session 只保留解鎖後嘅 DEK，用嚟解密每個帳號嘅 IMAP/SMTP 密碼。
type Session struct {
	ID           string            `json:"id"`
	Email        string            `json:"email"`    // 登入者（owner user_email）
	Username     string            `json:"username"` // 首帳號認證使用者名稱
	Accounts     []storage.Account `json:"accounts"` // 帳號設定（密碼欄位 json:"-"）
	EncryptedDEK string            `json:"-"`        // AES-GCM(serverKey, DEK)，不對外序列化
	CreatedAt    time.Time         `json:"createdAt"`
	LastActiveAt time.Time         `json:"lastActiveAt"`
}

// Store 會話管理介面
type Store interface {
	Create(sess *Session, dek []byte) (*Session, error)
	Get(id string) (*Session, error)
	GetDecryptedDEK(sess *Session) ([]byte, error)
	Touch(id string) error
	UpdateAccounts(id string, accounts []storage.Account) (*Session, error)
	Delete(id string) error
	// DeleteOtherSessions 刪除同一使用者嘅其他會話，保留 keepID（當前會話），
	// 回傳被撤銷嘅會話 ID 以便呼叫者清理連線池／IDLE 監聽。
	DeleteOtherSessions(email, keepID string) []string
	Close() error
}

// MemoryStore 基於記憶體並發安全的 Session Store 實作
type MemoryStore struct {
	mu         sync.RWMutex
	sessions   map[string]*Session
	ttl        time.Duration
	maxAge     time.Duration
	cipherGCM  cipher.AEAD
	stopTicker chan struct{}
}

// NewMemoryStore 初始化記憶體 Session Store，若 masterKey 為空則自動隨機產生 32 bytes Key。
// 會話絕對壽命使用 DefaultMaxAge。
func NewMemoryStore(ttl time.Duration, masterKey []byte) (*MemoryStore, error) {
	return NewMemoryStoreWithMaxAge(ttl, DefaultMaxAge, masterKey)
}

// NewMemoryStoreWithMaxAge 與 NewMemoryStore 相同，但可自訂絕對壽命上限。
// maxAge <= 0 時使用 DefaultMaxAge；maxAge 小於 idle TTL 時以 idle TTL 為準。
func NewMemoryStoreWithMaxAge(ttl, maxAge time.Duration, masterKey []byte) (*MemoryStore, error) {
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	if maxAge <= 0 {
		maxAge = DefaultMaxAge
	}
	if maxAge < ttl {
		maxAge = ttl
	}
	if len(masterKey) == 0 {
		masterKey = make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, masterKey); err != nil {
			return nil, fmt.Errorf("failed to generate random encryption key: %w", err)
		}
	} else if len(masterKey) != 32 {
		return nil, errors.New("masterKey must be exactly 32 bytes for AES-256")
	}

	block, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, fmt.Errorf("failed to create AES cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("failed to create GCM: %w", err)
	}

	ms := &MemoryStore{
		sessions:   make(map[string]*Session),
		ttl:        ttl,
		maxAge:     maxAge,
		cipherGCM:  gcm,
		stopTicker: make(chan struct{}),
	}

	go ms.startCleaner(ttl / 2)
	return ms, nil
}

// expired 判斷會話是否已超過 idle TTL 或絕對壽命上限。
func (ms *MemoryStore) expired(sess *Session, now time.Time) bool {
	return now.Sub(sess.LastActiveAt) > ms.ttl || now.Sub(sess.CreatedAt) > ms.maxAge
}

// encrypt 使用 AES-256-GCM 加密敏感資料（用 server key）
func (ms *MemoryStore) encrypt(plaintext []byte) (string, error) {
	nonce := make([]byte, ms.cipherGCM.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ciphertext := ms.cipherGCM.Seal(nonce, nonce, plaintext, nil)
	return base64.StdEncoding.EncodeToString(ciphertext), nil
}

// decrypt 使用 AES-256-GCM 解密資料
func (ms *MemoryStore) decrypt(encryptedBase64 string) ([]byte, error) {
	data, err := base64.StdEncoding.DecodeString(encryptedBase64)
	if err != nil {
		return nil, err
	}
	nonceSize := ms.cipherGCM.NonceSize()
	if len(data) < nonceSize {
		return nil, errors.New("ciphertext too short")
	}
	nonce, ciphertext := data[:nonceSize], data[nonceSize:]
	plaintext, err := ms.cipherGCM.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt DEK: %w", err)
	}
	return plaintext, nil
}

// Create 建立並加密儲存新會話（DEK 加密後存記憶體）
func (ms *MemoryStore) Create(sess *Session, dek []byte) (*Session, error) {
	if len(dek) == 0 {
		return nil, errors.New("dek cannot be empty")
	}
	encDEK, err := ms.encrypt(dek)
	if err != nil {
		return nil, fmt.Errorf("failed to encrypt session DEK: %w", err)
	}

	if sess.ID == "" {
		sess.ID = uuid.New().String()
	}
	now := time.Now()
	sess.EncryptedDEK = encDEK
	sess.CreatedAt = now
	sess.LastActiveAt = now

	ms.mu.Lock()
	ms.sessions[sess.ID] = sess
	ms.mu.Unlock()

	return sess, nil
}

// Get 取得 Session 並驗證是否過期
func (ms *MemoryStore) Get(id string) (*Session, error) {
	now := time.Now()
	ms.mu.RLock()
	sess, exists := ms.sessions[id]
	expired := exists && ms.expired(sess, now)
	ms.mu.RUnlock()

	if !exists {
		return nil, ErrSessionNotFound
	}

	if expired {
		_ = ms.Delete(id)
		return nil, ErrSessionExpired
	}

	return sess, nil
}

// GetDecryptedDEK 取得解密後的 DEK
func (ms *MemoryStore) GetDecryptedDEK(sess *Session) ([]byte, error) {
	return ms.decrypt(sess.EncryptedDEK)
}

// Touch 更新會話活躍時間（copy-on-write，避免同請求讀取共享 pointer race）
func (ms *MemoryStore) Touch(id string) error {
	ms.mu.Lock()
	defer ms.mu.Unlock()

	sess, exists := ms.sessions[id]
	if !exists {
		return ErrSessionNotFound
	}
	now := time.Now()
	if ms.expired(sess, now) {
		delete(ms.sessions, id)
		return ErrSessionExpired
	}
	cp := *sess
	cp.LastActiveAt = now
	ms.sessions[id] = &cp
	return nil
}

// UpdateAccounts 以 copy-on-write 替換會話內嘅 accounts snapshot，避免並發讀寫 race。
// 回傳更新後嘅新 Session；呼叫者應使用回傳值，唔應再修改舊 pointer。
func (ms *MemoryStore) UpdateAccounts(id string, accounts []storage.Account) (*Session, error) {
	ms.mu.Lock()
	defer ms.mu.Unlock()

	sess, exists := ms.sessions[id]
	if !exists {
		return nil, ErrSessionNotFound
	}
	if ms.expired(sess, time.Now()) {
		delete(ms.sessions, id)
		return nil, ErrSessionExpired
	}
	cp := *sess
	cp.Accounts = append([]storage.Account(nil), accounts...)
	ms.sessions[id] = &cp
	return &cp, nil
}

// Delete 移除指定 Session
func (ms *MemoryStore) Delete(id string) error {
	ms.mu.Lock()
	delete(ms.sessions, id)
	ms.mu.Unlock()
	return nil
}

// DeleteOtherSessions 刪除同一 email 嘅其他 session，保留 keepID。
func (ms *MemoryStore) DeleteOtherSessions(email, keepID string) []string {
	email = strings.ToLower(strings.TrimSpace(email))
	ms.mu.Lock()
	defer ms.mu.Unlock()

	var revoked []string
	for id, sess := range ms.sessions {
		if id == keepID {
			continue
		}
		if strings.ToLower(strings.TrimSpace(sess.Email)) == email {
			delete(ms.sessions, id)
			revoked = append(revoked, id)
		}
	}
	return revoked
}

// startCleaner 定期清理過期的 Session
func (ms *MemoryStore) startCleaner(interval time.Duration) {
	if interval < time.Minute {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			ms.mu.Lock()
			now := time.Now()
			for id, sess := range ms.sessions {
				if ms.expired(sess, now) {
					delete(ms.sessions, id)
				}
			}
			ms.mu.Unlock()
		case <-ms.stopTicker:
			return
		}
	}
}

// Close 關閉清理協程
func (ms *MemoryStore) Close() error {
	close(ms.stopTicker)
	return nil
}
