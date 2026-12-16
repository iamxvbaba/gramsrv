package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"go.uber.org/zap/zaptest"

	appaccount "telesrv/internal/app/account"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

// accountSettingsRouter builds a Router wired to in-memory account-settings persistence.
func accountSettingsRouter(t *testing.T) *Router {
	t.Helper()
	passwordStore := memory.NewPasswordStore()
	return New(Config{}, Deps{
		Account: appaccount.NewService(passwordStore, appaccount.WithAccountSettings(passwordStore)),
	}, zaptest.NewLogger(t), clock.System)
}

// TestAccountSettingsRoundTrip regression: globalPrivacy/accountTTL/contentSettings/
// contactSignUpNotification used to be hard-coded echo stubs (set did not persist). This test
// verifies a true set -> get round-trip: what is read back matches what was written.
func TestAccountSettingsRoundTrip(t *testing.T) {
	r := accountSettingsRouter(t)
	ctx := WithUserID(context.Background(), 1000000001)

	// Default (not persisted): globalPrivacy all off, TTL 365, sensitive off but changeable, signup notification not muted.
	gp, err := r.onAccountGetGlobalPrivacySettings(ctx)
	if err != nil {
		t.Fatalf("get global privacy: %v", err)
	}
	if gp.ArchiveAndMuteNewNoncontactPeers || gp.HideReadMarks {
		t.Fatalf("default global privacy must be all-off, got %+v", gp)
	}
	if ttl, err := r.onAccountGetAccountTTL(ctx); err != nil || ttl.Days != domain.DefaultAccountTTLDays {
		t.Fatalf("default ttl = %v err %v, want %d", ttl, err, domain.DefaultAccountTTLDays)
	}
	cs, err := r.onAccountGetContentSettings(ctx)
	if err != nil || cs.SensitiveEnabled || !cs.SensitiveCanChange {
		t.Fatalf("default content settings = %+v err %v, want sensitive off + can_change on", cs, err)
	}
	if silent, err := r.onAccountGetContactSignUpNotification(ctx); err != nil || silent {
		t.Fatalf("default contact signup silent = %v err %v, want false", silent, err)
	}

	// Write globalPrivacy (including the optional paid stars field) -> read back identical.
	in := tg.GlobalPrivacySettings{
		ArchiveAndMuteNewNoncontactPeers: true,
		HideReadMarks:                    true,
		NewNoncontactPeersRequirePremium: true,
	}
	in.SetNoncontactPeersPaidStars(50)
	in.SetDisallowedGifts(tg.DisallowedGiftsSettings{
		DisallowLimitedStargifts: true,
		DisallowPremiumGifts:     true,
	})
	saved, err := r.onAccountSetGlobalPrivacySettings(ctx, in)
	if err != nil {
		t.Fatalf("set global privacy: %v", err)
	}
	assertGlobalPrivacy(t, saved, in)
	got, err := r.onAccountGetGlobalPrivacySettings(ctx)
	if err != nil {
		t.Fatalf("re-get global privacy: %v", err)
	}
	assertGlobalPrivacy(t, got, in)

	// Write TTL -> read back.
	if _, err := r.onAccountSetAccountTTL(ctx, tg.AccountDaysTTL{Days: 30}); err != nil {
		t.Fatalf("set ttl: %v", err)
	}
	if ttl, err := r.onAccountGetAccountTTL(ctx); err != nil || ttl.Days != 30 {
		t.Fatalf("ttl after set = %v err %v, want 30", ttl, err)
	}
	// TTL=0 is invalid.
	if ok, err := r.onAccountSetAccountTTL(ctx, tg.AccountDaysTTL{Days: 0}); ok || !tgerr.Is(err, "TTL_DAYS_INVALID") {
		t.Fatalf("ttl=0 = ok %v err %v, want TTL_DAYS_INVALID", ok, err)
	}

	// Write sensitive content -> read back.
	if ok, err := r.onAccountSetContentSettings(ctx, &tg.AccountSetContentSettingsRequest{SensitiveEnabled: true}); err != nil || !ok {
		t.Fatalf("set content settings: ok %v err %v", ok, err)
	}
	if cs, err := r.onAccountGetContentSettings(ctx); err != nil || !cs.SensitiveEnabled || !cs.SensitiveCanChange {
		t.Fatalf("content settings after set = %+v err %v, want sensitive on + can_change on", cs, err)
	}

	// Write contact signup silent -> read back.
	if ok, err := r.onAccountSetContactSignUpNotification(ctx, true); err != nil || !ok {
		t.Fatalf("set contact signup silent: ok %v err %v", ok, err)
	}
	if silent, err := r.onAccountGetContactSignUpNotification(ctx); err != nil || !silent {
		t.Fatalf("contact signup silent after set = %v err %v, want true", silent, err)
	}

	// No cross-talk: after writing contactSignUp, globalPrivacy still holds the previously written value.
	if got, err := r.onAccountGetGlobalPrivacySettings(ctx); err != nil || !got.ArchiveAndMuteNewNoncontactPeers {
		t.Fatalf("global privacy must survive other settings writes, got %+v err %v", got, err)
	}
}

