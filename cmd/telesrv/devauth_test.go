package main

import (
	"testing"

	"telesrv/internal/config"
)

func TestValidateDevelopmentAuth(t *testing.T) {
	if err := validateDevelopmentAuth(config.Config{PhoneCodeDeliveryProvider: "webhook"}); err != nil {
		t.Fatalf("webhook provider rejected: %v", err)
	}
	base := config.Config{
		PhoneCodeDeliveryProvider:    "development",
		ConfigMode:                   config.ConfigModeDevelopment,
		AllowInsecureDevelopmentAuth: true,
		ListenAddr:                   "127.0.0.1:2398",
	}
	if err := validateDevelopmentAuth(base); err != nil {
		t.Fatalf("explicit development opt-in rejected: %v", err)
	}
	noFlag := base
	noFlag.AllowInsecureDevelopmentAuth = false
	if err := validateDevelopmentAuth(noFlag); err == nil {
		t.Fatal("development provider without explicit opt-in was accepted")
	}
	prod := base
	prod.ConfigMode = config.ConfigModeProduction
	if err := validateDevelopmentAuth(prod); err == nil {
		t.Fatal("development provider in production mode was accepted")
	}
	public := base
	public.ListenAddr = "0.0.0.0:2398"
	if err := validateDevelopmentAuth(public); err == nil {
		t.Fatal("development provider on a non-loopback listener was accepted")
	}
}
