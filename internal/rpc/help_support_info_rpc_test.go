package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	helpapp "telesrv/internal/app/help"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

func TestHelpUserInfoIsPersistedAcrossRouters(t *testing.T) {
	ctx := context.Background()
	usersStore := memory.NewUserStore()
	helpStore := memory.NewHelpStore()
	helpSvc := helpapp.NewService(helpStore, helpStore)
	users := appusers.NewService(usersStore)

	actor, err := usersStore.Create(ctx, domain.User{AccessHash: 601, Phone: "15550000601", FirstName: "SupportActor"})
	if err != nil {
		t.Fatalf("create actor: %v", err)
	}
	if _, err := usersStore.SetSupport(ctx, actor.ID, true); err != nil {
		t.Fatalf("set actor support: %v", err)
	}
	viewer, err := usersStore.Create(ctx, domain.User{AccessHash: 602, Phone: "15550000602", FirstName: "Viewer"})
	if err != nil {
		t.Fatalf("create viewer: %v", err)
	}
	target, found, err := usersStore.ByID(ctx, domain.OfficialSystemUserID)
	if err != nil || !found || !target.Support {
		t.Fatalf("official support target = %+v found=%v err=%v", target, found, err)
	}
	router := New(Config{}, Deps{Users: users, Help: helpSvc}, zaptest.NewLogger(t), fixedClock{})
	otherInstance := New(Config{}, Deps{Users: users, Help: helpSvc}, zaptest.NewLogger(t), fixedClock{})

	// Ordinary users cannot edit support info.
	targetInput := &tg.InputUser{UserID: target.ID, AccessHash: target.AccessHash}
	if _, err := router.onHelpEditUserInfo(WithUserID(ctx, viewer.ID), &tg.HelpEditUserInfoRequest{
		UserID: targetInput, Message: "forged",
	}); err == nil {
		t.Fatal("ordinary user editUserInfo succeeded")
	}

	actorCtx := WithUserID(ctx, actor.ID)
	if _, err := router.onHelpEditUserInfo(actorCtx, &tg.HelpEditUserInfoRequest{
		UserID: targetInput, Message: "Support hours 9-5", Entities: []tg.MessageEntityClass{},
	}); err != nil {
		t.Fatalf("support editUserInfo: %v", err)
	}
	// Another process/router sharing the store sees the persisted value.
	info, err := otherInstance.onHelpGetUserInfo(WithUserID(ctx, viewer.ID), targetInput)
	if err != nil {
		t.Fatalf("second router getUserInfo: %v", err)
	}
	got, ok := info.(*tg.HelpUserInfo)
	if !ok || got.Message != "Support hours 9-5" {
		t.Fatalf("second router user info = %#v, want persisted message", info)
	}
}
