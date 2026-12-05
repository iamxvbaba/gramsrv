package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/domain"
	"telesrv/internal/store"
	"telesrv/internal/store/postgres/sqlcgen"
)

// FeedStore implements store.FeedStore on PostgreSQL.
type FeedStore struct {
	db sqlcgen.DBTX
}

var _ store.FeedStore = (*FeedStore)(nil)

func NewFeedStore(db sqlcgen.DBTX) *FeedStore {
	return &FeedStore{db: db}
}

func (s *FeedStore) GetFeedReadState(ctx context.Context, userID int64, filterID int) (store.FeedReadState, bool, error) {
	if s == nil || s.db == nil || userID == 0 {
		return store.FeedReadState{}, false, domain.ErrFeedInvalid
	}
	var state store.FeedReadState
	var peerType string
	err := s.db.QueryRow(ctx, `SELECT user_id,filter_id,position_date,peer_type,peer_id,msg_id
FROM feed_read_state WHERE user_id=$1 AND filter_id=$2`, userID, filterID).
		Scan(&state.UserID, &state.FilterID, &state.Date, &peerType, &state.Peer.ID, &state.MsgID)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.FeedReadState{}, false, nil
	}
	if err != nil {
		return store.FeedReadState{}, false, fmt.Errorf("get feed read state: %w", err)
	}
	state.Peer.Type = domain.PeerType(peerType)
	return state, true, nil
}

func (s *FeedStore) SetFeedReadState(ctx context.Context, state store.FeedReadState) error {
	if s == nil || s.db == nil || state.UserID == 0 {
		return domain.ErrFeedInvalid
	}
	_, err := s.db.Exec(ctx, `INSERT INTO feed_read_state
(user_id,filter_id,position_date,peer_type,peer_id,msg_id,updated_at)
VALUES($1,$2,$3,$4,$5,$6,now())
ON CONFLICT (user_id,filter_id) DO UPDATE SET
position_date=EXCLUDED.position_date,
peer_type=EXCLUDED.peer_type,
peer_id=EXCLUDED.peer_id,
msg_id=EXCLUDED.msg_id,
updated_at=now()`,
		state.UserID, state.FilterID, state.Date, string(state.Peer.Type), state.Peer.ID, state.MsgID)
	if err != nil {
		return fmt.Errorf("set feed read state: %w", err)
	}
	return nil
}

func (s *FeedStore) GetFeedPostFeedback(ctx context.Context, userID int64, peer domain.Peer, msgID int) (store.FeedPostFeedbackKind, bool, error) {
	if s == nil || s.db == nil || userID == 0 {
		return "", false, domain.ErrFeedInvalid
	}
	var kind string
	err := s.db.QueryRow(ctx, `SELECT kind FROM feed_post_feedback
WHERE user_id=$1 AND peer_type=$2 AND peer_id=$3 AND msg_id=$4`,
		userID, string(peer.Type), peer.ID, msgID).Scan(&kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("get feed post feedback: %w", err)
	}
	return store.FeedPostFeedbackKind(kind), true, nil
}

func (s *FeedStore) SetFeedPostFeedback(ctx context.Context, userID int64, peer domain.Peer, msgID int, kind store.FeedPostFeedbackKind) error {
	if s == nil || s.db == nil || userID == 0 {
		return domain.ErrFeedInvalid
	}
	_, err := s.db.Exec(ctx, `INSERT INTO feed_post_feedback
(user_id,peer_type,peer_id,msg_id,kind,updated_at)
VALUES($1,$2,$3,$4,$5,now())
ON CONFLICT (user_id,peer_type,peer_id,msg_id) DO UPDATE SET
kind=EXCLUDED.kind,updated_at=now()`,
		userID, string(peer.Type), peer.ID, msgID, string(kind))
	if err != nil {
		return fmt.Errorf("set feed post feedback: %w", err)
	}
	return nil
}

func (s *FeedStore) GetFeedInterestCategories(ctx context.Context, userID int64) ([]int, error) {
	if s == nil || s.db == nil || userID == 0 {
		return nil, domain.ErrFeedInvalid
	}
	var ids []int32
	err := s.db.QueryRow(ctx, `SELECT category_ids FROM feed_interest_categories WHERE user_id=$1`, userID).Scan(&ids)
	if errors.Is(err, pgx.ErrNoRows) {
		return []int{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get feed interest categories: %w", err)
	}
	out := make([]int, len(ids))
	for i, id := range ids {
		out[i] = int(id)
	}
	return out, nil
}

func (s *FeedStore) SetFeedInterestCategories(ctx context.Context, userID int64, ids []int) error {
	if s == nil || s.db == nil || userID == 0 {
		return domain.ErrFeedInvalid
	}
	vector := make([]int32, len(ids))
	for i, id := range ids {
		vector[i] = int32(id)
	}
	_, err := s.db.Exec(ctx, `INSERT INTO feed_interest_categories (user_id,category_ids,updated_at)
VALUES($1,$2,now())
ON CONFLICT (user_id) DO UPDATE SET category_ids=EXCLUDED.category_ids,updated_at=now()`, userID, vector)
	if err != nil {
		return fmt.Errorf("set feed interest categories: %w", err)
	}
	return nil
}
