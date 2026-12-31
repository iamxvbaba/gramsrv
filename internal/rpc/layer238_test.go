package rpc

import (
	"testing"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tlprofile"
)

// Layer 238 stays a supported exact profile once the canonical schema advances.
func TestLayer238IsSupportedProfile(t *testing.T) {
	profile, ok := tlprofile.ResolveProfile(238)
	if !ok || profile != tlprofile.Profile238 {
		t.Fatalf("ResolveProfile(238) = %d, %v, want Profile238", profile, ok)
	}
	if !isSupportedLayer(238) {
		t.Fatal("isSupportedLayer(238) = false, want true")
	}
	if tlprofile.ProfileCanonical != tlprofile.Profile239 || tg.Layer != 239 {
		t.Fatalf("canonical Layer = tg:%d profile:%d, want 239", tg.Layer, tlprofile.ProfileCanonical)
	}
}

// Layer 238's updateChannelTooLong retag is projected on the canonical wire and
// dropped for a 238 session.
func TestLayer238UpdateChannelTooLongProjection(t *testing.T) {
	update := &tg.UpdateChannelTooLong{ChannelID: 9}
	update.SetPts(4)
	update.SetReadInboxMaxID(7)
	update.SetReadOutboxMaxID(8)
	if id := tgTypeID(t, tlprofile.ProfileCanonical, update); id != 0x54dec275 {
		t.Fatalf("canonical updateChannelTooLong id = %#08x, want 0x54dec275", id)
	}
	if id := tgTypeID(t, tlprofile.Profile238, update); id != 0x97926e24 {
		t.Fatalf("Layer 238 updateChannelTooLong id = %#08x, want 0x97926e24", id)
	}
}
