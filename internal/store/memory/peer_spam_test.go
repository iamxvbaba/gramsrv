package memory

import (
	"context"
	"errors"
	"testing"

	"telesrv/internal/domain"
)

func TestPeerSpamStoreSetClearAndBatch(t *testing.T) {
	ctx := context.Background()
	store := NewPeerSpamStore()
	userID := int64(100)
	otherUserID := int64(200)
	alice := domain.Peer{Type: domain.PeerTypeUser, ID: 1}
	bob := domain.Peer{Type: domain.PeerTypeUser, ID: 2}
	channel := domain.Peer{Type: domain.PeerTypeChannel, ID: 3}

	if err := store.SetPeerSpam(ctx, userID, alice, true); err != nil {
		t.Fatalf("set alice: %v", err)
	}
	if err := store.SetPeerSpam(ctx, userID, channel, true); err != nil {
		t.Fatalf("set channel: %v", err)
	}

	marks, err := store.PeerSpamFor(ctx, userID, []domain.Peer{alice, bob, channel})
	if err != nil {
		t.Fatalf("PeerSpamFor: %v", err)
	}
	if !marks[alice] || !marks[channel] || marks[bob] {
		t.Fatalf("marks = %+v, want alice+channel only", marks)
	}

	// The marking is viewer-scoped: another user sees nothing.
	otherMarks, err := store.PeerSpamFor(ctx, otherUserID, []domain.Peer{alice})
	if err != nil {
		t.Fatalf("other PeerSpamFor: %v", err)
	}
	if len(otherMarks) != 0 {
		t.Fatalf("other user marks = %+v, want none", otherMarks)
	}

	// Clearing is idempotent and removes the mark from the batch read.
	if err := store.SetPeerSpam(ctx, userID, alice, false); err != nil {
		t.Fatalf("clear alice: %v", err)
	}
	if err := store.SetPeerSpam(ctx, userID, alice, false); err != nil {
		t.Fatalf("clear alice again: %v", err)
	}
	marks, err = store.PeerSpamFor(ctx, userID, []domain.Peer{alice, channel})
	if err != nil {
		t.Fatalf("PeerSpamFor after clear: %v", err)
	}
	if marks[alice] || !marks[channel] {
		t.Fatalf("marks after clear = %+v, want channel only", marks)
	}
}

func TestPeerSpamStoreRejectsInvalidInput(t *testing.T) {
	ctx := context.Background()
	store := NewPeerSpamStore()
	validPeer := domain.Peer{Type: domain.PeerTypeUser, ID: 1}

	if err := store.SetPeerSpam(ctx, 0, validPeer, true); !errors.Is(err, domain.ErrPeerSpamInvalid) {
		t.Fatalf("zero user err = %v, want ErrPeerSpamInvalid", err)
	}
	if err := store.SetPeerSpam(ctx, 1, domain.Peer{}, true); !errors.Is(err, domain.ErrPeerSpamInvalid) {
		t.Fatalf("empty peer err = %v, want ErrPeerSpamInvalid", err)
	}
	if _, err := store.PeerSpamFor(ctx, 0, []domain.Peer{validPeer}); !errors.Is(err, domain.ErrPeerSpamInvalid) {
		t.Fatalf("zero user read err = %v, want ErrPeerSpamInvalid", err)
	}
}
