package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	appmoderation "telesrv/internal/app/moderation"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

type peerSpamFixture struct {
	t        *testing.T
	ctx      context.Context
	router   *Router
	users    *memory.UserStore
	spam     *memory.PeerSpamStore
	dialogs  *captureDialogs
	reporter domain.User
	target   domain.User
	other    domain.User
}

func newPeerSpamFixture(t *testing.T) *peerSpamFixture {
	t.Helper()
	ctx := context.Background()
	users := memory.NewUserStore()
	reporter := mustCreatePeerSpamUser(t, users, 900101, "15550090101", "Reporter")
	target := mustCreatePeerSpamUser(t, users, 900102, "15550090102", "Target")
	other := mustCreatePeerSpamUser(t, users, 900103, "15550090103", "Other")

	spam := memory.NewPeerSpamStore()
	dialogs := &captureDialogs{list: domain.DialogList{Dialogs: []domain.Dialog{{
		Peer:           domain.Peer{Type: domain.PeerTypeUser, ID: target.ID},
		TopMessage:     1,
		TopMessageDate: 1700000000,
	}}}}
	userService := appusers.NewService(users)
	router := New(Config{}, Deps{
		Users:   userService,
		Dialogs: dialogs,
		Moderation: appmoderation.NewService(
			memory.NewModerationReportStore(),
			appmoderation.WithPeerReaders(userService, nil),
		),
		PeerSpam: spam,
	}, zaptest.NewLogger(t), clock.System)
	return &peerSpamFixture{
		t: t, ctx: ctx, router: router, users: users, spam: spam, dialogs: dialogs,
		reporter: reporter, target: target, other: other,
	}
}

func mustCreatePeerSpamUser(t *testing.T, users *memory.UserStore, accessHash int64, phone, firstName string) domain.User {
	t.Helper()
	user, err := users.Create(context.Background(), domain.User{
		AccessHash: accessHash, Phone: phone, FirstName: firstName,
	})
	if err != nil {
		t.Fatalf("create %s: %v", firstName, err)
	}
	return user
}

func (f *peerSpamFixture) targetInput() *tg.InputPeerUser {
	return &tg.InputPeerUser{UserID: f.target.ID, AccessHash: f.target.AccessHash}
}

func (f *peerSpamFixture) ctxFor(user domain.User) context.Context {
	return WithUserID(f.ctx, user.ID)
}

// dialogSpam projects the fixture's dialog list for one viewer and reports the
// dialog.spam flag.
func (f *peerSpamFixture) dialogSpam(viewer domain.User) bool {
	f.t.Helper()
	out := f.router.tgMessagesDialogs(f.ctxFor(viewer), viewer.ID, f.dialogs.list)
	dialogs := out.(*tg.MessagesDialogs)
	for _, item := range dialogs.Dialogs {
		dialog, ok := item.(*tg.Dialog)
		if !ok {
			continue
		}
		if peer, ok := dialog.Peer.(*tg.PeerUser); ok && peer.UserID == f.target.ID {
			return dialog.GetSpam()
		}
	}
	f.t.Fatalf("target dialog not found in %+v", dialogs.Dialogs)
	return false
}

func (f *peerSpamFixture) peerSettingsSpam(viewer domain.User) bool {
	f.t.Helper()
	out, err := f.router.onMessagesGetPeerSettings(f.ctxFor(viewer), f.targetInput())
	if err != nil {
		f.t.Fatalf("getPeerSettings: %v", err)
	}
	return out.Settings.GetSpam()
}

// messages.reportSpam (Layer 235) marks the peer as spam for the reporter only;
// both dialog.spam and peerSettings.spam follow that marking.
func TestReportSpamSetsViewerScopedFlags(t *testing.T) {
	f := newPeerSpamFixture(t)

	ok, err := f.router.onMessagesReportSpam(f.ctxFor(f.reporter), f.targetInput())
	if err != nil || !ok {
		t.Fatalf("reportSpam = %v, %v; want true, nil", ok, err)
	}
	if !f.dialogSpam(f.reporter) {
		t.Fatal("reportSpam: reporter dialog.spam = false, want true")
	}
	if !f.peerSettingsSpam(f.reporter) {
		t.Fatal("reportSpam: reporter peerSettings.spam = false, want true")
	}
	if f.dialogSpam(f.other) {
		t.Fatal("reportSpam: other user dialog.spam = true, want false")
	}
	if f.peerSettingsSpam(f.other) {
		t.Fatal("reportSpam: other user peerSettings.spam = true, want false")
	}
}

// messages.reportNotSpam clears the marking (and is idempotent), clearing both
// projected flags.
func TestReportNotSpamClearsFlagsIdempotently(t *testing.T) {
	f := newPeerSpamFixture(t)
	if ok, err := f.router.onMessagesReportSpam(f.ctxFor(f.reporter), f.targetInput()); err != nil || !ok {
		t.Fatalf("reportSpam = %v, %v", ok, err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		ok, err := f.router.onMessagesReportNotSpam(f.ctxFor(f.reporter), f.targetInput())
		if err != nil || !ok {
			t.Fatalf("reportNotSpam attempt %d = %v, %v; want true, nil", attempt, ok, err)
		}
	}
	if f.dialogSpam(f.reporter) {
		t.Fatal("reportNotSpam: reporter dialog.spam = true, want false")
	}
	if f.peerSettingsSpam(f.reporter) {
		t.Fatal("reportNotSpam: reporter peerSettings.spam = true, want false")
	}
}

// An unresolvable peer is rejected before any marking is written.
func TestReportSpamAndNotSpamRejectInvalidPeer(t *testing.T) {
	f := newPeerSpamFixture(t)
	invalid := &tg.InputPeerEmpty{}
	if ok, err := f.router.onMessagesReportSpam(f.ctxFor(f.reporter), invalid); err == nil || ok {
		t.Fatalf("reportSpam invalid peer = %v, %v; want error", ok, err)
	}
	if ok, err := f.router.onMessagesReportNotSpam(f.ctxFor(f.reporter), invalid); err == nil || ok {
		t.Fatalf("reportNotSpam invalid peer = %v, %v; want error", ok, err)
	}
	marks, err := f.spam.PeerSpamFor(f.ctx, f.reporter.ID, []domain.Peer{{Type: domain.PeerTypeUser, ID: f.target.ID}})
	if err != nil {
		t.Fatalf("PeerSpamFor: %v", err)
	}
	if len(marks) != 0 {
		t.Fatalf("invalid report left marks = %+v, want none", marks)
	}
}
