package store

import (
	"context"

	"telesrv/internal/domain"
)

// PeerSpamStore persists the per-user "spam" marking a reporter applies to a
// peer through messages.reportSpam and clears through messages.reportNotSpam
// (Layer 235). The marking is viewer-scoped: it is the reporter's local
// classification of the peer, not a peer-owned or channel-owned fact.
type PeerSpamStore interface {
	// SetPeerSpam sets or clears the viewer's spam marking for one peer,
	// idempotently. Clearing a peer that was not marked is a no-op.
	SetPeerSpam(ctx context.Context, userID int64, peer domain.Peer, spam bool) error
	// PeerSpamFor returns the subset of peers the viewer currently marks as
	// spam, as a set keyed by peer. Peers that are not marked are absent.
	PeerSpamFor(ctx context.Context, userID int64, peers []domain.Peer) (map[domain.Peer]bool, error)
}
