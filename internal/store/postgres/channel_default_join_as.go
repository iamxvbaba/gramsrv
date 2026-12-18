package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/domain"
)

func (s *ChannelStore) SaveDefaultGroupCallJoinAs(ctx context.Context, userID, channelID int64, peer domain.Peer) error {
	if userID <= 0 || channelID <= 0 || (peer.Type != domain.PeerTypeUser && peer.Type != domain.PeerTypeChannel) || peer.ID <= 0 {
		return domain.ErrChannelInvalid
	}
	var exists bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM channels WHERE id = $1 AND NOT deleted)`, channelID).Scan(&exists); err != nil {
		return fmt.Errorf("check channel for default join as: %w", err)
	}
	if !exists {
		return domain.ErrChannelInvalid
	}
	if _, err := s.db.Exec(ctx, `
INSERT INTO channel_default_join_as (user_id, channel_id, peer_type, peer_id, updated_at)
VALUES ($1, $2, $3, $4, now())
ON CONFLICT (user_id, channel_id) DO UPDATE SET
  peer_type = EXCLUDED.peer_type,
  peer_id = EXCLUDED.peer_id,
  updated_at = now()`, userID, channelID, string(peer.Type), peer.ID); err != nil {
		return fmt.Errorf("save default group call join as: %w", err)
	}
	return nil
}

func (s *ChannelStore) GetDefaultGroupCallJoinAs(ctx context.Context, userID, channelID int64) (domain.Peer, bool, error) {
	if userID <= 0 || channelID <= 0 {
		return domain.Peer{}, false, nil
	}
	var peerType string
	var peerID int64
	err := s.db.QueryRow(ctx, `
SELECT peer_type, peer_id
FROM channel_default_join_as
WHERE user_id = $1 AND channel_id = $2`, userID, channelID).Scan(&peerType, &peerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Peer{}, false, nil
	}
	if err != nil {
		return domain.Peer{}, false, fmt.Errorf("get default group call join as: %w", err)
	}
	return domain.Peer{Type: domain.PeerType(peerType), ID: peerID}, true, nil
}
