package handler

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/johnwmail/e2mail/backend/internal/storage"
)

func TestParseOutgoingMessageIgnoresClientFromJSON(t *testing.T) {
	acc := &storage.Account{Email: "real@example.com"}
	req := httptest.NewRequest(http.MethodPost, "/api/mail/send",
		strings.NewReader(`{"from":"ceo@example.com","to":["dest@example.com"],"subject":"hi"}`))
	req.Header.Set("Content-Type", "application/json")
	msg, err := parseOutgoingMessage(req, acc)
	if err != nil {
		t.Fatalf("parseOutgoingMessage: %v", err)
	}
	if msg.From != acc.Email {
		t.Fatalf("From = %q, want %q", msg.From, acc.Email)
	}
}

func TestParseOutgoingMessageIgnoresClientFromMultipart(t *testing.T) {
	acc := &storage.Account{Email: "real@example.com"}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("from", "ceo@example.com")
	_ = mw.WriteField("to", "dest@example.com")
	_ = mw.WriteField("subject", "hi")
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/mail/send", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	msg, err := parseOutgoingMessage(req, acc)
	if err != nil {
		t.Fatalf("parseOutgoingMessage: %v", err)
	}
	if msg.From != acc.Email {
		t.Fatalf("From = %q, want %q", msg.From, acc.Email)
	}
}
