package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"go.uber.org/zap/zaptest"

	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

func TestObserveUserLanguagePersistsNormalizedValueAndSkipsRepeats(t *testing.T) {
	ctx := context.Background()
	users := memory.NewUserStore()
	user, err := users.Create(ctx, domain.User{AccessHash: 401, Phone: "15550008401", FirstName: "Observer"})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	r := New(Config{}, Deps{Users: appusers.NewService(users)}, zaptest.NewLogger(t), clock.System)
	r.observeUserLanguage(ctx, user.ID, ClientInfo{LangCode: "PT-br", SystemLangCode: "en-US"})
	got, found, err := users.ByID(ctx, user.ID)
	if err != nil || !found || got.LanguageCode != "pt" {
		t.Fatalf("stored language = %q found=%v err=%v, want pt", got.LanguageCode, found, err)
	}
	// A repeated observation for the same normalized language keeps the cache
	// path stable and does not alter persisted state.
	r.observeUserLanguage(ctx, user.ID, ClientInfo{LangCode: "pt-PT"})
	if got, _, _ := users.ByID(ctx, user.ID); got.LanguageCode != "pt" {
		t.Fatalf("language after repeat = %q, want pt", got.LanguageCode)
	}
	// Invalid metadata never clears a previously observed language.
	r.observeUserLanguage(ctx, user.ID, ClientInfo{LangCode: "1234"})
	if got, _, _ := users.ByID(ctx, user.ID); got.LanguageCode != "pt" {
		t.Fatalf("language after invalid = %q, want pt", got.LanguageCode)
	}
	// A real change updates the persisted value.
	r.observeUserLanguage(ctx, user.ID, ClientInfo{LangCode: "de-DE"})
	if got, _, _ := users.ByID(ctx, user.ID); got.LanguageCode != "de" {
		t.Fatalf("language after change = %q, want de", got.LanguageCode)
	}

	// The initConnection metadata publication path also observes the language
	// for an authenticated session.
	authCtx := WithRawAuthKeyID(WithSessionID(WithUserID(ctx, user.ID), 7), [8]byte{1})
	r.rememberClientInfo(authCtx, ClientInfo{APIID: 1, LangCode: "fr-FR", SystemLangCode: "en-US"})
	if got, _, _ := users.ByID(ctx, user.ID); got.LanguageCode != "fr" {
		t.Fatalf("language after rememberClientInfo = %q, want fr", got.LanguageCode)
	}
}
