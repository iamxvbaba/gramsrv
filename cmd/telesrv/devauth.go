package main

import (
	"fmt"
	"net"

	"telesrv/internal/config"
)

// validateDevelopmentAuth refuses to start with the fixed development login
// code unless the operator explicitly opted in and the server is not running in
// production configuration mode. The fixed code is a well-known credential: a
// public listener with it is an account-takeover primitive.
func validateDevelopmentAuth(cfg config.Config) error {
	if cfg.PhoneCodeDeliveryProvider != "development" {
		return nil
	}
	if cfg.ConfigMode == config.ConfigModeProduction {
		return fmt.Errorf("TELESRV_PHONE_CODE_DELIVERY_PROVIDER=development is not allowed in production configuration mode; configure the webhook provider")
	}
	if !cfg.AllowInsecureDevelopmentAuth {
		return fmt.Errorf("TELESRV_PHONE_CODE_DELIVERY_PROVIDER=development requires TELESRV_ALLOW_INSECURE_DEVELOPMENT_AUTH=true; use the webhook provider for public deployments")
	}
	if !listenAddrIsLoopback(cfg.ListenAddr) {
		return fmt.Errorf("TELESRV_PHONE_CODE_DELIVERY_PROVIDER=development is only allowed on a loopback listener (TELESRV_LISTEN=%q); configure the webhook provider for non-loopback deployments", cfg.ListenAddr)
	}
	return nil
}

// listenAddrIsLoopback reports whether the MTProto listener host is a loopback
// address. An empty host (all interfaces) is not loopback.
func listenAddrIsLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
