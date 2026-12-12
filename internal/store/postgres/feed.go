package postgres

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/domain"
	"telesrv/internal/store"
	"telesrv/internal/store/postgres/sqlcgen"
)

// feedFilterIDsToInt32 validates and converts source folder ids to the int32 the
// storage column holds, so an out-of-range id is rejected instead of silently
// wrapped to a different (possibly negative) stored value.
func feedFilterIDsToInt32(ids []int) ([]int32, error) {
	out := make([]int32, len(ids))
	for i, id := range ids {
		if id > math.MaxInt32 || id < math.MinInt32 {
			return nil, domain.ErrFeedInvalid
		}
		out[i] = int32(id)
	}
	return out, nil
}

// execFeedCapInsert runs a cap-guarded insert serialized per user: a per-user
// advisory transaction lock makes the `count(*) < cap` guard atomic under READ
// COMMITTED, so two concurrent inserts cannot both pass it and exceed
// MaxFeedChannels. The lock key is namespaced (`feed-cap:<user>`) so it does not
// collide with the raw-user-id advisory locks used by the message-send/bot paths.
// It returns the affected row count.
func (s *FeedStore) execFeedCapInsert(ctx context.Context, userID int64, query string, args ...any) (int64, error) {
	beginner, ok := s.db.(txBeginner)
	if !ok {
		return 0, fmt.Errorf("feed cap insert: db does not support transactions")
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin feed cap insert: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(ctx)
		}
	}()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('feed-cap:' || $1::bigint, 0))`, userID); err != nil {
		return 0, fmt.Errorf("lock feed cap insert: %w", err)
	}
	tag, err := tx.Exec(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit feed cap insert: %w", err)
	}
	committed = true
	return tag.RowsAffected(), nil
}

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

func (s *FeedStore) GetFeedSettings(ctx context.Context, userID int64) (store.FeedSettings, bool, error) {
	if s == nil || s.db == nil || userID == 0 {
		return store.FeedSettings{}, false, domain.ErrFeedInvalid
	}
	var settings store.FeedSettings
	var filterIDs []int32
	var langs []string
	err := s.db.QueryRow(ctx, `SELECT user_id,exclude_archive,open_added,expanded_view,filter_ids,
for_you_translate_to_lang,for_you_do_not_translate_langs
FROM feed_settings WHERE user_id=$1`, userID).
		Scan(&settings.UserID, &settings.ExcludeArchive, &settings.OpenAdded, &settings.ExpandedView,
			&filterIDs, &settings.ForYouTranslateToLang, &langs)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.FeedSettings{}, false, nil
	}
	if err != nil {
		return store.FeedSettings{}, false, fmt.Errorf("get feed settings: %w", err)
	}
	settings.FilterIDs = make([]int, len(filterIDs))
	for i, id := range filterIDs {
		settings.FilterIDs[i] = int(id)
	}
	settings.ForYouDoNotTranslateLangs = append([]string(nil), langs...)
	return settings, true, nil
}

func (s *FeedStore) SetFeedSettings(ctx context.Context, settings store.FeedSettings) error {
	if s == nil || s.db == nil || settings.UserID == 0 {
		return domain.ErrFeedInvalid
	}
	filterIDs, err := feedFilterIDsToInt32(settings.FilterIDs)
	if err != nil {
		return err
	}
	// for_you_do_not_translate_langs is text[] NOT NULL: pgx encodes a nil slice
	// as SQL NULL, which a NOT NULL column rejects, so normalize it to an empty
	// array (the column default never applies to an explicit NULL).
	langs := settings.ForYouDoNotTranslateLangs
	if langs == nil {
		langs = []string{}
	}
	_, err = s.db.Exec(ctx, `INSERT INTO feed_settings
