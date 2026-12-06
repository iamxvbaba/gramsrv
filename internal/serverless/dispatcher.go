package serverless

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"go.uber.org/zap"

	"telesrv/internal/domain"
)

// dispatcherLeaseTTL bounds how long a delivery lease is held; it is renewed
// before each update so a long batch cannot outlive it.
const dispatcherLeaseTTL = 30 * time.Second

// UpdateFetcher is the durable per-bot update queue the Bot API gateway exposes.
// The RPC router implements it.
type UpdateFetcher interface {
	BotAPIUpdates(ctx context.Context, botID int64, offset int64) ([]domain.UpdateEvent, error)
	ConfirmBotAPIWebhookDelivery(ctx context.Context, botID, updateID int64) error
	BotAPIWebhook(ctx context.Context, botID int64) (domain.BotAPIWebhook, bool, error)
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
// and the update is confirmed either way so the queue advances. Bots that have an
// HTTP webhook configured are left to the webhook delivery loop.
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
	// A bot with an HTTP webhook is owned by the webhook delivery loop; serverless
	// dispatch must not race it for the same update queue.
	config, found, err := d.fetcher.BotAPIWebhook(ctx, app.BotID)
	if err != nil {
		return err
	}
	if found && strings.TrimSpace(config.URL) != "" {
		return nil
	}

	// Lease only when a delivery row exists (the lease row is the webhook row). A
	// plain serverless bot has no such row, so it runs without a lease: this
	// dispatcher then assumes a single active instance (see docs/serverless.md).
	leased := false
	var lost atomic.Bool
	if found {
		acquired, err := d.fetcher.AcquireBotAPIWebhookLease(ctx, app.BotID, d.owner, dispatcherLeaseTTL)
		if err != nil || !acquired {
			return err
		}
		leased = true
		stopKeepalive := make(chan struct{})
		keepaliveDone := make(chan struct{})
		go func() {
			defer close(keepaliveDone)
			ticker := time.NewTicker(dispatcherLeaseTTL / 3)
			defer ticker.Stop()
			for {
				select {
				case <-stopKeepalive:
					return
				case <-ticker.C:
					// Renew on a ticker so a single long run (which may wait on the
					// shared runtime) cannot outlive the lease.
					renewCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					renewed, err := d.fetcher.AcquireBotAPIWebhookLease(renewCtx, app.BotID, d.owner, dispatcherLeaseTTL)
					cancel()
					if err != nil || !renewed {
						lost.Store(true)
						return
					}
				}
			}
		}()
		defer func() {
			close(stopKeepalive)
			<-keepaliveDone
			releaseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = d.fetcher.ReleaseBotAPIWebhookLease(releaseCtx, app.BotID, d.owner)
		}()
	}

	events, err := d.fetcher.BotAPIUpdates(ctx, app.BotID, 0)
	if err != nil {
		return err
	}
	if len(events) == 0 {
		return nil
	}
	snapshot, err := d.store.Snapshot(ctx, app.ID)
	if err != nil {
		return err
	}

	for i, event := range events {
		if i >= d.batch {
			break
		}
		if leased && lost.Load() {
			return nil // lost the lease; the new owner takes over
		}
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
