package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/johnwmail/e2mail/backend/internal/api/middleware"
	"github.com/johnwmail/e2mail/backend/internal/crypto"
	"github.com/johnwmail/e2mail/backend/internal/storage"
	"github.com/johnwmail/e2mail/backend/pkg/response"
)

// PGPHandler 處理個人 PGP 雲端金鑰包之備份與跨裝置同步（儲存於 SQLite）
type PGPHandler struct {
	store storage.Store
}

// NewPGPHandler 初始化 PGPHandler
func NewPGPHandler(store storage.Store) *PGPHandler {
	return &PGPHandler{store: store}
}

// SaveKeyring 儲存或更新使用者的加密金鑰包
// 雙保險：前端已用 PGP passphrase 加密 private key armor；server 再以 DEK 加密落盤（zero-knowledge）。
func (h *PGPHandler) SaveKeyring(w http.ResponseWriter, r *http.Request) {
	authCtx := middleware.GetAccountContext(r.Context())
	sess, ok := middleware.GetSessionFromContext(r.Context())
	if !ok || sess.Email == "" || authCtx == nil {
		response.Unauthorized(w, "unauthorized session")
		return
	}

	var req storage.Keyring
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondBodyParseError(w, err, "invalid json body: "+err.Error())
		return
	}

	if req.EncryptedPrivateKeyArmored == "" || req.PublicKeyArmored == "" {
		response.BadRequest(w, "publicKeyArmored and encryptedPrivateKeyArmored are required")
		return
	}
	if err := validateKeyring(req.PublicKeyArmored, req.EncryptedPrivateKeyArmored); err != nil {
		response.BadRequest(w, err.Error())
		return
	}

	req.Email = sess.Email

	// Server-side 再加密：用 DEK 加密 passphrase-armor（存嘅係 DEK_ciphertext）
	if len(authCtx.DEK) > 0 {
		if enc, err := crypto.Encrypt(authCtx.DEK, []byte(req.EncryptedPrivateKeyArmored)); err == nil {
			req.EncryptedPrivateKeyArmored = enc
		}
	}

	if err := h.store.SaveKeyring(&req, authCtx.DEK); err != nil {
		respondInternalError(w, "failed to persist keyring", err)
		return
	}

	response.Success(w, map[string]interface{}{
		"message":   "encrypted keyring synced successfully",
		"updatedAt": req.UpdatedAt,
	})
}

// GetKeyring 取得使用者的加密金鑰包（若無則回傳空）
func (h *PGPHandler) GetKeyring(w http.ResponseWriter, r *http.Request) {
	authCtx := middleware.GetAccountContext(r.Context())
	sess, ok := middleware.GetSessionFromContext(r.Context())
	if !ok || sess.Email == "" || authCtx == nil {
		response.Unauthorized(w, "unauthorized session")
		return
	}

	payload, err := h.store.GetKeyring(sess.Email, authCtx.DEK)
	if err != nil {
		respondInternalError(w, "failed to read keyring", err)
		return
	}
	if payload == nil {
		response.Success(w, nil)
		return
	}

	// 解開 server-side DEK 加密層（backward compat：解唔到就當係舊明文 armor）
	if len(authCtx.DEK) > 0 {
		if dec, dErr := crypto.Decrypt(authCtx.DEK, payload.EncryptedPrivateKeyArmored); dErr == nil {
			payload.EncryptedPrivateKeyArmored = string(dec)
		}
	}

	response.Success(w, payload)
}

// DeleteKeyring 刪除使用者的雲端金鑰包
func (h *PGPHandler) DeleteKeyring(w http.ResponseWriter, r *http.Request) {
	sess, ok := middleware.GetSessionFromContext(r.Context())
	if !ok || sess.Email == "" {
		response.Unauthorized(w, "unauthorized session")
		return
	}

	if err := h.store.DeleteKeyring(sess.Email); err != nil {
		respondInternalError(w, "failed to delete keyring", err)
		return
	}

	response.Success(w, map[string]string{
		"message": "cloud keyring deleted successfully",
	})
}

// validateKeyring 驗證上傳嘅 OpenPGP armored public/private key 真係可解析而且配對。
// 防止用戶用任意非空字串滿足 REQUIRE_PGP onboarding gate。
func validateKeyring(publicArmored, encryptedPrivateArmored string) error {
	pubEntities, err := openpgp.ReadArmoredKeyRing(strings.NewReader(publicArmored))
	if err != nil {
		return errors.New("invalid publicKeyArmored: not a valid armored OpenPGP public key")
	}
	var pub *openpgp.Entity
	for _, e := range pubEntities {
		if e != nil && e.PrivateKey == nil && e.PrimaryKey != nil {
			pub = e
			break
		}
	}
	if pub == nil {
		return errors.New("invalid publicKeyArmored: no public key found")
	}

	privEntities, err := openpgp.ReadArmoredKeyRing(strings.NewReader(encryptedPrivateArmored))
	if err != nil {
		return errors.New("invalid encryptedPrivateKeyArmored: not a valid armored OpenPGP private key")
	}
	var priv *openpgp.Entity
	for _, e := range privEntities {
		if e != nil && e.PrivateKey != nil && e.PrimaryKey != nil {
			priv = e
			break
		}
	}
	if priv == nil {
		return errors.New("invalid encryptedPrivateKeyArmored: no private key found")
	}
	if pub.PrimaryKey.KeyId != priv.PrimaryKey.KeyId {
		return errors.New("public and private key do not match")
	}
	return nil
}
