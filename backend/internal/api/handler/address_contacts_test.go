package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAddressContactRejectsMalformedEmail(t *testing.T) {
	h := NewAddressContactsHandler(nil, t.TempDir())
	ctx := contactCtx("owner@example.com")

	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		path    string
	}{
		{"create", h.CreateAddressContact, "/api/contacts"},
		{"create-from-email", h.CreateFromEmail, "/api/contacts/from-email"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.NewReader(`{"email":"not-an-email"}`)
			req := httptest.NewRequest(http.MethodPost, tc.path, body).WithContext(ctx)
			rec := httptest.NewRecorder()
			tc.handler(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestAvatarFilePathRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	good, ok := avatarFilePath(dir, "avatars/abc/contact.png")
	if !ok || !strings.HasPrefix(good, dir) {
		t.Fatalf("valid avatar path rejected: %q %v", good, ok)
	}
	for _, rel := range []string{
		"../secret",
		"avatars/../../secret",
		"/etc/passwd",
		"other/file.png",
		"",
	} {
		if _, ok := avatarFilePath(dir, rel); ok {
			t.Errorf("avatarFilePath(%q) accepted traversal/outside path", rel)
		}
	}
}
