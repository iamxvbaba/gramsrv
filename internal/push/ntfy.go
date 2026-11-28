package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// errNoNtfy means ntfy delivery was requested without a configured server.
var errNoNtfy = errors.New("ntfy is not configured")

// ntfySubscription is the optional JSON form of an ntfy token. A bare token is
// treated as the topic name. The server URL is operator-configured
// (TELESRV_PUSH_NTFY_SERVER) and deliberately NOT taken from the token, so a
// client cannot direct the server at an arbitrary address (SSRF).
type ntfySubscription struct {
	Topic    string   `json:"topic"`
	Token    string   `json:"token"`
	Click    string   `json:"click"`
	Tags     []string `json:"tags"`
	Priority int      `json:"priority"`
}

func parseNtfyToken(token string) ntfySubscription {
	var sub ntfySubscription
	if err := json.Unmarshal([]byte(token), &sub); err == nil && sub.Topic != "" {
		return sub
	}
	return ntfySubscription{Topic: strings.TrimSpace(token)}
}

// NtfySender delivers notifications through a (self-hosted) ntfy server. See
// https://ntfy.sh and https://github.com/binwiederhier/ntfy.
type NtfySender struct {
	server    string
	authToken string
	client    *http.Client
}

// NewNtfySender builds an ntfy sender. server is required (empty disables ntfy);
// authToken is an optional bearer token for protected self-hosted servers.
func NewNtfySender(server, authToken string, timeout time.Duration) (*NtfySender, error) {
	server = strings.TrimRight(strings.TrimSpace(server), "/")
	if server == "" {
		return nil, errNoNtfy
	}
	if !strings.HasPrefix(server, "http://") && !strings.HasPrefix(server, "https://") {
		server = "https://" + server
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &NtfySender{
		server:    server,
		authToken: authToken,
		client:    &http.Client{Timeout: timeout, CheckRedirect: noRedirect},
	}, nil
}

// Send publishes one notification to the ntfy topic. ntfy JSON publishing uses
// POST {server}/ with the topic in the body.
func (s *NtfySender) Send(ctx context.Context, token string, n Notification) error {
	sub := parseNtfyToken(token)
	if sub.Topic == "" {
		return errors.New("ntfy: empty topic")
	}
	title := clampNotificationText(strings.TrimSpace(n.Title))
	if title == "" {
		title = "Telegram"
	}
	message := clampNotificationText(strings.TrimSpace(n.Description))
	if message == "" {
		message = "You have a new message"
	}
	priority := sub.Priority
	if priority == 0 {
		// 3 is ntfy's neutral "default"; reserve 4/5 for explicit cases.
		priority = 3
	}
	if n.Muted {
		// MESSAGE_MUTED: silent badge refresh.
		priority = 1
	}
	payload := map[string]any{
		"topic":    sub.Topic,
		"title":    title,
		"message":  message,
		"priority": priority,
	}
	if sub.Click != "" {
		payload["click"] = sub.Click
	}
	if len(sub.Tags) > 0 {
		payload["tags"] = sub.Tags
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.server+"/", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if auth := firstNonEmpty(sub.Token, s.authToken); auth != "" {
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return ErrTokenUnregistered
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("ntfy: status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	// A success must be ntfy's JSON acknowledgement; a 2xx that is an HTML error
	// page from a misconfigured proxy is not a real publish.
	var ack struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(respBody, &ack); err != nil || ack.ID == "" {
		return fmt.Errorf("ntfy: unexpected 2xx response: %s", strings.TrimSpace(string(respBody)))
	}
	return nil
}