(user_id,exclude_archive,open_added,expanded_view,filter_ids,for_you_translate_to_lang,for_you_do_not_translate_langs,updated_at)
VALUES($1,$2,$3,$4,$5,$6,$7,now())
ON CONFLICT (user_id) DO UPDATE SET
exclude_archive=EXCLUDED.exclude_archive,
open_added=EXCLUDED.open_added,
expanded_view=EXCLUDED.expanded_view,
filter_ids=EXCLUDED.filter_ids,
for_you_translate_to_lang=EXCLUDED.for_you_translate_to_lang,
for_you_do_not_translate_langs=EXCLUDED.for_you_do_not_translate_langs,
updated_at=now()`,
		settings.UserID, settings.ExcludeArchive, settings.OpenAdded, settings.ExpandedView,
		filterIDs, settings.ForYouTranslateToLang, langs)
	if err != nil {
		return fmt.Errorf("set feed settings: %w", err)
	}
	return nil
}

func (s *FeedStore) ListFeedHiddenChannels(ctx context.Context, userID int64, limit int) ([]store.FeedHiddenChannel, error) {
	if s == nil || s.db == nil || userID == 0 {
		return nil, domain.ErrFeedInvalid
	}
	query := `SELECT peer_type,peer_id,hidden_at FROM feed_hidden_channels
WHERE user_id=$1 ORDER BY hidden_at DESC, peer_type, peer_id`
	args := []any{userID}
	if limit > 0 {
		query += fmt.Sprintf(" LIMIT $%d", len(args)+1)
		args = append(args, limit)
	}
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list feed hidden channels: %w", err)
	}
	defer rows.Close()
	out := make([]store.FeedHiddenChannel, 0)
	for rows.Next() {
		var entry store.FeedHiddenChannel
		var peerType string
		if err := rows.Scan(&peerType, &entry.Peer.ID, &entry.HiddenAt); err != nil {
			return nil, fmt.Errorf("scan feed hidden channel: %w", err)
		}
		entry.UserID = userID
		entry.Peer.Type = domain.PeerType(peerType)
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate feed hidden channels: %w", err)
	}
	return out, nil
}

func (s *FeedStore) SetFeedHiddenChannel(ctx context.Context, userID int64, peer domain.Peer, hiddenAt int) error {
	if s == nil || s.db == nil || userID == 0 {
		return domain.ErrFeedInvalid
	}
	// A new peer is only inserted while the set is below MaxFeedChannels (an
	// existing peer is always upserted). The count guard runs under a per-user
	// advisory transaction lock, so concurrent inserts cannot both pass it and
	// exceed the cap. When the guard rejects, the store returns ErrFeedCapExceeded
	// so the RPC surfaces LIMIT_INVALID instead of a false success.
	rows, err := s.execFeedCapInsert(ctx, userID, `INSERT INTO feed_hidden_channels (user_id,peer_type,peer_id,hidden_at,updated_at)
SELECT $1,$2::text,$3::bigint,$4,now()
WHERE EXISTS (SELECT 1 FROM feed_hidden_channels WHERE user_id=$1 AND peer_type=$2::text AND peer_id=$3::bigint)
   OR (SELECT count(*) FROM feed_hidden_channels WHERE user_id=$1) < $5::bigint
ON CONFLICT (user_id,peer_type,peer_id) DO UPDATE SET hidden_at=EXCLUDED.hidden_at,updated_at=now()`,
		userID, string(peer.Type), peer.ID, hiddenAt, domain.MaxFeedChannels)
	if err != nil {
		return fmt.Errorf("set feed hidden channel: %w", err)
	}
	if rows == 0 {
		return store.ErrFeedCapExceeded
	}
	return nil
}

func (s *FeedStore) DeleteFeedHiddenChannel(ctx context.Context, userID int64, peer domain.Peer) error {
	if s == nil || s.db == nil || userID == 0 {
		return domain.ErrFeedInvalid
	}
	_, err := s.db.Exec(ctx, `DELETE FROM feed_hidden_channels
WHERE user_id=$1 AND peer_type=$2 AND peer_id=$3`, userID, string(peer.Type), peer.ID)
	if err != nil {
		return fmt.Errorf("delete feed hidden channel: %w", err)
	}
	return nil
}

func (s *FeedStore) RemoveFeedHiddenChannelForChannel(ctx context.Context, channelID int64) error {
	if s == nil || s.db == nil || channelID == 0 {
		return domain.ErrFeedInvalid
	}
	if _, err := s.db.Exec(ctx, `DELETE FROM feed_hidden_channels
