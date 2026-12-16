package postgres

import (
	"context"
	"fmt"
	"testing"
	"time"

	"telesrv/internal/domain"
)

func TestBotScopedCommandsAndMenuOverridePostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	users := NewUserStore(pool)
	bots := NewBotStore(pool)
	suffix := time.Now().UnixNano() % 1_000_000_000
	owner, err := users.Create(ctx, domain.User{AccessHash: 8111, Phone: fmt.Sprintf("1777%d", suffix), FirstName: "ScopedOwner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	bot, _, err := bots.CreateBotAccount(ctx, domain.User{
		AccessHash: 8112, FirstName: "Scoped Bot", Username: fmt.Sprintf("scoped%d_bot", suffix),
	}, domain.BotProfile{OwnerUserID: owner.ID, TokenSecret: fmt.Sprintf("scoped-secret-%d", suffix)})
	if err != nil {
		t.Fatalf("create bot: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM users WHERE id = ANY($1::bigint[])", []int64{owner.ID, bot.ID})
	})
	before, found, err := users.ByID(ctx, bot.ID)
	if err != nil || !found {
		t.Fatalf("read bot version: found=%v err=%v", found, err)
	}
	scope := domain.BotCommandScope{
		Kind:     domain.BotCommandScopeKindPeerUser,
		Peer:     domain.Peer{Type: domain.PeerTypeChannel, ID: 9001},
		UserID:   owner.ID,
		LangCode: "EN",
	}
	v1, err := bots.UpdateBotScopedCommands(ctx, bot.ID, scope, []domain.BotCommand{
		{Command: "private", Description: "private commands", Ephemeral: true},
	})
	if err != nil || v1 <= before.BotInfoVersion {
		t.Fatalf("update scoped commands = %d,%v, want > %d", v1, err, before.BotInfoVersion)
	}
	got, err := bots.GetBotScopedCommands(ctx, bot.ID, scope)
	if err != nil || len(got) != 1 || got[0].Command != "private" || !got[0].Ephemeral {
		t.Fatalf("scoped commands = %+v,%v", got, err)
	}
	// The default bucket is not overwritten.
	def, err := bots.GetBotScopedCommands(ctx, bot.ID, domain.BotCommandScope{})
	if err != nil || len(def) != 0 {
		t.Fatalf("default commands = %+v,%v, want empty", def, err)
	}
	// Clearing removes the scoped row.
	if _, err := bots.UpdateBotScopedCommands(ctx, bot.ID, scope, nil); err != nil {
		t.Fatalf("clear scoped commands: %v", err)
	}
	if got, err := bots.GetBotScopedCommands(ctx, bot.ID, scope); err != nil || len(got) != 0 {
		t.Fatalf("cleared scoped commands = %+v,%v", got, err)
	}
	// Per-user menu override persists independently of the global button.
	override := domain.BotMenuButton{Type: domain.BotMenuButtonWebView, Text: "Open", URL: "https://pg.example/menu"}
	if _, err := bots.UpdateBotMenuButton(ctx, bot.ID, domain.BotMenuButton{Type: domain.BotMenuButtonCommands}); err != nil {
		t.Fatalf("global menu: %v", err)
	}
	if _, err := bots.UpdateBotMenuButtonForUser(ctx, bot.ID, owner.ID, override); err != nil {
		t.Fatalf("user menu: %v", err)
	}
	gotMenu, ok, err := bots.GetBotMenuButtonForUser(ctx, bot.ID, owner.ID)
	if err != nil || !ok || gotMenu != override {
		t.Fatalf("override menu = %+v,%v,%v", gotMenu, ok, err)
	}
	if _, ok, err := bots.GetBotMenuButtonForUser(ctx, bot.ID, owner.ID+999); err != nil || ok {
		t.Fatalf("missing override = %v,%v", ok, err)
	}
	profile, _, _ := bots.GetBot(ctx, bot.ID)
	if profile.MenuButton.Type != domain.BotMenuButtonCommands {
		t.Fatalf("global menu after override = %+v", profile.MenuButton)
	}
}
