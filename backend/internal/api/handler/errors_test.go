package handler

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRespondInternalErrorDoesNotLeakDetails(t *testing.T) {
	rec := httptest.NewRecorder()
	respondInternalError(rec, "failed to connect", errors.New("dial tcp 10.0.0.5:993: connection refused"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "10.0.0.5") || strings.Contains(body, "dial tcp") {
		t.Fatalf("response leaked internal error: %s", body)
	}
	if !strings.Contains(body, "failed to connect") {
		t.Fatalf("missing public message: %s", body)
	}
}

func TestRespondNotFoundDoesNotLeakDetails(t *testing.T) {
	rec := httptest.NewRecorder()
	respondNotFound(rec, "message not found", errors.New("IMAP server said mailbox secret does not exist"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "IMAP server") || strings.Contains(body, "mailbox secret") {
		t.Fatalf("response leaked internal error: %s", body)
	}
}
