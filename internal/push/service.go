package push

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"

	"go.uber.org/zap"

	"telesrv/internal/domain"
)

// errUnsupportedPushType is returned for token types this server cannot deliver
// to (stored, but never pushed).
var errUnsupportedPushType = errors.New("unsupported push token type")

// Notification is the JSON object the official clients render after decrypting
// the FCM `p` field, and (for web push) the object the service worker reads
// directly. Field names and meaning come from
// https://core.telegram.org/api/push-updates#notification-structure plus the
// Telegram Web K PushNotificationObject type.
type Notification struct {
	LocKey  string         `json:"loc_key"`
	LocArgs []string       `json:"loc_args,omitempty"`
	Custom  map[string]any `json:"custom,omitempty"`
	UserID  int64          `json:"user_id,omitempty"`
	Sound   string         `json:"sound,omitempty"`
	// Title/Description are used by the web service worker to render the
	// notification text directly (Android derives it from loc_key/loc_args).
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	RandomID    int64  `json:"random_id,omitempty"`
	// Muted marks a MESSAGE_MUTED badge refresh: the web client suppresses the
	// visible notification. Not serialized in the FCM payload.
	Muted bool `json:"-"`
}

// plaintext serialises the notification as the client expects: a 32-bit
// little-endian length followed by the JSON body.
func (n Notification) plaintext() ([]byte, error) {
	body, err := json.Marshal(n)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 4+len(body))
	binary.LittleEndian.PutUint32(out[:4], uint32(len(body)))
	copy(out[4:], body)
	return out, nil
}

// webPushPayload renders the object Telegram Web K's service worker expects
// (PushNotificationObject). The browser has already decrypted the RFC 8291
// payload by the time the worker sees it.
func (n Notification) webPushPayload(userID int64) ([]byte, error) {
	mute := "0"
	if n.Muted {
		mute = "1"
	}
	obj := map[string]any{
		"loc_key":     n.LocKey,
		"loc_args":    n.LocArgs,
		"custom":      n.Custom,
		"random_id":   n.RandomID,
		"description": n.Description,
		"title":       n.Title,
		"mute":        mute,
		"user_id":     userID,
	}
	if n.Sound != "" {
		obj["sound"] = n.Sound
	}
	return json.Marshal(obj)
}

// Service seals and delivers a notification to a user's registered devices,
// dispatching by token type (FCM, web push, Bark or ntfy).
type Service struct {
	fcm      Sender
	apns     APNsClient
	webPush  *WebPushSender
	bark     *BarkSender
	ntfy     *NtfySender
	hideText bool
	log      *zap.Logger
}

// NewService builds a push Service. Any sender may be nil; a token for a
// provider without a sender is skipped.
func NewService(fcm Sender, webPush *WebPushSender, log *zap.Logger) *Service {
	if log == nil {
		log = zap.NewNop()
	}
	return &Service{fcm: fcm, webPush: webPush, log: log}
}

// WithAPNs attaches the APNs sender; nil is ignored.
func (s *Service) WithAPNs(apns APNsClient) *Service {
	s.apns = apns
	return s
}

// WithBark attaches the Bark sender; nil is ignored.
func (s *Service) WithBark(bark *BarkSender) *Service {
	s.bark = bark
	return s
}

// WithNtfy attaches the ntfy sender; nil is ignored.
func (s *Service) WithNtfy(ntfy *NtfySender) *Service {
	s.ntfy = ntfy
	return s
}

// WithHideText drops the message body (keeps the sender/chat title) for the
// plaintext relays (Bark, ntfy), which do not seal the payload. TELESRV_PUSH_HIDE_TEXT.
func (s *Service) WithHideText(hide bool) *Service {
	s.hideText = hide
	return s
}

// relayNotification strips the message body when hide-text is on, so a plaintext
// relay never sees the conversation text.
func (s *Service) relayNotification(n Notification) Notification {
	if s.hideText {
		n.Description = ""
	}
	return n
}

// Send delivers a notification to one device token.
func (s *Service) Send(ctx context.Context, token domain.PushToken, n Notification) error {
	if s == nil {
		return errors.New("push: no service configured")
	}
	switch token.TokenType {
	case domain.PushTokenTypeFCM:
		if s.fcm == nil {
			return errors.New("push: no FCM sender configured")
		}
		if len(token.Secret) < 128 {
			return errSecretTooShort
		}
		plaintext, err := n.plaintext()
		if err != nil {
			return err
		}
		sealed, err := encryptPushPayload(token.Secret, plaintext)
		if err != nil {
			return err
		}
		return s.fcm.Send(ctx, token.Token, map[string]string{"p": sealed})
	case domain.PushTokenTypeAPNs:
		if s.apns == nil {
			return errors.New("push: no APNs sender configured")
		}
		payload, err := APNsPayload(token.Secret, n)
		if err != nil {
			return err
		}
		return s.apns.Send(ctx, token, payload)
	case domain.PushTokenTypeWebPush:
		if s.webPush == nil {
			return errNoWebPush
		}
		payload, err := n.webPushPayload(token.UserID)
		if err != nil {
			return err
		}
		return s.webPush.Send(ctx, token.Token, payload)
	case domain.PushTokenTypeBark:
		if s.bark == nil {
			return errNoBark
		}
		return s.bark.Send(ctx, token.Token, s.relayNotification(n))
	case domain.PushTokenTypeNtfy:
		if s.ntfy == nil {
			return errNoNtfy
		}
		return s.ntfy.Send(ctx, token.Token, s.relayNotification(n))
	default:
		return errUnsupportedPushType
	}
}
