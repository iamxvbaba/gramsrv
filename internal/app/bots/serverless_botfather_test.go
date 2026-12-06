package bots

import (
	"context"
	"strings"
	"testing"

	"telesrv/internal/store/memory"
)

type fakeProvisioner struct{}

func (fakeProvisioner) ProvisionServerless(context.Context, int64) (string, error) {
	return "app42:sekret", nil
}

func TestBotFatherServerlessCommand(t *testing.T) {
	users := memory.NewUserStore()
	bots := memory.NewBotStore(users)
	dialogs := memory.NewDialogStore()
	messages := memory.NewMessageStore(dialogs)
	svc := NewService(users, bots, messages, WithServerlessProvisioner(fakeProvisioner{}))
	owner := newOwner(t, users, "+1000")

	sendToBotFather(t, svc, messages, owner, "/newbot")
	sendToBotFather(t, svc, messages, owner, "Serverless Test")
	if reply := sendToBotFather(t, svc, messages, owner, "servertestbot"); !strings.Contains(strings.ToLower(reply), "token") {
		t.Fatalf("bot creation reply = %q", reply)
	}

	// /serverless asks which bot; choosing one returns the CLI access token.
	sendToBotFather(t, svc, messages, owner, "/serverless")
	reply := sendToBotFather(t, svc, messages, owner, "@servertestbot")
	if !strings.Contains(reply, "app42:sekret") {
		t.Fatalf("serverless reply = %q, want the CLI access token", reply)
	}
}

func TestBotFatherServerlessDisabled(t *testing.T) {
	users := memory.NewUserStore()
	bots := memory.NewBotStore(users)
	dialogs := memory.NewDialogStore()
	messages := memory.NewMessageStore(dialogs)
	svc := NewService(users, bots, messages) // no provisioner
	owner := newOwner(t, users, "+1001")

	sendToBotFather(t, svc, messages, owner, "/newbot")
	sendToBotFather(t, svc, messages, owner, "Disabled Test")
	sendToBotFather(t, svc, messages, owner, "disabledtestbot")
	sendToBotFather(t, svc, messages, owner, "/serverless")
	reply := sendToBotFather(t, svc, messages, owner, "@disabledtestbot")
	if !strings.Contains(reply, "not enabled") {
		t.Fatalf("reply = %q, want a not-enabled notice", reply)
	}
}
