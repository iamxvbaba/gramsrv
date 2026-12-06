package serverless

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBotAPIProxyInvokesHandlerWithToken(t *testing.T) {
	var gotPath string
	var gotBody []byte
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":5}}`))
	})
	proxy := &BotAPIProxy{
		Handler: handler,
		Token:   func(context.Context, int64) (string, error) { return "123:secret", nil },
	}
	out, err := proxy.Call(context.Background(), App{ID: "app1", BotID: 123}, "sendMessage", json.RawMessage(`{"chat_id":1,"text":"hi"}`))
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if gotPath != "/bot123:secret/sendMessage" {
		t.Fatalf("path = %q", gotPath)
	}
	if !strings.Contains(string(gotBody), `"hi"`) {
		t.Fatalf("body = %s", gotBody)
	}
	if string(out) != `{"ok":true,"result":{"message_id":5}}` {
		t.Fatalf("envelope = %s", out)
	}
}

func TestBotAPIProxyUnavailableWithoutHandler(t *testing.T) {
	proxy := &BotAPIProxy{}
	if _, err := proxy.Call(context.Background(), App{}, "sendMessage", nil); err != ErrHostUnavailable {
		t.Fatalf("err = %v, want ErrHostUnavailable", err)
	}
}

func TestEgressClientRejectsLoopbackFetch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()
	host := &RuntimeHost{} // default egress client blocks loopback
	if _, err := host.Fetch(context.Background(), App{ID: "app1"}, server.URL, nil); err == nil {
		t.Fatal("default egress client must not reach loopback")
	}
}
