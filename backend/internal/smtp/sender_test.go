package smtp

import (
	"strings"
	"testing"
)

func TestBuildMIMEMessageSanitizesHeaders(t *testing.T) {
	s := NewSender()
	raw, err := s.BuildMIMEMessage(OutgoingMessage{
		From:       "alice@example.com",
		To:         []string{"bob@example.com"},
		Subject:    "hello\r\nBcc: evil@example.com",
		InReplyTo:  "<x@example.com>\r\nX-Evil: 1",
		References: "<a@example.com>\r\nX-Evil: 2",
		TextBody:   "body",
		Attachments: []OutgoingAttachment{{
			Filename:    "a\r\nb.txt",
			ContentType: "text/plain\r\nX-Evil: 3",
			Data:        []byte("x"),
		}},
	})
	if err != nil {
		t.Fatalf("BuildMIMEMessage: %v", err)
	}
	for _, bad := range []string{"\r\nBcc: evil@example.com", "\r\nX-Evil: 1", "\r\nX-Evil: 2", "\r\nX-Evil: 3"} {
		if strings.Contains(string(raw), bad) {
			t.Fatalf("header injection survived: %q", bad)
		}
	}
}
