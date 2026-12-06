package serverless

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.uber.org/zap"

	"telesrv/internal/domain"
)

// UpdateFetcher is the durable per-bot update queue the Bot API gateway exposes.
// The RPC router implements it.
type UpdateFetcher interface {
	BotAPIUpdates(ctx context.Context, botID int64, offset int64) ([]domain.UpdateEvent, error)
	ConfirmBotAPIWebhookDelivery(ctx context.Context, botID, updateID int64) error
	AcquireBotAPIWebhookLease(ctx context.Context, botID int64, owner string, ttl time.Duration) (bool, error)
	ReleaseBotAPIWebhookLease(ctx context.Context, botID int64, owner string) error
}

// Projector turns an update event into its Bot API update object, the update-type
// key (the handler name, e.g. "message"), and whether it is projectable.
type Projector func(event domain.UpdateEvent) (map[string]any, string, bool)

// DispatcherConfig configures the update dispatcher.
type DispatcherConfig struct {
	Store    Store
	Engine   Engine
	Fetcher  UpdateFetcher
	Project  Projector
	Logger   *zap.Logger
	Interval time.Duration
	// Batch bounds updates processed per bot per scan. Zero means 100.
	Batch int
}

// Dispatcher routes incoming Telegram updates to a serverless bot's
// handlers/<type>.js modules. Bots without a matching handler ignore the update,
// and the update is confirmed either way so the queue advances.
type Dispatcher struct {
	store    Store
	engine   Engine
	fetcher  UpdateFetcher
	project  Projector
	logger   *zap.Logger
	interval time.Duration
	batch    int
	owner    string
}

// NewDispatcher builds an update dispatcher.
func NewDispatcher(cfg DispatcherConfig) (*Dispatcher, error) {
	if cfg.Store == nil || cfg.Engine == nil || cfg.Fetcher == nil || cfg.Project == nil {
		return nil, errors.New("serverless: dispatcher needs a store, engine, fetcher and projector")
	}
	if cfg.Logger == nil {
		cfg.Logger = zap.NewNop()
	}
	if cfg.Interval <= 0 {
		cfg.Interval = time.Second
	}
	if cfg.Batch <= 0 {
		cfg.Batch = 100
	}
	return &Dispatcher{
		store:    cfg.Store,
		engine:   cfg.Engine,
		fetcher:  cfg.Fetcher,
		project:  cfg.Project,
		logger:   cfg.Logger,
		interval: cfg.Interval,
		batch:    cfg.Batch,
		owner:    fmt.Sprintf("serverless-%d", time.Now().UnixNano()),
	}, nil
}

// Run polls and dispatches until the context is cancelled.
func (d *Dispatcher) Run(ctx context.Context) {
	d.scan(ctx)
	ticker := time.NewTicker(d.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.scan(ctx)
		}
	}
}

func (d *Dispatcher) scan(ctx context.Context) {
	apps, err := d.store.Apps(ctx)
	if err != nil {
		d.logger.Warn("serverless list apps", zap.Error(err))
		return
	}
	for _, app := range apps {
		if app.BotID == 0 {
			continue
		}
		if err := d.deliver(ctx, app); err != nil {
			d.logger.Warn("serverless dispatch", zap.String("app", app.ID), zap.Error(err))
		}
	}
}

func (d *Dispatcher) deliver(ctx context.Context, app App) error {
	acquired, err := d.fetcher.AcquireBotAPIWebhookLease(ctx, app.BotID, d.owner, 30*time.Second)
	if err != nil || !acquired {
		return err
	}
	released := false
	defer func() {
		if released {
			return
		}
		releaseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = d.fetcher.ReleaseBotAPIWebhookLease(releaseCtx, app.BotID, d.owner)
	}()

	events, err := d.fetcher.BotAPIUpdates(ctx, app.BotID, 0)
	if err != nil {
		return err
	}
	if len(events) == 0 {
		released = true
		releaseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = d.fetcher.ReleaseBotAPIWebhookLease(releaseCtx, app.BotID, d.owner)
		return nil
	}
	snapshot, err := d.store.Snapshot(ctx, app.ID)
	if err != nil {
		return err
	}

	processed := 0
	for _, event := range events {
		if processed >= d.batch {
			break
		}
		processed++
		item, kind, ok := d.project(event)
		if !ok {
			d.confirm(ctx, app, event, 0)
			continue
		}
		updateID := updateIDOf(item, event)
		module := "handlers/" + kind
		if _, exists := snapshot.CanonicalModules[module]; !exists {
			// No handler for this update type: ignore and advance.
			d.confirm(ctx, app, event, updateID)
			continue
		}
		payload := item[kind]
		if _, err := d.engine.Run(ctx, app, module, snapshot.CanonicalModules, payload, map[string]any{"update": item}); err != nil {
			d.logger.Warn("serverless handler failed",
				zap.String("app", app.ID), zap.String("module", module), zap.Error(err))
		}
		d.confirm(ctx, app, event, updateID)
	}

	released = true
	releaseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = d.fetcher.ReleaseBotAPIWebhookLease(releaseCtx, app.BotID, d.owner)
	return nil
}

func (d *Dispatcher) confirm(ctx context.Context, app App, event domain.UpdateEvent, updateID int64) {
	if updateID <= 0 {
		updateID = updateIDOf(nil, event)
	}
	if updateID <= 0 {
		return
	}
	if err := d.fetcher.ConfirmBotAPIWebhookDelivery(ctx, app.BotID, updateID); err != nil {
		d.logger.Warn("serverless confirm update", zap.String("app", app.ID), zap.Error(err))
	}
}

// updateIDOf prefers the projected update_id, then falls back to the event's.
func updateIDOf(item map[string]any, event domain.UpdateEvent) int64 {
	if item != nil {
		if id, ok := item["update_id"].(int64); ok && id > 0 {
			return id
		}
	}
	if event.BotAPIUpdateID > 0 {
		return event.BotAPIUpdateID
	}
	return int64(event.Pts)
}