WHERE peer_type=$1 AND peer_id=$2`, string(domain.PeerTypeChannel), channelID); err != nil {
		return fmt.Errorf("remove feed hidden channel for channel: %w", err)
	}
	return nil
}

func (s *FeedStore) ListFeedNewsChannels(ctx context.Context, userID int64, limit int) ([]store.FeedNewsChannel, error) {
	if s == nil || s.db == nil || userID == 0 {
		return nil, domain.ErrFeedInvalid
	}
	query := `SELECT channel_id,added_at FROM feed_news_channels
WHERE user_id=$1 ORDER BY added_at DESC, channel_id`
	args := []any{userID}
	if limit > 0 {
		query += fmt.Sprintf(" LIMIT $%d", len(args)+1)
		args = append(args, limit)
	}
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list feed news channels: %w", err)
	}
	defer rows.Close()
	out := make([]store.FeedNewsChannel, 0)
	for rows.Next() {
		var entry store.FeedNewsChannel
		if err := rows.Scan(&entry.ChannelID, &entry.AddedAt); err != nil {
			return nil, fmt.Errorf("scan feed news channel: %w", err)
		}
		entry.UserID = userID
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate feed news channels: %w", err)
	}
	return out, nil
}

func (s *FeedStore) AddFeedNewsChannel(ctx context.Context, userID, channelID int64, addedAt int) error {
	if s == nil || s.db == nil || userID == 0 || channelID == 0 {
		return domain.ErrFeedInvalid
	}
	// A new channel is only inserted while the set is below MaxFeedChannels (an
	// existing channel is always upserted). The count guard runs under a per-user
	// advisory transaction lock, so concurrent joins cannot both pass it and exceed
	// the cap. When the guard rejects, the store returns ErrFeedCapExceeded so the
	// RPC surfaces LIMIT_INVALID instead of a false success.
	rows, err := s.execFeedCapInsert(ctx, userID, `INSERT INTO feed_news_channels (user_id,channel_id,added_at,updated_at)
SELECT $1,$2::bigint,$3,now()
WHERE EXISTS (SELECT 1 FROM feed_news_channels WHERE user_id=$1 AND channel_id=$2::bigint)
   OR (SELECT count(*) FROM feed_news_channels WHERE user_id=$1) < $4::bigint
ON CONFLICT (user_id,channel_id) DO UPDATE SET added_at=EXCLUDED.added_at,updated_at=now()`,
		userID, channelID, addedAt, domain.MaxFeedChannels)
	if err != nil {
		return fmt.Errorf("add feed news channel: %w", err)
	}
	if rows == 0 {
		return store.ErrFeedCapExceeded
	}
	return nil
}

func (s *FeedStore) RemoveFeedNewsChannel(ctx context.Context, userID, channelID int64) error {
	if s == nil || s.db == nil || userID == 0 {
		return domain.ErrFeedInvalid
	}
	if _, err := s.db.Exec(ctx, `DELETE FROM feed_news_channels WHERE user_id=$1 AND channel_id=$2`, userID, channelID); err != nil {
		return fmt.Errorf("remove feed news channel: %w", err)
	}
	return nil
}

func (s *FeedStore) IsFeedNewsChannel(ctx context.Context, userID, channelID int64) (bool, error) {
	if s == nil || s.db == nil || userID == 0 {
		return false, domain.ErrFeedInvalid
	}
	var exists bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM feed_news_channels WHERE user_id=$1 AND channel_id=$2)`,
		userID, channelID).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("query feed news channel: %w", err)
	}
	return exists, nil
}

func (s *FeedStore) RemoveFeedNewsChannelForChannel(ctx context.Context, channelID int64) error {
	if s == nil || s.db == nil || channelID == 0 {
		return domain.ErrFeedInvalid
	}
	if _, err := s.db.Exec(ctx, `DELETE FROM feed_news_channels WHERE channel_id=$1`, channelID); err != nil {
		return fmt.Errorf("remove feed news channel for channel: %w", err)
	}
	return nil
}

