package push

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"telesrv/internal/domain"
)

func TestNtfySenderSend(t *testing.T) {
	var gotPath, gotAuth string
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"id":"abc123"}`)
	}))
	defer srv.Close()

	sender, err := NewNtfySender(srv.URL, "tk_secret", time.Second)
	if err != nil {
		t.Fatalf("new ntfy: %v", err)
	}
	if err := sender.Send(context.Background(), "mytopic", Notification{Title: "Alice", Description: "hi there"}); err != nil {
		t.Fatalf("send: %v", err)
	}
	if gotPath != "/" {
		t.Fatalf("path = %q, want / (JSON publishing posts to the base URL)", gotPath)
	}
	if gotAuth != "Bearer tk_secret" {
		t.Fatalf("authorization = %q", gotAuth)
	}
	if got["topic"] != "mytopic" || got["title"] != "Alice" || got["message"] != "hi there" {
		t.Fatalf("ntfy payload = %v", got)
	}
	if got["priority"].(float64) != 3 {
		t.Fatalf("priority = %v, want 3", got["priority"])
	}

	if err := sender.Send(context.Background(), "mytopic", Notification{Muted: true}); err != nil {
		t.Fatalf("muted send: %v", err)
	}
	if got["priority"].(float64) != 1 {
		t.Fatalf("muted priority = %v, want 1", got["priority"])
	}

	token := `{"topic":"other","token":"tk_x","click":"srv://teleram.ru"}`
	if err := sender.Send(context.Background(), token, Notification{Title: "T", Description: "B"}); err != nil {
		t.Fatalf("json token send: %v", err)
	}
	if gotPath != "/" || gotAuth != "Bearer tk_x" || got["topic"] != "other" || got["click"] != "srv://teleram.ru" {
		t.Fatalf("json token: path=%q auth=%q topic=%v click=%v", gotPath, gotAuth, got["topic"], got["click"])
	}
}

func TestNtfySenderValidation(t *testing.T) {
	if _, err := NewNtfySender("", "", time.Second); err != errNoNtfy {
		t.Fatalf("empty server = %v, want errNoNtfy", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	sender, _ := NewNtfySender(srv.URL, "", time.Second)
	if err := sender.Send(context.Background(), "  ", Notification{}); err == nil {
		t.Fatal("empty topic accepted")
	}
}

func TestNtfySenderInvalidatesToken(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
		}))
		sender, _ := NewNtfySender(srv.URL, "", time.Second)
		if err := sender.Send(context.Background(), "topic", Notification{}); err != ErrTokenUnregistered {
			t.Fatalf("status %d => %v, want ErrTokenUnregistered", status, err)
		}
		srv.Close()
	}
}

func TestNtfySenderRejectsNonJSONSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "<html>proxy error</html>")
	}))
	defer srv.Close()
	sender, _ := NewNtfySender(srv.URL, "", time.Second)
	if err := sender.Send(context.Background(), "topic", Notification{}); err == nil {
		t.Fatal("HTML 2xx accepted as a successful publish")
	}
}

func TestServiceDispatchesNtfy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"id":"x"}`)
	}))
	defer srv.Close()
	sender, _ := NewNtfySender(srv.URL, "", time.Second)
	service := NewService(nil, nil, nil).WithNtfy(sender)
	if err := service.Send(context.Background(), domain.PushToken{TokenType: domain.PushTokenTypeNtfy, Token: "topic"}, Notification{Title: "t"}); err != nil {
		t.Fatalf("ntfy dispatch: %v", err)
	}
	if err := NewService(nil, nil, nil).Send(context.Background(), domain.PushToken{TokenType: domain.PushTokenTypeNtfy, Token: "topic"}, Notification{}); err != errNoNtfy {
		t.Fatalf("no ntfy sender = %v, want errNoNtfy", err)
	}
}

func TestServiceHideTextStripsRelayBody(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"id":"x"}`)
	}))
	defer srv.Close()
	sender, _ := NewNtfySender(srv.URL, "", time.Second)
	service := NewService(nil, nil, nil).WithNtfy(sender).WithHideText(true)
	if err := service.Send(context.Background(), domain.PushToken{TokenType: domain.PushTokenTypeNtfy, Token: "topic"}, Notification{Title: "Alice", Description: "secret text"}); err != nil {
		t.Fatalf("send: %v", err)
	}
	if got["message"] != "You have a new message" {
		t.Fatalf("hidden body = %v, want a generic message", got["message"])
	}
	if got["title"] != "Alice" {
		t.Fatalf("title = %v, want the sender name kept", got["title"])
	}
}
