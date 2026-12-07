package serverless

import (
	"context"
	"testing"
	"time"

	"telesrv/internal/domain"
)

type fakeFetcher struct {
	updates    []domain.UpdateEvent
	confirmed  []int64
	webhook    domain.BotAPIWebhook
	hasWebhook bool
}

func (f *fakeFetcher) BotAPIUpdates(context.Context, int64, int64) ([]domain.UpdateEvent, error) {
	return f.updates, nil
}

func (f *fakeFetcher) ConfirmBotAPIWebhookDelivery(_ context.Context, _, updateID int64) error {
	f.confirmed = append(f.confirmed, updateID)
	return nil
}

func (f *fakeFetcher) BotAPIWebhook(context.Context, int64) (domain.BotAPIWebhook, bool, error) {
	return f.webhook, f.hasWebhook, nil
}

func (f *fakeFetcher) AcquireBotAPIWebhookLease(context.Context, int64, string, time.Duration) (bool, error) {
	return true, nil
}

func (f *fakeFetcher) ReleaseBotAPIWebhookLease(context.Context, int64, string) error { return nil }

type engineRun struct {
	module string
	args   any
	runCtx any
}

type recordingEngine struct {
	runs []engineRun
}

func (r *recordingEngine) Run(_ context.Context, _ App, module string, _ map[string]string, args, runCtx any) (RunResult, error) {
	r.runs = append(r.runs, engineRun{module: module, args: args, runCtx: runCtx})
	return RunResult{}, nil
}

func TestDispatcherRoutesUpdatesToHandlers(t *testing.T) {
	store := NewMemoryStore()
	if _, err := store.RegisterToken("app1:s3cret", 55); err != nil {
		t.Fatalf("register: %v", err)
	}
	if _, err := store.Deploy(context.Background(), "app1", DeployInput{
		Manifest:       &[]string{"handlers/message", "handlers/callback_query"},
		ChangedSources: map[string]string{"handlers/message": "a", "handlers/callback_query": "b"},
	}); err != nil {
		t.Fatalf("deploy: %v", err)
	}

	fetcher := &fakeFetcher{updates: []domain.UpdateEvent{
		{BotAPIUpdateID: 7, Type: domain.UpdateEventNewMessage},
		{BotAPIUpdateID: 8, Type: domain.UpdateEventEditMessage}, // no handler -> ignored
	}}
	engine := &recordingEngine{}
	project := func(event domain.UpdateEvent) (map[string]any, string, bool) {
		switch event.BotAPIUpdateID {
		case 8:
			return map[string]any{"update_id": event.BotAPIUpdateID, "edited_message": map[string]any{}}, "edited_message", true
		default:
			return map[string]any{"update_id": event.BotAPIUpdateID, "message": map[string]any{"text": "hi"}}, "message", true
		}
	}
	dispatcher, err := NewDispatcher(DispatcherConfig{Store: store, Engine: engine, Fetcher: fetcher, Project: project})
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}
	dispatcher.scan(context.Background())

	if len(engine.runs) != 1 {
		t.Fatalf("engine ran %d times, want 1: %+v", len(engine.runs), engine.runs)
	}
	run := engine.runs[0]
	if run.module != "handlers/message" {
		t.Fatalf("module = %q, want handlers/message", run.module)
	}
	if payload, ok := run.args.(map[string]any); !ok || payload["text"] != "hi" {
		t.Fatalf("handler payload = %#v", run.args)
	}
	if ctxObj, ok := run.runCtx.(map[string]any); !ok || ctxObj["update"] == nil {
		t.Fatalf("handler ctx = %#v (want update)", run.runCtx)
	}
	// Both updates are confirmed so the queue advances.
	if len(fetcher.confirmed) != 2 || fetcher.confirmed[0] != 7 || fetcher.confirmed[1] != 8 {
		t.Fatalf("confirmed = %v, want [7 8]", fetcher.confirmed)
	}
}

func TestDispatcherSkipsWebhookOwnedBots(t *testing.T) {
	store := NewMemoryStore()
	if _, err := store.RegisterToken("app1:s3cret", 55); err != nil {
		t.Fatalf("register: %v", err)
	}
	if _, err := store.Deploy(context.Background(), "app1", DeployInput{
		Manifest:       &[]string{"handlers/message"},
		ChangedSources: map[string]string{"handlers/message": "a"},
	}); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	fetcher := &fakeFetcher{
		updates:    []domain.UpdateEvent{{BotAPIUpdateID: 7, Type: domain.UpdateEventNewMessage}},
		hasWebhook: true,
		webhook:    domain.BotAPIWebhook{BotUserID: 55, URL: "https://bot.example.test/hook"},
	}
	engine := &recordingEngine{}
	project := func(event domain.UpdateEvent) (map[string]any, string, bool) {
		return map[string]any{"update_id": event.BotAPIUpdateID, "message": map[string]any{}}, "message", true
	}
	dispatcher, err := NewDispatcher(DispatcherConfig{Store: store, Engine: engine, Fetcher: fetcher, Project: project})
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}
	dispatcher.scan(context.Background())

	if len(engine.runs) != 0 {
		t.Fatalf("engine ran for a webhook-owned bot: %+v", engine.runs)
	}
	if len(fetcher.confirmed) != 0 {
		t.Fatalf("webhook-owned bot's updates must not be confirmed by serverless: %v", fetcher.confirmed)
	}
}