func (s *FeedStore) SetFeedOpenAdded(ctx context.Context, userID int64, openAdded bool) error {
	if s == nil || s.db == nil || userID == 0 {
		return domain.ErrFeedInvalid
	}
	_, err := s.db.Exec(ctx, `INSERT INTO feed_settings (user_id,open_added,filter_ids,for_you_do_not_translate_langs,updated_at)
VALUES($1,$2,'{}','{}',now())
ON CONFLICT (user_id) DO UPDATE SET open_added=EXCLUDED.open_added, updated_at=now()`, userID, openAdded)
	if err != nil {
		return fmt.Errorf("set feed open_added: %w", err)
	}
	return nil
}

func (s *FeedStore) SetFeedExpandedView(ctx context.Context, userID int64, expandedView bool) error {
	if s == nil || s.db == nil || userID == 0 {
		return domain.ErrFeedInvalid
	}
	_, err := s.db.Exec(ctx, `INSERT INTO feed_settings (user_id,expanded_view,filter_ids,for_you_do_not_translate_langs,updated_at)
VALUES($1,$2,'{}','{}',now())
ON CONFLICT (user_id) DO UPDATE SET expanded_view=EXCLUDED.expanded_view, updated_at=now()`, userID, expandedView)
	if err != nil {
		return fmt.Errorf("set feed expanded_view: %w", err)
	}
	return nil
}

func (s *FeedStore) SetFeedForYouSettings(ctx context.Context, userID int64, translateToLang *string, doNotTranslateLangs []string) error {
	if s == nil || s.db == nil || userID == 0 {
		return domain.ErrFeedInvalid
	}
	// A nil translateToLang / doNotTranslateLangs leaves the column unchanged via
	// COALESCE; a non-nil empty slice clears it. filter_ids keeps its default on
	// insert and is untouched on conflict. Explicit casts are required because an
	// untyped parameter in COALESCE would be inferred as text and fail against the
	// text[] column (or as inconsistent across the two branches).
	_, err := s.db.Exec(ctx, `INSERT INTO feed_settings (user_id,for_you_translate_to_lang,for_you_do_not_translate_langs,filter_ids,updated_at)
VALUES($1,COALESCE($2::text,''),COALESCE($3::text[],'{}'::text[]),'{}',now())
ON CONFLICT (user_id) DO UPDATE SET
for_you_translate_to_lang=COALESCE($2::text, feed_settings.for_you_translate_to_lang),
for_you_do_not_translate_langs=COALESCE($3::text[], feed_settings.for_you_do_not_translate_langs),
updated_at=now()`, userID, translateToLang, doNotTranslateLangs)
	if err != nil {
		return fmt.Errorf("set feed for-you settings: %w", err)
	}
	return nil
}

func (s *FeedStore) SetFeedSources(ctx context.Context, userID int64, filterIDs []int, excludeArchive bool) error {
	if s == nil || s.db == nil || userID == 0 {
		return domain.ErrFeedInvalid
	}
	// filter_ids is int[] NOT NULL: pgx encodes a nil slice as SQL NULL, which the
	// column rejects, so normalize it to an empty array.
	ids, err := feedFilterIDsToInt32(filterIDs)
	if err != nil {
		return err
	}
	if ids == nil {
		ids = []int32{}
	}
	_, err = s.db.Exec(ctx, `INSERT INTO feed_settings (user_id,exclude_archive,filter_ids,for_you_do_not_translate_langs,updated_at)
VALUES($1,$2,$3,'{}',now())
ON CONFLICT (user_id) DO UPDATE SET
exclude_archive=EXCLUDED.exclude_archive,
filter_ids=EXCLUDED.filter_ids,
updated_at=now()`, userID, excludeArchive, ids)
	if err != nil {
		return fmt.Errorf("set feed sources: %w", err)
	}
	return nil
}
