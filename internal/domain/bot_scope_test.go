package domain

import "testing"

func TestNormalizeBotCommandScope(t *testing.T) {
	got, ok := NormalizeBotCommandScope(BotCommandScope{Kind: BotCommandScopeKindDefault, LangCode: " EN-us "})
	if !ok || got.LangCode != "en-us" || got.IsDefault() {
		t.Fatalf("normalized = %+v,%v", got, ok)
	}
	def, ok := NormalizeBotCommandScope(BotCommandScope{})
	if !ok || !def.IsDefault() || def.Kind != BotCommandScopeKindDefault {
		t.Fatalf("default = %+v,%v", def, ok)
	}
	peer, ok := NormalizeBotCommandScope(BotCommandScope{
		Kind:   BotCommandScopeKindPeerUser,
		Peer:   Peer{Type: PeerTypeChannel, ID: 77},
		UserID: 88,
	})
	if !ok || peer.Peer != (Peer{Type: PeerTypeChannel, ID: 77}) || peer.UserID != 88 {
		t.Fatalf("peer_user = %+v,%v", peer, ok)
	}
	for _, invalid := range []BotCommandScope{
		{Kind: BotCommandScopeKindPeer},
		{Kind: BotCommandScopeKindPeer, Peer: Peer{Type: PeerTypeUser, ID: 1}, UserID: 2},
		{Kind: BotCommandScopeKindPeerUser, Peer: Peer{Type: PeerTypeUser, ID: 1}},
		{Kind: BotCommandScopeKindUsers, Peer: Peer{Type: PeerTypeUser, ID: 1}},
		{Kind: "bogus"},
		{Kind: BotCommandScopeKindDefault, LangCode: "123456789012345678901234567890123"},
		{Kind: BotCommandScopeKindDefault, LangCode: "en/us"},
		{Kind: BotCommandScopeKindDefault, LangCode: "en us"},
		{Kind: BotCommandScopeKindDefault, LangCode: "../x"},
	} {
		if _, ok := NormalizeBotCommandScope(invalid); ok {
			t.Fatalf("invalid scope accepted: %+v", invalid)
		}
	}
}
