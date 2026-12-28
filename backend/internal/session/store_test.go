package session

import (
	"testing"
	"time"

	"github.com/johnwmail/e2mail/backend/internal/storage"
)

func newTestStore(t *testing.T) *MemoryStore {
	t.Helper()
	ms, err := NewMemoryStore(10*time.Minute, nil)
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	t.Cleanup(func() { _ = ms.Close() })
	return ms
}

func TestCreateGetAndDecryptDEK(t *testing.T) {
	ms := newTestStore(t)

	dek := []byte{1, 2, 3, 4, 5}
	sess, err := ms.Create(&Session{Email: "a@b.c", Username: "a"}, dek)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if sess.ID == "" {
		t.Fatal("expected generated session id")
	}
	if sess.CreatedAt.IsZero() || sess.LastActiveAt.IsZero() {
		t.Fatal("timestamps should be set")
	}

	got, err := ms.Get(sess.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Email != "a@b.c" {
		t.Fatalf("email = %q, want a@b.c", got.Email)
	}

	b, err := ms.GetDecryptedDEK(got)
	if err != nil {
		t.Fatalf("GetDecryptedDEK: %v", err)
	}
	if got2 := string(b); got2 != string(dek) {
		t.Fatalf("DEK = %q, want %q", got2, string(dek))
	}
}

func TestCreatePreservesProvidedID(t *testing.T) {
	ms := newTestStore(t)
	sess, err := ms.Create(&Session{ID: "fixed-id", Email: "a@b.c"}, []byte("pw"))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if sess.ID != "fixed-id" {
		t.Fatalf("id = %q, want fixed-id", sess.ID)
	}
	if _, err := ms.Get("fixed-id"); err != nil {
		t.Fatalf("Get: %v", err)
	}
}

func TestGetNotFound(t *testing.T) {
	ms := newTestStore(t)
	if _, err := ms.Get("missing"); err != ErrSessionNotFound {
		t.Fatalf("Get(missing) err = %v, want ErrSessionNotFound", err)
	}
}

func TestTouchNotFound(t *testing.T) {
	ms := newTestStore(t)
	if err := ms.Touch("missing"); err != ErrSessionNotFound {
		t.Fatalf("Touch(missing) err = %v, want ErrSessionNotFound", err)
	}
}

func TestTouchUpdatesLastActiveAt(t *testing.T) {
	ms := newTestStore(t)
	sess, _ := ms.Create(&Session{Email: "a@b.c"}, []byte("pw"))
	old := sess.LastActiveAt

	time.Sleep(2 * time.Millisecond)
	if err := ms.Touch(sess.ID); err != nil {
		t.Fatalf("Touch: %v", err)
	}

	fresh, _ := ms.Get(sess.ID)
	if !fresh.LastActiveAt.After(old) {
		t.Fatal("LastActiveAt should be updated by Touch")
	}
}

func TestExpiredSession(t *testing.T) {
	ms, err := NewMemoryStore(50*time.Millisecond, nil)
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	defer func() { _ = ms.Close() }()

	sess, _ := ms.Create(&Session{Email: "a@b.c"}, []byte("pw"))
	time.Sleep(80 * time.Millisecond)

	if _, err := ms.Get(sess.ID); err != ErrSessionExpired {
		t.Fatalf("Get expired err = %v, want ErrSessionExpired", err)
	}
}

func TestAbsoluteSessionMaxAge(t *testing.T) {
	ms, err := NewMemoryStoreWithMaxAge(time.Hour, 2*time.Hour, nil)
	if err != nil {
		t.Fatalf("NewMemoryStoreWithMaxAge: %v", err)
	}
	defer func() { _ = ms.Close() }()

	sess, _ := ms.Create(&Session{Email: "a@b.c"}, []byte("pw"))

	// idle 仍然新鮮，但創建時間已超過絕對壽命上限。
	ms.mu.Lock()
	sess.CreatedAt = time.Now().Add(-3 * time.Hour)
	ms.mu.Unlock()

	if _, err := ms.Get(sess.ID); err != ErrSessionExpired {
		t.Fatalf("Get err = %v, want ErrSessionExpired", err)
	}
}

func TestTouchRejectsSessionPastMaxAge(t *testing.T) {
	ms, err := NewMemoryStoreWithMaxAge(time.Hour, 2*time.Hour, nil)
	if err != nil {
		t.Fatalf("NewMemoryStoreWithMaxAge: %v", err)
	}
	defer func() { _ = ms.Close() }()

	sess, _ := ms.Create(&Session{Email: "a@b.c"}, []byte("pw"))
	ms.mu.Lock()
	sess.CreatedAt = time.Now().Add(-3 * time.Hour)
	ms.mu.Unlock()

	if err := ms.Touch(sess.ID); err != ErrSessionExpired {
		t.Fatalf("Touch err = %v, want ErrSessionExpired", err)
	}
	if _, err := ms.Get(sess.ID); err != ErrSessionNotFound {
		t.Fatalf("Get after expired Touch err = %v, want ErrSessionNotFound", err)
	}
}

func TestDelete(t *testing.T) {
	ms := newTestStore(t)
	sess, _ := ms.Create(&Session{Email: "a@b.c"}, []byte("pw"))
	if err := ms.Delete(sess.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := ms.Get(sess.ID); err != ErrSessionNotFound {
		t.Fatalf("Get after Delete err = %v, want ErrSessionNotFound", err)
	}
}

func TestDeleteOtherSessions(t *testing.T) {
	ms := newTestStore(t)
	a1, _ := ms.Create(&Session{Email: "alice@example.com"}, []byte("pw"))
	a2, _ := ms.Create(&Session{Email: "ALICE@example.com"}, []byte("pw"))
	b, _ := ms.Create(&Session{Email: "bob@example.com"}, []byte("pw"))

	revoked := ms.DeleteOtherSessions("alice@example.com", a1.ID)
	if len(revoked) != 1 || revoked[0] != a2.ID {
		t.Fatalf("revoked = %v, want [%s]", revoked, a2.ID)
	}
	if _, err := ms.Get(a1.ID); err != nil {
		t.Fatalf("current session should remain: %v", err)
	}
	if _, err := ms.Get(a2.ID); err != ErrSessionNotFound {
		t.Fatalf("other session of same user should be deleted: %v", err)
	}
	if _, err := ms.Get(b.ID); err != nil {
		t.Fatalf("other user's session should remain: %v", err)
	}
}

func TestUpdateAccountsIsCopyOnWrite(t *testing.T) {
	ms := newTestStore(t)
	sess, _ := ms.Create(&Session{
		Email:    "a@example.com",
		Accounts: []storage.Account{{ID: "old"}},
	}, []byte("pw"))

	updated, err := ms.UpdateAccounts(sess.ID, []storage.Account{{ID: "new"}})
	if err != nil {
		t.Fatalf("UpdateAccounts: %v", err)
	}
	if len(updated.Accounts) != 1 || updated.Accounts[0].ID != "new" {
		t.Fatalf("updated accounts = %+v", updated.Accounts)
	}
	if len(sess.Accounts) != 1 || sess.Accounts[0].ID != "old" {
		t.Fatalf("old snapshot must stay immutable, got %+v", sess.Accounts)
	}
	got, _ := ms.Get(sess.ID)
	if len(got.Accounts) != 1 || got.Accounts[0].ID != "new" {
		t.Fatalf("Get returned stale accounts: %+v", got.Accounts)
	}
}

func TestInvalidMasterKeyLength(t *testing.T) {
	if _, err := NewMemoryStore(time.Minute, []byte("too-short")); err == nil {
		t.Fatal("expected error for non-32-byte master key")
	}
}

func TestCreateRejectsEmptyDEK(t *testing.T) {
	ms := newTestStore(t)
	if _, err := ms.Create(&Session{Email: "a@b.c"}, nil); err == nil {
		t.Fatal("expected error for empty dek")
	}
}

func TestTamperedCiphertext(t *testing.T) {
	ms := newTestStore(t)
	sess, _ := ms.Create(&Session{Email: "a@b.c"}, []byte("pw"))

	sess.EncryptedDEK = sess.EncryptedDEK[:len(sess.EncryptedDEK)-4] + "AAAA"
	if _, err := ms.GetDecryptedDEK(sess); err == nil {
		t.Fatal("expected decryption error for tampered ciphertext")
	}
}