func TestAccountAutoSaveSettingsRoundTrip(t *testing.T) {
	ctx := context.Background()
	passwordStore := memory.NewPasswordStore()
	userStore := memory.NewUserStore()
	peer, err := userStore.Create(ctx, domain.User{AccessHash: 44, Phone: "15550004444", FirstName: "Peer"})
	if err != nil {
		t.Fatalf("create peer: %v", err)
	}
	r := New(Config{}, Deps{
		Users:   appusers.NewService(userStore),
		Account: appaccount.NewService(passwordStore, appaccount.WithAccountSettings(passwordStore)),
	}, zaptest.NewLogger(t), clock.System)
	userCtx := WithUserID(ctx, 1000000001)

	initial, err := r.onAccountGetAutoSaveSettings(userCtx)
	if err != nil {
		t.Fatalf("get default auto save settings: %v", err)
	}
	if initial.UsersSettings.Photos || initial.UsersSettings.Videos || len(initial.Exceptions) != 0 {
		t.Fatalf("default auto save settings = %+v, want empty", initial)
	}

	usersReq := &tg.AccountSaveAutoSaveSettingsRequest{
		Users:    true,
		Settings: tg.AutoSaveSettings{Photos: true, Videos: true},
	}
	usersReq.Settings.SetVideoMaxSize(2048)
	if ok, err := r.onAccountSaveAutoSaveSettings(userCtx, usersReq); err != nil || !ok {
		t.Fatalf("save users auto save = %v err=%v", ok, err)
	}
	if ok, err := r.onAccountSaveAutoSaveSettings(userCtx, &tg.AccountSaveAutoSaveSettingsRequest{
		Chats:      true,
		Broadcasts: true,
		Settings:   tg.AutoSaveSettings{Photos: true},
	}); err != nil || !ok {
		t.Fatalf("save chats/broadcasts auto save = %v err=%v", ok, err)
	}
	peerReq := &tg.AccountSaveAutoSaveSettingsRequest{
		Settings: tg.AutoSaveSettings{Videos: true},
	}
	peerReq.SetPeer(&tg.InputPeerUser{UserID: peer.ID, AccessHash: peer.AccessHash})
	peerReq.Settings.SetVideoMaxSize(-5) // normalized away
	if ok, err := r.onAccountSaveAutoSaveSettings(userCtx, peerReq); err != nil || !ok {
		t.Fatalf("save peer auto save = %v err=%v", ok, err)
	}

	got, err := r.onAccountGetAutoSaveSettings(userCtx)
	if err != nil {
		t.Fatalf("get auto save settings: %v", err)
	}
	if !got.UsersSettings.Photos || !got.UsersSettings.Videos {
		t.Fatalf("users settings = %+v, want photos+videos", got.UsersSettings)
	}
	if maxSize, ok := got.UsersSettings.GetVideoMaxSize(); !ok || maxSize != 2048 {
		t.Fatalf("users video max size = %d (%v), want 2048", maxSize, ok)
	}
	if !got.ChatsSettings.Photos || got.ChatsSettings.Videos || !got.BroadcastsSettings.Photos {
		t.Fatalf("chats/broadcasts settings = %+v / %+v", got.ChatsSettings, got.BroadcastsSettings)
	}
	if len(got.Exceptions) != 1 || got.Exceptions[0].Settings.Photos || !got.Exceptions[0].Settings.Videos {
		t.Fatalf("exceptions = %+v, want one videos-only exception", got.Exceptions)
	}
	if peerOut, ok := got.Exceptions[0].Peer.(*tg.PeerUser); !ok || peerOut.UserID != peer.ID {
		t.Fatalf("exception peer = %T %+v, want PeerUser %d", got.Exceptions[0].Peer, got.Exceptions[0].Peer, peer.ID)
	}
	if _, ok := got.Exceptions[0].Settings.GetVideoMaxSize(); ok {
		t.Fatalf("negative video max size must normalize to unset")
	}
	if len(got.Users) != 1 {
		t.Fatalf("exception users = %d, want 1", len(got.Users))
	}
	if u, ok := got.Users[0].(*tg.User); !ok || u.ID != peer.ID {
		t.Fatalf("exception user = %T %+v, want user %d", got.Users[0], got.Users[0], peer.ID)
	}

	if ok, err := r.onAccountDeleteAutoSaveExceptions(userCtx); err != nil || !ok {
		t.Fatalf("delete auto save exceptions = %v err=%v", ok, err)
	}
	after, err := r.onAccountGetAutoSaveSettings(userCtx)
	if err != nil {
		t.Fatalf("get after delete: %v", err)
	}
	if len(after.Exceptions) != 0 || !after.UsersSettings.Photos {
		t.Fatalf("after delete = %+v, want defaults kept and no exceptions", after)
	}
}

