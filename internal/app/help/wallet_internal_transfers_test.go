package help

import (
	"context"
	"telesrv/internal/domain"
	"testing"
)

type walletOperatorConfig struct{ cfg domain.AppConfig }

func (s walletOperatorConfig) GetAppConfig(context.Context, string) (domain.AppConfig, bool, error) {
	return s.cfg, true, nil
}
func (s walletOperatorConfig) UpsertAppConfig(context.Context, domain.AppConfig) error { return nil }

func TestInternalWalletTransfersAreExplicitAndPreserveOperatorConfig(t *testing.T) {
	for _, options := range [][]Option{{}, {WithWalletAvailable(true)}, {WithInternalWalletTransfers(true)}} {
		cfg := walletConfigValues(t, NewService(nil, nil, options...))
		if cfg["wallet_internal_gram"] == true {
			t.Fatal("transfer capability enabled implicitly")
		}
	}
	on := NewService(nil, nil, WithWalletAvailable(true), WithInternalWalletTransfers(true))
	values := walletConfigValues(t, on)
	if values["wallet_internal_gram"] != true || values["wallet_internal_gram_transfer_version"] != float64(1) || values["wallet_transfer_requires_password"] != true {
		t.Fatal("explicit extension missing")
	}
	if values["wallet_gasless_daily_transfers"] != float64(0) || values["wallet_gasless_min_nanos"] != nil {
		t.Fatal("gasless advertised")
	}
	offCfg, _, _ := NewService(nil, nil, WithWalletAvailable(true)).GetAppConfig(context.Background(), 0, 0)
	if _, same, err := on.GetAppConfig(context.Background(), 0, offCfg.Hash); err != nil || same {
		t.Fatal("capability change retained cache hash")
	}
	custom := walletOperatorConfig{domain.AppConfig{Client: "tdesktop", Hash: defaultAppConfigHash + 100, JSON: []byte(`{"wallet_available":false,"wallet_internal_gram":false,"operator_key":"keep"}`)}}
	values = walletConfigValues(t, NewService(custom, nil, WithWalletAvailable(true), WithInternalWalletTransfers(true)))
	if values["wallet_available"] != false || values["wallet_internal_gram"] != false || values["operator_key"] != "keep" {
		t.Fatal("operator configuration overwritten")
	}
}

// A corrupt stored body falls back to the full synthesized default, including the
// injected internal-wallet-transfer keys, so the feature is not silently dropped.
func TestCorruptOperatorConfigKeepsInternalTransferKeys(t *testing.T) {
	custom := walletOperatorConfig{domain.AppConfig{Client: "tdesktop", Hash: defaultAppConfigHash + 100, JSON: []byte(`null`)}}
	values := walletConfigValues(t, NewService(custom, nil, WithWalletAvailable(true), WithInternalWalletTransfers(true)))
	if values["wallet_internal_gram"] != true || values["wallet_internal_gram_transfer_version"] != float64(1) || values["wallet_transfer_requires_password"] != true {
		t.Fatalf("internal-transfer keys lost on a corrupt stored body: %v", values)
	}
}

// The configured news_feed mode is merged into a served operator config that
// predates or omits the key, so the published mode matches the server-side gate;
// other operator values are preserved.
func TestNewsFeedModeMergedIntoOperatorConfig(t *testing.T) {
	custom := walletOperatorConfig{domain.AppConfig{Client: "tdesktop", Hash: defaultAppConfigHash + 100, JSON: []byte(`{"operator_key":"keep"}`)}}
	values := walletConfigValues(t, NewService(custom, nil, WithNewsFeed(domain.NewsFeedDisabled)))
	if values["news_feed"] != "disabled" {
		t.Fatalf("news_feed = %v, want disabled", values["news_feed"])
	}
	if values["operator_key"] != "keep" {
		t.Fatalf("operator configuration lost: %v", values)
	}
}

// A stored config whose body is the JSON literal `null` must not panic the merge.
func TestNewsFeedModeMergesIntoNullOperatorConfig(t *testing.T) {
	custom := walletOperatorConfig{domain.AppConfig{Client: "tdesktop", Hash: defaultAppConfigHash + 100, JSON: []byte(`null`)}}
	values := walletConfigValues(t, NewService(custom, nil, WithNewsFeed(domain.NewsFeedDisabled)))
	if values["news_feed"] != "disabled" {
		t.Fatalf("news_feed = %v, want disabled", values["news_feed"])
	}
}

// An unrecognised mode fails closed: the published news_feed key is disabled, not
// enabled, so a typo cannot open the News surface.
func TestNewsFeedModeUnrecognisedFailsClosed(t *testing.T) {
	custom := walletOperatorConfig{domain.AppConfig{Client: "tdesktop", Hash: defaultAppConfigHash + 100, JSON: []byte(`{}`)}}
	values := walletConfigValues(t, NewService(custom, nil, WithNewsFeed("premimum")))
	if values["news_feed"] != "disabled" {
		t.Fatalf("news_feed = %v, want disabled for an unrecognised mode", values["news_feed"])
	}
}

// A stored body that is not a JSON object (here []) falls back to the full default
// config (not a minimal object), so the client still receives every default key and
// the published news_feed matches the server-side gate.
func TestNewsFeedUnmarshalableBodyGetsKey(t *testing.T) {
	custom := walletOperatorConfig{domain.AppConfig{Client: "tdesktop", Hash: defaultAppConfigHash + 100, JSON: []byte(`[]`)}}
	values := walletConfigValues(t, NewService(custom, nil, WithNewsFeed(domain.NewsFeedDisabled)))
	if values["news_feed"] != "disabled" {
		t.Fatalf("news_feed = %v, want disabled for a non-object body", values["news_feed"])
	}
	if _, ok := values["premium_bot_username"]; !ok {
		t.Fatalf("non-object body did not fall back to the full default config: %v", values)
	}
}
