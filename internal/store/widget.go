package store

import (
	"context"

	"telesrv/internal/domain"
)

// WidgetStore persists shared bot web-widget definitions and their mutable
// public data (TL inputMediaWidget / inputMediaWidgetID / messageMediaWidget).
type WidgetStore interface {
	// CreateWidget stores a new shared widget definition and returns the
	// server-assigned WidgetID.
	CreateWidget(ctx context.Context, widget domain.BotWidget) (int64, error)
	// GetWidget loads a widget definition. A missing id returns found=false.
	GetWidget(ctx context.Context, widgetID int64) (domain.BotWidget, bool, error)
	// SetWidgetPublicData replaces the widget-level public data snapshot.
	SetWidgetPublicData(ctx context.Context, widgetID int64, publicData string, hash int64, cacheTime int) error

	// Profile-widget methods (Layer 235). A bot owns at most one profile widget,
	// keyed by its own user id and separate from the message-attached shared
	// widgets above. A missing bot returns found=false.
	GetProfileWidget(ctx context.Context, botUserID int64) (domain.BotProfileWidget, bool, error)
	// UpsertProfileWidget inserts or replaces the bot's profile widget.
	UpsertProfileWidget(ctx context.Context, widget domain.BotProfileWidget) error
	// GetProfileWidgetChatData loads the per-viewer chat_data a bot attached to
	// its profile widget; found=false when the bot never set one for that viewer.
	GetProfileWidgetChatData(ctx context.Context, botUserID, userID int64) (string, bool, error)
	// UpsertProfileWidgetChatData replaces the per-viewer chat_data.
	UpsertProfileWidgetChatData(ctx context.Context, botUserID, userID int64, chatData string) error
}