// TestAccountSettingsNotWiredFallsBack verifies that with no persistence service wired, each handler falls back to defaults without erroring.
func TestAccountSettingsNotWiredFallsBack(t *testing.T) {
	r := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 1000000001)

	if _, err := r.onAccountGetGlobalPrivacySettings(ctx); err != nil {
		t.Fatalf("get global privacy (unwired): %v", err)
	}
	if ttl, err := r.onAccountGetAccountTTL(ctx); err != nil || ttl.Days != domain.DefaultAccountTTLDays {
		t.Fatalf("get ttl (unwired) = %v err %v", ttl, err)
	}
	if ok, err := r.onAccountSetGlobalPrivacySettings(ctx, tg.GlobalPrivacySettings{HideReadMarks: true}); err != nil || ok == nil {
		t.Fatalf("set global privacy (unwired) must echo, ok %v err %v", ok, err)
	}
	if ok, err := r.onAccountSetContentSettings(ctx, &tg.AccountSetContentSettingsRequest{SensitiveEnabled: true}); err != nil || !ok {
		t.Fatalf("set content settings (unwired): ok %v err %v", ok, err)
	}
}

func assertGlobalPrivacy(t *testing.T, got *tg.GlobalPrivacySettings, want tg.GlobalPrivacySettings) {
	t.Helper()
	if got.ArchiveAndMuteNewNoncontactPeers != want.ArchiveAndMuteNewNoncontactPeers ||
		got.KeepArchivedUnmuted != want.KeepArchivedUnmuted ||
		got.KeepArchivedFolders != want.KeepArchivedFolders ||
		got.HideReadMarks != want.HideReadMarks ||
		got.NewNoncontactPeersRequirePremium != want.NewNoncontactPeersRequirePremium ||
		got.DisplayGiftsButton != want.DisplayGiftsButton {
		t.Fatalf("global privacy bools = %+v, want %+v", got, want)
	}
	wantStars, _ := want.GetNoncontactPeersPaidStars()
	gotStars, _ := got.GetNoncontactPeersPaidStars()
	if gotStars != wantStars {
		t.Fatalf("noncontact paid stars = %d, want %d", gotStars, wantStars)
	}
	wantGifts, wantGiftsOK := want.GetDisallowedGifts()
	gotGifts, gotGiftsOK := got.GetDisallowedGifts()
	if gotGiftsOK != wantGiftsOK || gotGifts != wantGifts {
		t.Fatalf("disallowed gifts = %+v ok=%v, want %+v ok=%v",
			gotGifts, gotGiftsOK, wantGifts, wantGiftsOK)
	}
}
