package postgres

import (
	"context"
	"fmt"

	"telesrv/internal/domain"
	"telesrv/internal/store"
	"telesrv/internal/store/postgres/sqlcgen"
)

// PeerSpamStore implements store.PeerSpamStore on PostgreSQL.
type PeerSpamStore struct {
	db sqlcgen.DBTX
}

var _ store.PeerSpamStore = (*PeerSpamStore)(nil)

func NewPeerSpamStore(db sqlcgen.DBTX) *PeerSpamStore {
	return &PeerSpamStore{db: db}
}

func (s *PeerSpamStore) SetPeerSpam(ctx context.Context, userID int64, peer domain.Peer, spam bool) error {
	if s == nil || s.db == nil || userID == 0 || peer.Type == "" || peer.ID == 0 {
		return domain.ErrPeerSpamInvalid
	}
	if !spam {
		if _, err := s.db.Exec(ctx, `DELETE FROM peer_spam WHERE user_id=$1 AND peer_type=$2 AND peer_id=$3`,
			userID, string(peer.Type), peer.ID); err != nil {
			return fmt.Errorf("clear peer spam: %w", err)
		}
		return nil
	}
	_, err := s.db.Exec(ctx, `INSERT INTO peer_spam (user_id,peer_type,peer_id,updated_at)
VALUES($1,$2,$3,now())
ON CONFLICT (user_id,peer_type,peer_id) DO UPDATE SET updated_at=now()`,
		userID, string(peer.Type), peer.ID)
	if err != nil {
		return fmt.Errorf("set peer spam: %w", err)
	}
	return nil
}

func (s *PeerSpamStore) PeerSpamFor(ctx context.Context, userID int64, peers []domain.Peer) (map[domain.Peer]bool, error) {
	if s == nil || s.db == nil || userID == 0 {
		return nil, domain.ErrPeerSpamInvalid
	}
	// Group the request by peer type so one query covers each type via
	// peer_id = ANY(...). A peer with no marking is simply absent from the result.
	byType := make(map[domain.PeerType][]int64)
	for _, peer := range peers {
		if peer.Type == "" || peer.ID == 0 {
			continue
		}
		byType[peer.Type] = append(byType[peer.Type], peer.ID)
	}
	out := make(map[domain.Peer]bool)
	for peerType, ids := range byType {
		rows, err := s.db.Query(ctx, `SELECT peer_id FROM peer_spam
WHERE user_id=$1 AND peer_type=$2 AND peer_id = ANY($3)`, userID, string(peerType), ids)
		if err != nil {
			return nil, fmt.Errorf("load peer spam: %w", err)
		}
		for rows.Next() {
			var peerID int64
			if err := rows.Scan(&peerID); err != nil {
				rows.Close()
				return nil, fmt.Errorf("scan peer spam: %w", err)
			}
			out[domain.Peer{Type: peerType, ID: peerID}] = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, fmt.Errorf("load peer spam: %w", err)
		}
	}
	return out, nil
}
