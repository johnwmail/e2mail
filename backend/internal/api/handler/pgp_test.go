package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
	"github.com/johnwmail/e2mail/backend/internal/api/middleware"
	"github.com/johnwmail/e2mail/backend/internal/crypto"
	"github.com/johnwmail/e2mail/backend/internal/session"
	"github.com/johnwmail/e2mail/backend/internal/storage"
)

func armoredKeyPair(t *testing.T) (pub, priv string) {
	t.Helper()
	entity, err := openpgp.NewEntity("Test User", "", "test@example.com", &packet.Config{
		Algorithm: packet.PubKeyAlgoEdDSA,
	})
	if err != nil {
		t.Fatalf("NewEntity: %v", err)
	}
	var pubArmored, privArmored bytes.Buffer
	pubWriter, err := armor.Encode(&pubArmored, openpgp.PublicKeyType, nil)
	if err != nil {
		t.Fatalf("armor public: %v", err)
	}
	if err := entity.Serialize(pubWriter); err != nil {
		t.Fatalf("Serialize public: %v", err)
	}
	if err := pubWriter.Close(); err != nil {
		t.Fatalf("close armor public: %v", err)
	}
	privWriter, err := armor.Encode(&privArmored, openpgp.PrivateKeyType, nil)
	if err != nil {
		t.Fatalf("armor private: %v", err)
	}
	if err := entity.SerializePrivate(privWriter, nil); err != nil {
		t.Fatalf("Serialize private: %v", err)
	}
	if err := privWriter.Close(); err != nil {
		t.Fatalf("close armor private: %v", err)
	}
	return pubArmored.String(), privArmored.String()
}

func pgpTestContext(t *testing.T) (context.Context, *PGPHandler) {
	t.Helper()
	store, err := storage.NewSQLiteStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	dek, err := crypto.GenerateDEK()
	if err != nil {
		t.Fatalf("GenerateDEK: %v", err)
	}
	sess := &session.Session{Email: "test@example.com"}
	ctx := context.WithValue(context.Background(), middleware.SessionContextKey, sess)
	ctx = context.WithValue(ctx, middleware.AuthContextKey, &middleware.AuthContext{Session: sess, DEK: dek})
	return ctx, NewPGPHandler(store)
}

func TestSaveKeyringRejectsDummyData(t *testing.T) {
	ctx, h := pgpTestContext(t)
	body := `{"publicKeyArmored":"pen-test-pub","encryptedPrivateKeyArmored":"pen-test-priv","fingerprint":"FP","keyId":"K"}`
	req := httptest.NewRequest(http.MethodPost, "/api/pgp/keyring", bytes.NewBufferString(body)).WithContext(ctx)
	rec := httptest.NewRecorder()
	h.SaveKeyring(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestSaveKeyringAcceptsValidArmoredPair(t *testing.T) {
	ctx, h := pgpTestContext(t)
	pub, priv := armoredKeyPair(t)
	payload, _ := json.Marshal(map[string]string{
		"publicKeyArmored":           pub,
		"encryptedPrivateKeyArmored": priv,
		"fingerprint":                "FP",
		"keyId":                      "K",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/pgp/keyring", bytes.NewReader(payload)).WithContext(ctx)
	rec := httptest.NewRecorder()
	h.SaveKeyring(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestSaveKeyringRejectsMismatchedKeys(t *testing.T) {
	ctx, h := pgpTestContext(t)
	pub1, _ := armoredKeyPair(t)
	_, priv2 := armoredKeyPair(t)
	payload, _ := json.Marshal(map[string]string{
		"publicKeyArmored":           pub1,
		"encryptedPrivateKeyArmored": priv2,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/pgp/keyring", bytes.NewReader(payload)).WithContext(ctx)
	rec := httptest.NewRecorder()
	h.SaveKeyring(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("mismatched keys status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}
