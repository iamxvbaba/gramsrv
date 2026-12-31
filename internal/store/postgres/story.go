package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"telesrv/internal/domain"
	"telesrv/internal/store/postgres/sqlcgen"
)

// StoryStore persists Telegram story snapshots and per-viewer state in PG.
type StoryStore struct {
	db sqlcgen.DBTX
}

// NewStoryStore creates a PostgreSQL-backed story store.
func NewStoryStore(db sqlcgen.DBTX) *StoryStore {
	return &StoryStore{db: db}
}

const storySelectColumns = `
    s.owner_peer_type,
    s.owner_peer_id,
    s.story_id,
    s.random_id,
    s.date,
    s.expire_date,
    s.deleted,
    s.pinned,
    s.pinned_to_top_order,
    s.public,
    s.close_friends,
    s.contacts,
    s.selected_contacts,
    s.noforwards,
    s.edited,
    COALESCE(s.privacy_rules::text, '[]')::text,
    s.allow_user_ids,
    s.disallow_user_ids,
    s.caption,
    COALESCE(s.entities::text, '[]')::text,
    COALESCE(s.media::text, '{}')::text,
    COALESCE(s.media_areas::text, '[]')::text,
    COALESCE(s.fwd_from::text, '{}')::text,
    s.album_ids,
    COALESCE(s.music::text, '{}')::text`

const storyReturningColumns = `
    owner_peer_type,
    owner_peer_id,
    story_id,
    random_id,
    date,
    expire_date,
    deleted,
    pinned,
    pinned_to_top_order,
    public,
    close_friends,
    contacts,
    selected_contacts,
    noforwards,
    edited,
    COALESCE(privacy_rules::text, '[]')::text,
    allow_user_ids,
    disallow_user_ids,
    caption,
    COALESCE(entities::text, '[]')::text,
    COALESCE(media::text, '{}')::text,
    COALESCE(media_areas::text, '[]')::text,
    COALESCE(fwd_from::text, '{}')::text,
    album_ids,
    COALESCE(music::text, '{}')::text`

func storyVisiblePredicate(viewerParam string) string {
	return storyVisiblePredicateFor("s", viewerParam)
}

func storyPublicRepostVisiblePredicateFor(alias, viewerParam string) string {
	return storyBaseVisiblePredicateFor(alias, viewerParam)
}

// storyForwardSourceTypeSQL / storyForwardSourceIDSQL replicate the memory store's repost source
// resolution (memory story.go effectiveForwardSource: use Source when forward.Source.ID != 0, otherwise fall back to From).
// The original postgres code fell back to From only when the Source field was an empty string, but a
// zero-value Peer's Source.ID serializes to "0" (a non-empty string), so a "repost with only From set"
// was counted as source_id=0 -> forwards_count/list misaligned to 0, drifting from the memory behavior.
// The two stores must agree: switch wholesale between Source / From based on whether Source.ID is 0.
func storyForwardSourceTypeSQL(alias string) string {
	return `(CASE WHEN COALESCE(NULLIF(` + alias + `.fwd_from->'Source'->>'ID', ''), '0')::bigint <> 0
        THEN ` + alias + `.fwd_from->'Source'->>'Type'
        ELSE ` + alias + `.fwd_from->'From'->>'Type' END)`
}

func storyForwardSourceIDSQL(alias string) string {
	return `(CASE WHEN COALESCE(NULLIF(` + alias + `.fwd_from->'Source'->>'ID', ''), '0')::bigint <> 0
        THEN (` + alias + `.fwd_from->'Source'->>'ID')::bigint
        ELSE (` + alias + `.fwd_from->'From'->>'ID')::bigint END)`
}

func storyVisiblePredicateFor(alias, viewerParam string) string {
	return `(
    (` + alias + `.owner_peer_type <> 'channel'
      OR EXISTS (
        SELECT 1
        FROM channel_members cm
        WHERE cm.channel_id = ` + alias + `.owner_peer_id
          AND cm.user_id = ` + viewerParam + `
          AND cm.status = 'active'
          AND NOT COALESCE((cm.banned_rights->>'ViewMessages')::boolean, false)
      )
    )
    AND ` + storyBaseVisiblePredicateFor(alias, viewerParam) + `
)`
}

func storyBaseVisiblePredicateFor(alias, viewerParam string) string {
	return `(
    (` + alias + `.owner_peer_type = 'user' AND ` + alias + `.owner_peer_id = ` + viewerParam + `)
    OR (
      NOT (
        ` + alias + `.owner_peer_type = 'user'
        AND EXISTS (
          SELECT 1
          FROM contact_blocks b
          WHERE b.owner_user_id = ` + alias + `.owner_peer_id
            AND b.blocked_user_id = ` + viewerParam + `
            AND (b.until_date = 0 OR b.until_date > EXTRACT(EPOCH FROM now())::int)
        )
      )
      AND
      NOT (` + viewerParam + ` = ANY(` + alias + `.disallow_user_ids))
      AND (
        ` + alias + `.public
        OR ` + viewerParam + ` = ANY(` + alias + `.allow_user_ids)
        OR (
          ` + alias + `.owner_peer_type = 'user'
          AND ` + alias + `.contacts
          AND EXISTS (
            SELECT 1
            FROM contacts c
            WHERE c.user_id = ` + alias + `.owner_peer_id
              AND c.contact_user_id = ` + viewerParam + `
          )
        )
        OR (
          ` + alias + `.owner_peer_type = 'user'
          AND ` + alias + `.close_friends
          AND EXISTS (
            SELECT 1
            FROM contacts c
            WHERE c.user_id = ` + alias + `.owner_peer_id
              AND c.contact_user_id = ` + viewerParam + `
              AND c.close_friend
          )
        )
      )
    )
)`
}

func (s *StoryStore) CreateStory(ctx context.Context, req domain.StoryCreateRequest) (domain.StoryCreateResult, error) {
	if err := validatePGStoryPeer(req.Owner); err != nil {
		return domain.StoryCreateResult{}, err
	}
	if req.RandomID == 0 {
		return domain.StoryCreateResult{}, domain.ErrStoryIDInvalid
	}
	if existing, ok, err := s.storyByRandomID(ctx, req.Owner, req.RandomID); err != nil {
		return domain.StoryCreateResult{}, err
	} else if ok {
		return domain.StoryCreateResult{Story: existing, Duplicate: true}, nil
	}
	if err := s.validatePGStoryAlbumsForAttach(ctx, req.Owner, req.Albums); err != nil {
		return domain.StoryCreateResult{}, err
	}
	entities, err := encodeMessageEntities(req.Entities)
	if err != nil {
		return domain.StoryCreateResult{}, fmt.Errorf("encode story entities: %w", err)
	}
	media, err := encodeMessageMedia(req.Media)
	if err != nil {
		return domain.StoryCreateResult{}, fmt.Errorf("encode story media: %w", err)
	}
	mediaAreas, err := encodeStoryMediaAreas(req.MediaAreas)
	if err != nil {
		return domain.StoryCreateResult{}, fmt.Errorf("encode story media areas: %w", err)
	}
	forward, err := encodeStoryForward(req.Forward)
	if err != nil {
		return domain.StoryCreateResult{}, fmt.Errorf("encode story forward: %w", err)
	}
	privacyRules, err := encodePrivacyRules(req.PrivacyRules)
	if err != nil {
		return domain.StoryCreateResult{}, fmt.Errorf("encode story privacy rules: %w", err)
	}
	music, err := encodeStoryMusic(req.Music)
	if err != nil {
		return domain.StoryCreateResult{}, fmt.Errorf("encode story music: %w", err)
	}
	for attempt := 0; attempt < 5; attempt++ {
		var created domain.Story
		err := withTx(ctx, s.db, "create story", func(tx pgx.Tx) error {
			row := tx.QueryRow(ctx, `
WITH next_id AS (
  SELECT COALESCE(MAX(story_id), 0) + 1 AS story_id
  FROM stories
  WHERE owner_peer_type = $1
    AND owner_peer_id = $2
),
inserted AS (
  INSERT INTO stories (
      owner_peer_type, owner_peer_id, story_id, random_id, date, expire_date,
      deleted, pinned, pinned_to_top_order, public, close_friends, contacts, selected_contacts,
      noforwards, edited, privacy_rules, allow_user_ids, disallow_user_ids, caption, entities, media, media_areas, fwd_from,
      album_ids, music
  )
  SELECT
      $1, $2, next_id.story_id, $3, $4, $5,
      false, $6, 0, $7, $8, $9, $10,
      $11, false, $12::jsonb, $13::bigint[], $14::bigint[], $15, $16::jsonb, $17::jsonb, $18::jsonb, $19::jsonb,
      $20::int[], $21::jsonb
  FROM next_id
  WHERE next_id.story_id <= $22
  RETURNING `+storyReturningColumns+`
),
self_read AS (
  INSERT INTO story_read_states (viewer_user_id, owner_peer_type, owner_peer_id, max_read_id, date)
  SELECT owner_peer_id, owner_peer_type, owner_peer_id, story_id, date
  FROM inserted
  WHERE owner_peer_type = 'user'
  ON CONFLICT (viewer_user_id, owner_peer_type, owner_peer_id) DO UPDATE SET
    max_read_id = GREATEST(story_read_states.max_read_id, EXCLUDED.max_read_id),
    date = CASE
      WHEN EXCLUDED.max_read_id > story_read_states.max_read_id THEN EXCLUDED.date
      ELSE story_read_states.date
    END,
    updated_at = CASE
      WHEN EXCLUDED.max_read_id > story_read_states.max_read_id THEN now()
      ELSE story_read_states.updated_at
    END
  RETURNING 1
)
-- the inserted columns are already storyReturningColumns (including the evaluated COALESCE and other
-- expressions), so the outer query must not re-apply expressions under the original column names
-- (e.g. privacy_rules) -- those columns in the CTE are expression results, not raw columns, and it
-- would report "column does not exist". Just SELECT * from the CTE row (order matches
-- storyReturningColumns, scanned positionally).
SELECT * FROM inserted`,
				string(req.Owner.Type), req.Owner.ID, req.RandomID, int32(req.Date), int32(req.Date+req.Period),
				req.Pinned, req.Public, req.CloseFriends, req.Contacts, req.SelectedContacts,
				req.NoForwards, privacyRules, nonNullInt64s(req.AllowUserIDs), nonNullInt64s(req.DisallowUserIDs), req.Caption, entities, media, mediaAreas, forward,
				nonNullInt32s(sortedStoryAlbumIDs(req.Albums)), music, int32(domain.MaxStoryID))
			story, scanErr := scanPGStory(row, req.Owner.ID)
			if scanErr != nil {
				return scanErr
			}
			if err := attachPGStoryAlbumsTx(ctx, tx, req.Owner, story.ID, req.Albums); err != nil {
				return err
			}
			story.Albums = sortedStoryAlbumIDs(req.Albums)
			created = story
			return nil
		})
		if err == nil {
			return domain.StoryCreateResult{Story: created}, nil
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.StoryCreateResult{}, domain.ErrStoryIDInvalid
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			if existing, ok, loadErr := s.storyByRandomID(ctx, req.Owner, req.RandomID); loadErr != nil {
				return domain.StoryCreateResult{}, loadErr
			} else if ok {
				return domain.StoryCreateResult{Story: existing, Duplicate: true}, nil
			}
			continue
		}
		return domain.StoryCreateResult{}, fmt.Errorf("create story: %w", err)
	}
	return domain.StoryCreateResult{}, fmt.Errorf("create story: exhausted id allocation retries")
}

func (s *StoryStore) UpsertStory(ctx context.Context, req domain.UpsertStoryRequest) (domain.Story, error) {
	story := clonePGStory(req.Story)
	if err := validatePGStoryIdentity(story.Owner, story.ID); err != nil {
		return domain.Story{}, err
	}
	if story.Deleted || !story.Pinned {
		story.PinnedToTopOrder = 0
	}
	entities, err := encodeMessageEntities(story.Entities)
	if err != nil {
		return domain.Story{}, fmt.Errorf("encode story entities: %w", err)
	}
	media, err := encodeMessageMedia(story.Media)
	if err != nil {
		return domain.Story{}, fmt.Errorf("encode story media: %w", err)
	}
	mediaAreas, err := encodeStoryMediaAreas(story.MediaAreas)
	if err != nil {
		return domain.Story{}, fmt.Errorf("encode story media areas: %w", err)
	}
	forward, err := encodeStoryForward(story.Forward)
	if err != nil {
		return domain.Story{}, fmt.Errorf("encode story forward: %w", err)
	}
	privacyRules, err := encodePrivacyRules(story.PrivacyRules)
	if err != nil {
		return domain.Story{}, fmt.Errorf("encode story privacy rules: %w", err)
	}
	music, err := encodeStoryMusic(story.Music)
	if err != nil {
		return domain.Story{}, fmt.Errorf("encode story music: %w", err)
	}
	row := s.db.QueryRow(ctx, `
INSERT INTO stories (
    owner_peer_type, owner_peer_id, story_id, random_id, date, expire_date,
    deleted, pinned, pinned_to_top_order, public, close_friends, contacts, selected_contacts,
    noforwards, edited, privacy_rules, allow_user_ids, disallow_user_ids, caption, entities, media, media_areas, fwd_from,
    album_ids, music
) VALUES (
    $1, $2, $3, $4, $5, $6,
    $7, $8, $9, $10, $11, $12, $13,
    $14, $15, $16::jsonb, $17::bigint[], $18::bigint[], $19, $20::jsonb, $21::jsonb, $22::jsonb, $23::jsonb,
    $24::int[], $25::jsonb
)
ON CONFLICT (owner_peer_type, owner_peer_id, story_id) DO UPDATE SET
    random_id = EXCLUDED.random_id,
    date = EXCLUDED.date,
    expire_date = EXCLUDED.expire_date,
    deleted = EXCLUDED.deleted,
    pinned = EXCLUDED.pinned,
    pinned_to_top_order = EXCLUDED.pinned_to_top_order,
    public = EXCLUDED.public,
    close_friends = EXCLUDED.close_friends,
    contacts = EXCLUDED.contacts,
    selected_contacts = EXCLUDED.selected_contacts,
    noforwards = EXCLUDED.noforwards,
    edited = EXCLUDED.edited,
    privacy_rules = EXCLUDED.privacy_rules,
    allow_user_ids = EXCLUDED.allow_user_ids,
    disallow_user_ids = EXCLUDED.disallow_user_ids,
    caption = EXCLUDED.caption,
    entities = EXCLUDED.entities,
    media = EXCLUDED.media,
    media_areas = EXCLUDED.media_areas,
    fwd_from = EXCLUDED.fwd_from,
    album_ids = EXCLUDED.album_ids,
    music = EXCLUDED.music,
    updated_at = now()
RETURNING `+storyReturningColumns,
		string(story.Owner.Type), story.Owner.ID, int32(story.ID), story.RandomID, int32(story.Date), int32(story.ExpireDate),
		story.Deleted, story.Pinned, story.PinnedToTopOrder, story.Public, story.CloseFriends, story.Contacts, story.SelectedContacts,
		story.NoForwards, story.Edited, privacyRules, nonNullInt64s(story.AllowUserIDs), nonNullInt64s(story.DisallowUserIDs), story.Caption, entities, media, mediaAreas, forward,
		nonNullInt32s(sortedStoryAlbumIDs(story.Albums)), music)
	out, err := scanPGStory(row, 0)
	if err != nil {
		return domain.Story{}, fmt.Errorf("upsert story: %w", err)
	}
	return out, nil
}

func (s *StoryStore) ListActiveStories(ctx context.Context, viewerUserID int64, hidden bool, now, limit int) (domain.StoryList, error) {
	return s.ListActiveStoriesPage(ctx, viewerUserID, hidden, now, domain.StoryListCursor{}, limit)
}

func (s *StoryStore) ListActiveStoriesPage(ctx context.Context, viewerUserID int64, hidden bool, now int, cursor domain.StoryListCursor, limit int) (domain.StoryList, error) {
	if viewerUserID == 0 {
		return domain.StoryList{}, nil
	}
	limit = clampPGStoryLimit(limit)
	total, err := s.countActiveStoryPeers(ctx, viewerUserID, hidden, now)
	if err != nil {
		return domain.StoryList{}, err
	}
	owners, err := s.listActiveStoryPeerPage(ctx, viewerUserID, hidden, now, cursor, limit+1)
	if err != nil {
		return domain.StoryList{}, err
	}
	hasMore := len(owners) > limit
	if hasMore {
		owners = owners[:limit]
	}
	if len(owners) == 0 {
		return domain.StoryList{Count: total}, nil
	}
	stories, err := s.listActiveStoriesForPeers(ctx, viewerUserID, now, owners)
	if err != nil {
		return domain.StoryList{}, err
	}
	if err := s.populateStoryViewState(ctx, viewerUserID, stories); err != nil {
		return domain.StoryList{}, err
	}
	if err := s.recordStoryExposures(ctx, viewerUserID, stories); err != nil {
		return domain.StoryList{}, err
	}
	reads, err := s.ListReadStates(ctx, viewerUserID)
	if err != nil {
		return domain.StoryList{}, err
	}
	peers := groupPGPeerStories(stories, reads)
	return domain.StoryList{
		Count:   total,
		HasMore: hasMore,
		Stories: stories,
		Peers:   peers,
	}, nil
}

func (s *StoryStore) ActiveStoriesDigest(ctx context.Context, viewerUserID int64, hidden bool, now int) (domain.StoryListDigest, error) {
	if viewerUserID == 0 {
		return domain.StoryListDigest{}, nil
	}
	rows, err := s.db.Query(ctx, `
SELECT `+storySelectColumns+`
FROM stories s
LEFT JOIN story_hidden_peers h
  ON h.viewer_user_id = $1
 AND h.owner_peer_type = s.owner_peer_type
 AND h.owner_peer_id = s.owner_peer_id
WHERE s.deleted = false
  AND s.expire_date > $2
  AND `+storyVisiblePredicate("$1")+`
  AND (($3::boolean AND h.viewer_user_id IS NOT NULL) OR (NOT $3::boolean AND h.viewer_user_id IS NULL))
ORDER BY s.date DESC, s.owner_peer_type ASC, s.owner_peer_id ASC, s.story_id DESC`, viewerUserID, int32(now), hidden)
	if err != nil {
		return domain.StoryListDigest{}, fmt.Errorf("digest active stories: %w", err)
	}
	stories, err := scanPGStories(rows, viewerUserID)
	if err != nil {
		return domain.StoryListDigest{}, err
	}
	if len(stories) == 0 {
		return domain.StoryListDigest{}, nil
	}
	if err := s.populateStoryViewState(ctx, viewerUserID, stories); err != nil {
		return domain.StoryListDigest{}, err
	}
	reads, err := s.ListReadStates(ctx, viewerUserID)
	if err != nil {
		return domain.StoryListDigest{}, err
	}
	return domain.DigestStoryPeerList(groupPGPeerStories(stories, reads)), nil
}

type activeStoryPeerOwner struct {
	peer    domain.Peer
	maxDate int
}

func (s *StoryStore) countActiveStoryPeers(ctx context.Context, viewerUserID int64, hidden bool, now int) (int, error) {
	var count int
	if err := s.db.QueryRow(ctx, `
SELECT COUNT(*)
FROM (
  SELECT s.owner_peer_type, s.owner_peer_id
  FROM stories s
  LEFT JOIN story_hidden_peers h
    ON h.viewer_user_id = $1
   AND h.owner_peer_type = s.owner_peer_type
   AND h.owner_peer_id = s.owner_peer_id
  WHERE s.deleted = false
    AND s.expire_date > $2
    AND `+storyVisiblePredicate("$1")+`
    AND (($3::boolean AND h.viewer_user_id IS NOT NULL) OR (NOT $3::boolean AND h.viewer_user_id IS NULL))
  GROUP BY s.owner_peer_type, s.owner_peer_id
) peers`, viewerUserID, int32(now), hidden).Scan(&count); err != nil {
		return 0, fmt.Errorf("count active story peers: %w", err)
	}
	return count, nil
}

func (s *StoryStore) listActiveStoryPeerPage(ctx context.Context, viewerUserID int64, hidden bool, now int, cursor domain.StoryListCursor, limit int) ([]activeStoryPeerOwner, error) {
	limit = clampPGStoryProbeLimit(limit)
	args := []any{viewerUserID, int32(now), hidden}
	having := ""
	if cursor.Set {
		args = append(args, int32(cursor.Date), string(cursor.Peer.Type), cursor.Peer.ID)
		having = `
HAVING MAX(s.date) < $4
    OR (MAX(s.date) = $4 AND (s.owner_peer_type > $5 OR (s.owner_peer_type = $5 AND s.owner_peer_id > $6)))`
	}
	args = append(args, int32(limit))
	limitParam := len(args)
	rows, err := s.db.Query(ctx, `
SELECT s.owner_peer_type, s.owner_peer_id, MAX(s.date)::int AS max_date
FROM stories s
LEFT JOIN story_hidden_peers h
  ON h.viewer_user_id = $1
 AND h.owner_peer_type = s.owner_peer_type
 AND h.owner_peer_id = s.owner_peer_id
WHERE s.deleted = false
  AND s.expire_date > $2
  AND `+storyVisiblePredicate("$1")+`
  AND (($3::boolean AND h.viewer_user_id IS NOT NULL) OR (NOT $3::boolean AND h.viewer_user_id IS NULL))
GROUP BY s.owner_peer_type, s.owner_peer_id`+having+`
ORDER BY max_date DESC, s.owner_peer_type ASC, s.owner_peer_id ASC
LIMIT $`+fmt.Sprint(limitParam), args...)
	if err != nil {
		return nil, fmt.Errorf("list active story peer page: %w", err)
	}
	defer rows.Close()
	owners := make([]activeStoryPeerOwner, 0, limit)
	for rows.Next() {
		var peerType string
		var owner activeStoryPeerOwner
		if err := rows.Scan(&peerType, &owner.peer.ID, &owner.maxDate); err != nil {
			return nil, fmt.Errorf("scan active story peer page: %w", err)
		}
		owner.peer.Type = domain.PeerType(peerType)
		owners = append(owners, owner)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active story peer page: %w", err)
	}
	return owners, nil
}

func (s *StoryStore) listActiveStoriesForPeers(ctx context.Context, viewerUserID int64, now int, owners []activeStoryPeerOwner) ([]domain.Story, error) {
	args := []any{viewerUserID, int32(now)}
	clauses := make([]string, 0, len(owners))
	for _, owner := range owners {
		args = append(args, string(owner.peer.Type), owner.peer.ID)
		clauses = append(clauses, fmt.Sprintf("(s.owner_peer_type = $%d AND s.owner_peer_id = $%d)", len(args)-1, len(args)))
	}
	rows, err := s.db.Query(ctx, `
SELECT `+storySelectColumns+`
FROM stories s
WHERE s.deleted = false
  AND s.expire_date > $2
  AND `+storyVisiblePredicate("$1")+`
  AND (`+strings.Join(clauses, " OR ")+`)
ORDER BY s.date DESC, s.owner_peer_type ASC, s.owner_peer_id ASC, s.story_id DESC`, args...)
	if err != nil {
		return nil, fmt.Errorf("list active stories for peers: %w", err)
	}
	stories, err := scanPGStories(rows, viewerUserID)
	if err != nil {
		return nil, err
	}
	return stories, nil
}

func (s *StoryStore) ListOwnerActiveStories(ctx context.Context, owner domain.Peer, now, limit int) (domain.StoryList, error) {
	if err := validatePGStoryPeer(owner); err != nil {
		return domain.StoryList{}, err
	}
	limit = clampPGStoryLimit(limit)
	rows, err := s.db.Query(ctx, `
SELECT `+storySelectColumns+`
FROM stories s
WHERE s.owner_peer_type = $1
  AND s.owner_peer_id = $2
  AND s.deleted = false
  AND s.expire_date > $3
ORDER BY s.story_id ASC
LIMIT $4`, string(owner.Type), owner.ID, int32(now), int32(limit))
	if err != nil {
		return domain.StoryList{}, fmt.Errorf("list owner active stories: %w", err)
	}
	stories, err := scanPGStories(rows, 0)
	if err != nil {
		return domain.StoryList{}, err
	}
	for i := range stories {
		stories[i] = fanoutPGStorySnapshot(stories[i])
	}
	return domain.StoryList{Count: len(stories), Stories: stories}, nil
}

func (s *StoryStore) GetPeerStories(ctx context.Context, viewerUserID int64, peer domain.Peer, now int) (domain.PeerStories, error) {
	if err := validatePGStoryPeer(peer); err != nil {
		return domain.PeerStories{}, err
	}
	rows, err := s.db.Query(ctx, `
SELECT `+storySelectColumns+`
FROM stories s
WHERE s.owner_peer_type = $1
  AND s.owner_peer_id = $2
  AND s.deleted = false
  AND s.expire_date > $3
  AND `+storyVisiblePredicate("$4")+`
ORDER BY s.story_id ASC`, string(peer.Type), peer.ID, int32(now), viewerUserID)
	if err != nil {
		return domain.PeerStories{}, fmt.Errorf("get peer stories: %w", err)
	}
	stories, err := scanPGStories(rows, viewerUserID)
	if err != nil {
		return domain.PeerStories{}, err
	}
	if err := s.populateStoryViewState(ctx, viewerUserID, stories); err != nil {
		return domain.PeerStories{}, err
	}
	if err := s.recordStoryExposures(ctx, viewerUserID, stories); err != nil {
		return domain.PeerStories{}, err
	}
	read, err := s.getReadState(ctx, viewerUserID, peer)
	if err != nil {
		return domain.PeerStories{}, err
	}
	return domain.PeerStories{Peer: peer, MaxReadID: read.MaxReadID, Stories: stories}, nil
}

// StoryExists reports whether storyID exists, is not deleted, and is visible
// to viewerUserID without recording an exposure.
func (s *StoryStore) StoryExists(ctx context.Context, viewerUserID int64, peer domain.Peer, storyID int) (bool, error) {
	if err := validatePGStoryPeer(peer); err != nil {
		return false, err
	}
	if storyID <= 0 || storyID > domain.MaxStoryID {
		return false, domain.ErrStoryIDInvalid
	}
	var exists bool
	if err := s.db.QueryRow(ctx, `
SELECT EXISTS (
  SELECT 1
  FROM stories s
  WHERE s.owner_peer_type = $1
    AND s.owner_peer_id = $2
    AND s.story_id = $3
    AND s.deleted = false
    AND `+storyVisiblePredicate("$4")+`
)`, string(peer.Type), peer.ID, int32(storyID), viewerUserID).Scan(&exists); err != nil {
		return false, fmt.Errorf("check story existence: %w", err)
	}
	return exists, nil
}

func (s *StoryStore) GetStoriesByID(ctx context.Context, viewerUserID int64, peer domain.Peer, ids []int, now int) (domain.StoryList, error) {
	_ = now
	if err := validatePGStoryPeer(peer); err != nil {
		return domain.StoryList{}, err
	}
	ids, err := normalizePGStoryIDsNonEmpty(ids)
	if err != nil {
		return domain.StoryList{}, err
	}
	rows, err := s.db.Query(ctx, `
SELECT `+storySelectColumns+`
FROM stories s
WHERE s.owner_peer_type = $1
  AND s.owner_peer_id = $2
  AND s.story_id = ANY($3::int[])
  AND s.deleted = false
  AND `+storyVisiblePredicate("$4")+`
ORDER BY array_position($3::int[], s.story_id)`, string(peer.Type), peer.ID, int32s(ids), viewerUserID)
	if err != nil {
		return domain.StoryList{}, fmt.Errorf("get stories by id: %w", err)
	}
	stories, err := scanPGStories(rows, viewerUserID)
	if err != nil {
		return domain.StoryList{}, err
	}
	if err := s.populateStoryViewState(ctx, viewerUserID, stories); err != nil {
		return domain.StoryList{}, err
	}
	if err := s.recordStoryExposures(ctx, viewerUserID, stories); err != nil {
		return domain.StoryList{}, err
	}
	return domain.StoryList{Count: len(stories), Stories: stories}, nil
}

func (s *StoryStore) ListPinnedStories(ctx context.Context, viewerUserID int64, peer domain.Peer, offsetID, limit, now int) (domain.StoryList, error) {
	_ = now
	if err := validatePGStoryPeer(peer); err != nil {
		return domain.StoryList{}, err
	}
	if offsetID < 0 {
		offsetID = 0
	}
	limit = clampPGStoryLimit(limit)
	var count int
	var pinnedToTop32 []int32
	if err := s.db.QueryRow(ctx, `
SELECT COUNT(*)::int,
       COALESCE(
         array_agg(s.story_id ORDER BY s.pinned_to_top_order ASC, s.story_id DESC)
           FILTER (WHERE s.pinned_to_top_order > 0),
         '{}'::int[]
       )
FROM stories s
WHERE s.owner_peer_type = $1
  AND s.owner_peer_id = $2
  AND s.deleted = false
  AND s.pinned = true
  AND `+storyVisiblePredicate("$3"), string(peer.Type), peer.ID, viewerUserID).Scan(&count, &pinnedToTop32); err != nil {
		return domain.StoryList{}, fmt.Errorf("summarize pinned stories: %w", err)
	}
	pinnedToTop := make([]int, 0, len(pinnedToTop32))
	for _, id := range pinnedToTop32 {
		pinnedToTop = append(pinnedToTop, int(id))
	}
	if count == 0 {
		return domain.StoryList{Count: 0, PinnedToTop: pinnedToTop}, nil
	}
	rows, err := s.db.Query(ctx, `
SELECT `+storySelectColumns+`
FROM stories s
WHERE s.owner_peer_type = $1
  AND s.owner_peer_id = $2
  AND s.deleted = false
  AND s.pinned = true
  AND ($3::int = 0 OR s.story_id < $3)
  AND `+storyVisiblePredicate("$5")+`
ORDER BY s.story_id DESC
LIMIT $4`, string(peer.Type), peer.ID, int32(offsetID), int32(limit), viewerUserID)
	if err != nil {
		return domain.StoryList{}, fmt.Errorf("list pinned stories: %w", err)
	}
	stories, err := scanPGStories(rows, viewerUserID)
	if err != nil {
		return domain.StoryList{}, err
	}
	if err := s.populateStoryViewState(ctx, viewerUserID, stories); err != nil {
		return domain.StoryList{}, err
	}
	if err := s.recordStoryExposures(ctx, viewerUserID, stories); err != nil {
		return domain.StoryList{}, err
	}
	return domain.StoryList{Count: count, Stories: stories, PinnedToTop: pinnedToTop}, nil
}

func (s *StoryStore) HasPinnedStories(ctx context.Context, viewerUserID int64, peer domain.Peer, now int) (bool, error) {
	_ = now
	if err := validatePGStoryPeer(peer); err != nil {
		return false, err
	}
	var exists bool
	if err := s.db.QueryRow(ctx, `
SELECT EXISTS (
  SELECT 1
  FROM stories s
  WHERE s.owner_peer_type = $1
    AND s.owner_peer_id = $2
    AND s.deleted = false
    AND s.pinned = true
    AND `+storyVisiblePredicate("$3")+`
)`, string(peer.Type), peer.ID, viewerUserID).Scan(&exists); err != nil {
		return false, fmt.Errorf("has pinned stories: %w", err)
	}
	return exists, nil
}

func (s *StoryStore) ListStoriesArchive(ctx context.Context, viewerUserID int64, peer domain.Peer, offsetID, limit, now int) (domain.StoryList, error) {
	if err := validatePGStoryPeer(peer); err != nil {
		return domain.StoryList{}, err
	}
	if offsetID < 0 {
		offsetID = 0
	}
	var count int
	if err := s.db.QueryRow(ctx, `
SELECT count(*)::int
FROM stories s
WHERE s.owner_peer_type = $1
  AND s.owner_peer_id = $2
  AND s.deleted = false
  AND s.expire_date <= $3`, string(peer.Type), peer.ID, int32(now)).Scan(&count); err != nil {
		return domain.StoryList{}, fmt.Errorf("count story archive: %w", err)
	}
	if limit == 0 {
		return domain.StoryList{Count: count}, nil
	}
	limit = clampPGStoryLimit(limit)
	rows, err := s.db.Query(ctx, `
SELECT `+storySelectColumns+`
FROM stories s
WHERE s.owner_peer_type = $1
  AND s.owner_peer_id = $2
  AND s.deleted = false
  AND s.expire_date <= $3
  AND ($4::int = 0 OR s.story_id < $4)
ORDER BY s.story_id DESC
LIMIT $5`, string(peer.Type), peer.ID, int32(now), int32(offsetID), int32(limit))
	if err != nil {
		return domain.StoryList{}, fmt.Errorf("list story archive: %w", err)
	}
	stories, err := scanPGStories(rows, viewerUserID)
	if err != nil {
		return domain.StoryList{}, err
	}
	if err := s.populateStoryViewState(ctx, viewerUserID, stories); err != nil {
		return domain.StoryList{}, err
	}
	if err := s.recordStoryExposures(ctx, viewerUserID, stories); err != nil {
		return domain.StoryList{}, err
	}
	return domain.StoryList{Count: count, Stories: stories}, nil
}

func (s *StoryStore) ListReadStates(ctx context.Context, viewerUserID int64) ([]domain.StoryReadState, error) {
	if viewerUserID == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `
SELECT viewer_user_id, owner_peer_type, owner_peer_id, max_read_id, date
FROM story_read_states
WHERE viewer_user_id = $1
ORDER BY owner_peer_type ASC, owner_peer_id ASC`, viewerUserID)
	if err != nil {
		return nil, fmt.Errorf("list story read states: %w", err)
	}
	defer rows.Close()
	out := make([]domain.StoryReadState, 0)
	for rows.Next() {
		var state domain.StoryReadState
		var peerType string
		if err := rows.Scan(&state.ViewerID, &peerType, &state.Peer.ID, &state.MaxReadID, &state.Date); err != nil {
			return nil, fmt.Errorf("scan story read state: %w", err)
		}
		state.Peer.Type = domain.PeerType(peerType)
		out = append(out, state)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scan story read states: %w", err)
	}
	return out, nil
}

func (s *StoryStore) GetPeerMaxIDs(ctx context.Context, viewerUserID int64, peers []domain.Peer, now int) ([]domain.RecentStory, error) {
	if len(peers) > domain.MaxStoryIDs {
		return nil, domain.ErrStoryIDInvalid
	}
	if len(peers) == 0 {
		return nil, nil
	}
	peerTypes := make([]string, 0, len(peers))
	peerIDs := make([]int64, 0, len(peers))
	for _, peer := range peers {
		if err := validatePGStoryPeer(peer); err != nil {
			return nil, err
		}
		peerTypes = append(peerTypes, string(peer.Type))
		peerIDs = append(peerIDs, peer.ID)
	}
	rows, err := s.db.Query(ctx, `
WITH input AS (
  SELECT p.peer_type, i.peer_id, p.ord
  FROM unnest($1::text[]) WITH ORDINALITY AS p(peer_type, ord)
  JOIN unnest($2::bigint[]) WITH ORDINALITY AS i(peer_id, ord) USING (ord)
)
SELECT input.peer_type, input.peer_id, COALESCE(MAX(s.story_id), 0)::int
FROM input
LEFT JOIN stories s
  ON s.owner_peer_type = input.peer_type
 AND s.owner_peer_id = input.peer_id
 AND s.deleted = false
 AND s.expire_date > $3
 AND `+storyVisiblePredicate("$4")+`
GROUP BY input.ord, input.peer_type, input.peer_id
ORDER BY input.ord ASC`, peerTypes, peerIDs, int32(now), viewerUserID)
	if err != nil {
		return nil, fmt.Errorf("get story peer max ids: %w", err)
	}
	defer rows.Close()
	out := make([]domain.RecentStory, 0, len(peers))
	for rows.Next() {
		var peerType string
		var item domain.RecentStory
		if err := rows.Scan(&peerType, &item.Peer.ID, &item.MaxID); err != nil {
			return nil, fmt.Errorf("scan story peer max id: %w", err)
		}
		item.Peer.Type = domain.PeerType(peerType)
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scan story peer max ids: %w", err)
	}
	return out, nil
}

func (s *StoryStore) GetPeerHiddenStates(ctx context.Context, viewerUserID int64, peers []domain.Peer) (map[domain.Peer]bool, error) {
	if len(peers) > domain.MaxStoryIDs {
		return nil, domain.ErrStoryIDInvalid
	}
	if viewerUserID == 0 {
		return nil, domain.ErrStoryPeerInvalid
	}
	if len(peers) == 0 {
		return map[domain.Peer]bool{}, nil
	}
	peerTypes := make([]string, 0, len(peers))
	peerIDs := make([]int64, 0, len(peers))
	for _, peer := range peers {
		if err := validatePGStoryPeer(peer); err != nil {
			return nil, err
		}
		peerTypes = append(peerTypes, string(peer.Type))
		peerIDs = append(peerIDs, peer.ID)
	}
	rows, err := s.db.Query(ctx, `
WITH input AS (
  SELECT p.peer_type, i.peer_id, p.ord
  FROM unnest($1::text[]) WITH ORDINALITY AS p(peer_type, ord)
  JOIN unnest($2::bigint[]) WITH ORDINALITY AS i(peer_id, ord) USING (ord)
)
SELECT input.peer_type, input.peer_id, (h.viewer_user_id IS NOT NULL) AS hidden
FROM input
LEFT JOIN story_hidden_peers h
  ON h.viewer_user_id = $3
 AND h.owner_peer_type = input.peer_type
 AND h.owner_peer_id = input.peer_id
ORDER BY input.ord ASC`, peerTypes, peerIDs, viewerUserID)
	if err != nil {
		return nil, fmt.Errorf("get story peer hidden states: %w", err)
	}
	defer rows.Close()
	out := make(map[domain.Peer]bool, len(peers))
	for rows.Next() {
		var peerType string
		var peer domain.Peer
		var hidden bool
		if err := rows.Scan(&peerType, &peer.ID, &hidden); err != nil {
			return nil, fmt.Errorf("scan story peer hidden state: %w", err)
		}
		peer.Type = domain.PeerType(peerType)
		out[peer] = hidden
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scan story peer hidden states: %w", err)
	}
	return out, nil
}

func (s *StoryStore) GetPeerStoryProjections(ctx context.Context, viewerUserID int64, peers []domain.Peer, now int) ([]domain.PeerStoryProjection, error) {
	if len(peers) > domain.MaxStoryIDs {
		return nil, domain.ErrStoryIDInvalid
	}
	if viewerUserID == 0 {
		return nil, domain.ErrStoryPeerInvalid
	}
	if len(peers) == 0 {
		return nil, nil
	}
	peerTypes := make([]string, 0, len(peers))
	peerIDs := make([]int64, 0, len(peers))
	for _, peer := range peers {
		if err := validatePGStoryPeer(peer); err != nil {
			return nil, err
		}
		peerTypes = append(peerTypes, string(peer.Type))
		peerIDs = append(peerIDs, peer.ID)
	}
	rows, err := s.db.Query(ctx, `
WITH input AS (
  SELECT p.peer_type, i.peer_id, p.ord
  FROM unnest($1::text[]) WITH ORDINALITY AS p(peer_type, ord)
  JOIN unnest($2::bigint[]) WITH ORDINALITY AS i(peer_id, ord) USING (ord)
),
recent AS (
  SELECT input.peer_type, input.peer_id, input.ord, COALESCE(MAX(s.story_id), 0)::int AS max_story_id
  FROM input
  LEFT JOIN stories s
    ON s.owner_peer_type = input.peer_type
   AND s.owner_peer_id = input.peer_id
   AND s.deleted = false
   AND s.expire_date > $3
   AND `+storyVisiblePredicate("$4")+`
  GROUP BY input.ord, input.peer_type, input.peer_id
)
SELECT recent.peer_type, recent.peer_id, recent.max_story_id, (h.viewer_user_id IS NOT NULL) AS hidden
FROM recent
LEFT JOIN story_hidden_peers h
  ON h.viewer_user_id = $4
 AND h.owner_peer_type = recent.peer_type
 AND h.owner_peer_id = recent.peer_id
ORDER BY recent.ord ASC`, peerTypes, peerIDs, int32(now), viewerUserID)
	if err != nil {
		return nil, fmt.Errorf("get story peer projections: %w", err)
	}
	defer rows.Close()
	out := make([]domain.PeerStoryProjection, 0, len(peers))
	for rows.Next() {
		var peerType string
		var item domain.PeerStoryProjection
		if err := rows.Scan(&peerType, &item.Peer.ID, &item.Recent.MaxID, &item.Hidden); err != nil {
			return nil, fmt.Errorf("scan story peer projection: %w", err)
		}
		item.Peer.Type = domain.PeerType(peerType)
		item.Recent.Peer = item.Peer
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scan story peer projections: %w", err)
	}
	return out, nil
}

func (s *StoryStore) ActiveStoryPeerExpirations(ctx context.Context, peers []domain.Peer, now int) (map[domain.Peer]int, error) {
	if len(peers) > domain.MaxStoryIDs {
		return nil, domain.ErrStoryIDInvalid
	}
	if len(peers) == 0 {
		return map[domain.Peer]int{}, nil
	}
	peerTypes := make([]string, 0, len(peers))
	peerIDs := make([]int64, 0, len(peers))
	for _, peer := range peers {
		if err := validatePGStoryPeer(peer); err != nil {
			return nil, err
		}
		peerTypes = append(peerTypes, string(peer.Type))
		peerIDs = append(peerIDs, peer.ID)
	}
	rows, err := s.db.Query(ctx, `
WITH input AS (
  SELECT p.peer_type, i.peer_id
  FROM unnest($1::text[]) WITH ORDINALITY AS p(peer_type, ord)
  JOIN unnest($2::bigint[]) WITH ORDINALITY AS i(peer_id, ord) USING (ord)
)
SELECT input.peer_type, input.peer_id, MAX(s.expire_date)::int
FROM input
JOIN stories s
  ON s.owner_peer_type = input.peer_type
 AND s.owner_peer_id = input.peer_id
 AND s.deleted = false
 AND s.expire_date > $3
GROUP BY input.peer_type, input.peer_id`, peerTypes, peerIDs, int32(now))
	if err != nil {
		return nil, fmt.Errorf("get active story peer expirations: %w", err)
	}
	defer rows.Close()
	out := make(map[domain.Peer]int, len(peers))
	for rows.Next() {
		var peerType string
		var peerID int64
		var expireAt int
		if err := rows.Scan(&peerType, &peerID, &expireAt); err != nil {
			return nil, fmt.Errorf("scan active story peer expiration: %w", err)
		}
		out[domain.Peer{Type: domain.PeerType(peerType), ID: peerID}] = expireAt
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scan active story peer expirations: %w", err)
	}
	return out, nil
}

func (s *StoryStore) ListHiddenStoryPeers(ctx context.Context, viewerUserID int64) ([]domain.Peer, error) {
	if viewerUserID == 0 {
		return nil, domain.ErrStoryPeerInvalid
	}
	rows, err := s.db.Query(ctx, `
SELECT owner_peer_type, owner_peer_id
FROM story_hidden_peers
WHERE viewer_user_id = $1
ORDER BY owner_peer_type, owner_peer_id`, viewerUserID)
	if err != nil {
		return nil, fmt.Errorf("list hidden story peers: %w", err)
	}
	defer rows.Close()
	out := make([]domain.Peer, 0)
	for rows.Next() {
		var peerType string
		var peerID int64
		if err := rows.Scan(&peerType, &peerID); err != nil {
			return nil, fmt.Errorf("scan hidden story peer: %w", err)
		}
		peer := domain.Peer{Type: domain.PeerType(peerType), ID: peerID}
		if err := validatePGStoryPeer(peer); err != nil {
			return nil, err
		}
		out = append(out, peer)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scan hidden story peers: %w", err)
	}
	return out, nil
}

func (s *StoryStore) MarkRead(ctx context.Context, viewerUserID int64, peer domain.Peer, maxID, date int) (domain.StoryReadResult, error) {
	if viewerUserID == 0 {
		return domain.StoryReadResult{}, domain.ErrStoryPeerInvalid
	}
	if err := validatePGStoryIdentity(peer, maxID); err != nil {
		return domain.StoryReadResult{}, err
	}
	var gotMax, gotDate int
	var advanced bool
	err := s.db.QueryRow(ctx, `
WITH existing AS (
  SELECT max_read_id
  FROM story_read_states
  WHERE viewer_user_id = $1
    AND owner_peer_type = $2
    AND owner_peer_id = $3
),
upsert AS (
  INSERT INTO story_read_states (viewer_user_id, owner_peer_type, owner_peer_id, max_read_id, date)
  VALUES ($1, $2, $3, $4, $5)
  ON CONFLICT (viewer_user_id, owner_peer_type, owner_peer_id) DO UPDATE SET
    max_read_id = GREATEST(story_read_states.max_read_id, EXCLUDED.max_read_id),
    date = CASE
      WHEN EXCLUDED.max_read_id > story_read_states.max_read_id THEN EXCLUDED.date
      ELSE story_read_states.date
    END,
    updated_at = CASE
      WHEN EXCLUDED.max_read_id > story_read_states.max_read_id THEN now()
      ELSE story_read_states.updated_at
    END
  RETURNING max_read_id, date
)
SELECT upsert.max_read_id, upsert.date, COALESCE((SELECT max_read_id FROM existing), 0) < $4
FROM upsert`, viewerUserID, string(peer.Type), peer.ID, int32(maxID), int32(date)).Scan(&gotMax, &gotDate, &advanced)
	if err != nil {
		return domain.StoryReadResult{}, fmt.Errorf("mark story read: %w", err)
	}
	return domain.StoryReadResult{ViewerID: viewerUserID, Peer: peer, MaxReadID: gotMax, Advanced: advanced, Date: gotDate}, nil
}

func (s *StoryStore) IncrementViews(ctx context.Context, viewerUserID int64, peer domain.Peer, ids []int, date int) (int, error) {
	if viewerUserID == 0 {
		return 0, domain.ErrStoryPeerInvalid
	}
	if err := validatePGStoryPeer(peer); err != nil {
		return 0, err
	}
	ids, err := normalizePGStoryIDsNonEmpty(ids)
	if err != nil {
		return 0, err
	}
	if peer.IsSelfUser(viewerUserID) {
		return 0, nil
	}
	var created int
	if err := s.db.QueryRow(ctx, `
WITH input AS (
  SELECT DISTINCT unnest($5::int[]) AS story_id
),
visible AS (
  SELECT s.story_id
  FROM stories s
  JOIN input i ON i.story_id = s.story_id
  WHERE s.owner_peer_type = $2
    AND s.owner_peer_id = $3
    AND s.deleted = false
    AND (s.expire_date > $4 OR s.pinned)
    AND `+storyVisiblePredicate("$1")+`
),
inserted AS (
  INSERT INTO story_views (owner_peer_type, owner_peer_id, story_id, viewer_user_id, date)
  SELECT $2, $3, visible.story_id, $1, $4
  FROM visible
  ON CONFLICT DO NOTHING
  RETURNING story_id
)
SELECT count(*)::int FROM inserted`, viewerUserID, string(peer.Type), peer.ID, int32(date), int32s(ids)).Scan(&created); err != nil {
		return 0, fmt.Errorf("increment story views: %w", err)
	}
	return created, nil
}

func (s *StoryStore) SetReaction(ctx context.Context, viewerUserID int64, peer domain.Peer, storyID int, reaction *domain.MessageReaction, date int) (domain.StoryReactionResult, error) {
	if viewerUserID == 0 {
		return domain.StoryReactionResult{}, domain.ErrStoryPeerInvalid
	}
	if err := validatePGStoryIdentity(peer, storyID); err != nil {
		return domain.StoryReactionResult{}, err
	}
	if peer.IsSelfUser(viewerUserID) {
		return domain.StoryReactionResult{}, domain.ErrStoryPeerInvalid
	}
	encodedReaction, err := encodeStoryReaction(reaction)
	if err != nil {
		return domain.StoryReactionResult{}, err
	}
	story, err := s.getVisibleStory(ctx, viewerUserID, peer, storyID)
	if err != nil {
		return domain.StoryReactionResult{}, err
	}
	if !story.Interactable(date) {
		return domain.StoryReactionResult{}, domain.ErrStoryNotFound
	}
	var changed bool
	resultDate := date
	err = withTx(ctx, s.db, "set story reaction", func(tx pgx.Tx) error {
		// Serialize reaction read-modify-write for this viewer/story pair: a
		// missing row cannot be locked with SELECT FOR UPDATE, and two
		// concurrent inserts must not both report Changed=true.
		lockKey := fmt.Sprintf("story_reaction:%s:%d:%d:%d", peer.Type, peer.ID, storyID, viewerUserID)
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1)::bigint)`, lockKey); err != nil {
			return fmt.Errorf("lock story reaction: %w", err)
		}
		var priorRaw string
		var priorDate, priorReactionDate int
		priorErr := tx.QueryRow(ctx, `
SELECT COALESCE(reaction::text, '{}')::text, date, reaction_date
FROM story_views
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND story_id = $3
  AND viewer_user_id = $4`, string(peer.Type), peer.ID, int32(storyID), viewerUserID).Scan(&priorRaw, &priorDate, &priorReactionDate)
		if priorErr != nil && !errors.Is(priorErr, pgx.ErrNoRows) {
			return fmt.Errorf("load prior story reaction: %w", priorErr)
		}
		priorExists := priorErr == nil
		prior, err := decodeStoryReaction(priorRaw)
		if err != nil {
			return fmt.Errorf("decode prior story reaction: %w", err)
		}
		changed = !samePGReaction(prior, reaction)
		if priorExists && !changed {
			resultDate = priorDate
			if reaction != nil && priorReactionDate > 0 {
				resultDate = priorReactionDate
			}
			return nil
		}
		if !priorExists && reaction == nil {
			// A no-op clear must not fabricate a story_views row or view event.
			changed = false
			resultDate = date
			return nil
		}
		reactionDate := 0
		if reaction != nil {
			reactionDate = date
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO story_views (owner_peer_type, owner_peer_id, story_id, viewer_user_id, date, reaction, reaction_date)
VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7)
ON CONFLICT (owner_peer_type, owner_peer_id, story_id, viewer_user_id) DO UPDATE SET
  reaction = EXCLUDED.reaction,
  reaction_date = EXCLUDED.reaction_date,
  updated_at = now()`, string(peer.Type), peer.ID, int32(storyID), viewerUserID, int32(date), encodedReaction, int32(reactionDate)); err != nil {
			return fmt.Errorf("set story reaction: %w", err)
		}
		return nil
	})
	if err != nil {
		return domain.StoryReactionResult{}, err
	}
	stories := []domain.Story{story}
	if err := s.populateStoryViewState(ctx, viewerUserID, stories); err != nil {
		return domain.StoryReactionResult{}, err
	}
	return domain.StoryReactionResult{
		ViewerID: viewerUserID,
		Peer:     peer,
		StoryID:  storyID,
		Reaction: clonePGReactionPtr(reaction),
		Story:    stories[0],
		Changed:  changed,
		Date:     resultDate,
	}, nil
}

func (s *StoryStore) ListStoryViews(ctx context.Context, req domain.StoryViewListRequest) (domain.StoryViewList, error) {
	if req.ViewerUserID == 0 {
		return domain.StoryViewList{}, domain.ErrStoryPeerInvalid
	}
	if err := validatePGStoryIdentity(req.Owner, req.StoryID); err != nil {
		return domain.StoryViewList{}, err
	}
	if err := domain.ValidateStoryInteractionOffset(req.Offset, false); err != nil {
		return domain.StoryViewList{}, err
	}
	if _, err := s.getOwnerStory(ctx, req.Owner, req.StoryID); err != nil {
		return domain.StoryViewList{}, err
	}
	viewsCount, reactionsCount, err := s.storyViewCounts(ctx, req.Owner, req.StoryID)
	if err != nil {
		return domain.StoryViewList{}, err
	}
	forwardsCount, err := s.storyForwardCount(ctx, req.Owner, req.StoryID, req.ViewerUserID)
	if err != nil {
		return domain.StoryViewList{}, err
	}
	limit := clampPGStoryInteractionLimit(req.Limit)
	cursor := parsePGStoryInteractionCursor(req.Offset)
	query := strings.ToLower(strings.TrimSpace(req.Query))
	querySet := query != ""
	queryLike := "%" + escapeLike(query) + "%"
	var count int
	if err := s.db.QueryRow(ctx, `
SELECT (count(*))::int
FROM story_views sv
JOIN users u ON u.id = sv.viewer_user_id
LEFT JOIN contacts c
  ON c.user_id = $4
 AND c.contact_user_id = sv.viewer_user_id
WHERE sv.owner_peer_type = $1
  AND sv.owner_peer_id = $2
  AND sv.story_id = $3
  AND (NOT $5::boolean OR c.contact_user_id IS NOT NULL)
  AND (
    NOT $6::boolean
    OR lower(COALESCE(NULLIF(c.contact_first_name, ''), u.first_name)) LIKE $7 ESCAPE '\'
    OR lower(COALESCE(c.contact_last_name, u.last_name)) LIKE $7 ESCAPE '\'
    OR lower(trim(COALESCE(NULLIF(c.contact_first_name, ''), u.first_name) || ' ' || COALESCE(c.contact_last_name, u.last_name))) LIKE $7 ESCAPE '\'
    OR lower(u.username) LIKE $7 ESCAPE '\'
    OR lower(c.contact_phone) LIKE $7 ESCAPE '\'
  )`, string(req.Owner.Type), req.Owner.ID, int32(req.StoryID), req.ViewerUserID, req.JustContacts, querySet, queryLike).Scan(&count); err != nil {
		return domain.StoryViewList{}, fmt.Errorf("count story views: %w", err)
	}
	rows, err := s.db.Query(ctx, `
SELECT
  sv.viewer_user_id,
  sv.date,
  sv.reaction_date,
  COALESCE(sv.reaction::text, '{}')::text,
  false,
  (
    $1 = 'user'
    AND EXISTS (
      SELECT 1
      FROM contact_blocks b
      WHERE b.owner_user_id = $2
        AND b.blocked_user_id = sv.viewer_user_id
        AND (b.until_date = 0 OR b.until_date > EXTRACT(EPOCH FROM now())::int)
    )
  )
FROM story_views sv
JOIN users u ON u.id = sv.viewer_user_id
LEFT JOIN contacts c
  ON c.user_id = $4
 AND c.contact_user_id = sv.viewer_user_id
WHERE sv.owner_peer_type = $1
  AND sv.owner_peer_id = $2
  AND sv.story_id = $3
  AND (NOT $5::boolean OR c.contact_user_id IS NOT NULL)
  AND (
    NOT $6::boolean
    OR lower(COALESCE(NULLIF(c.contact_first_name, ''), u.first_name)) LIKE $7 ESCAPE '\'
    OR lower(COALESCE(c.contact_last_name, u.last_name)) LIKE $7 ESCAPE '\'
    OR lower(trim(COALESCE(NULLIF(c.contact_first_name, ''), u.first_name) || ' ' || COALESCE(c.contact_last_name, u.last_name))) LIKE $7 ESCAPE '\'
    OR lower(u.username) LIKE $7 ESCAPE '\'
    OR lower(c.contact_phone) LIKE $7 ESCAPE '\'
  )
  AND (
    NOT $10::boolean
    OR (CASE WHEN $9::boolean THEN 1 WHEN $8::boolean AND sv.reaction <> '{}'::jsonb AND sv.reaction <> 'null'::jsonb THEN 0 WHEN $8::boolean THEN 1 ELSE 0 END) > $11
    OR (
      (CASE WHEN $9::boolean THEN 1 WHEN $8::boolean AND sv.reaction <> '{}'::jsonb AND sv.reaction <> 'null'::jsonb THEN 0 WHEN $8::boolean THEN 1 ELSE 0 END) = $11
      AND (
        (CASE WHEN $8::boolean AND sv.reaction <> '{}'::jsonb AND sv.reaction <> 'null'::jsonb AND sv.reaction_date > 0 THEN sv.reaction_date ELSE sv.date END) < $12
        OR (
          (CASE WHEN $8::boolean AND sv.reaction <> '{}'::jsonb AND sv.reaction <> 'null'::jsonb AND sv.reaction_date > 0 THEN sv.reaction_date ELSE sv.date END) = $12
          AND sv.viewer_user_id < $13
        )
      )
    )
  )
ORDER BY
  (CASE WHEN $9::boolean THEN 1 WHEN $8::boolean AND sv.reaction <> '{}'::jsonb AND sv.reaction <> 'null'::jsonb THEN 0 WHEN $8::boolean THEN 1 ELSE 0 END) ASC,
  (CASE WHEN $8::boolean AND sv.reaction <> '{}'::jsonb AND sv.reaction <> 'null'::jsonb AND sv.reaction_date > 0 THEN sv.reaction_date ELSE sv.date END) DESC,
  sv.viewer_user_id DESC
LIMIT $14`, string(req.Owner.Type), req.Owner.ID, int32(req.StoryID), req.ViewerUserID, req.JustContacts, querySet, queryLike, req.ReactionsFirst, req.ForwardsFirst, cursor.set, int32(cursor.group), int32(cursor.date), cursor.viewerID, int32(limit+1))
	if err != nil {
		return domain.StoryViewList{}, fmt.Errorf("list story views: %w", err)
	}
	views, err := scanPGStoryViews(rows, req.Owner, req.StoryID)
	if err != nil {
		return domain.StoryViewList{}, err
	}
	if !querySet && !req.JustContacts {
		reposts, err := s.listStoryRepostViews(ctx, req, limit+1, cursor)
		if err != nil {
			return domain.StoryViewList{}, err
		}
		views = append(views, reposts...)
	}
	sortPGStoryViewsForList(views, req.ReactionsFirst, req.ForwardsFirst)
	nextOffset := ""
	if len(views) > limit {
		views = views[:limit]
		nextOffset = formatPGStoryInteractionCursor(views[len(views)-1], req.ReactionsFirst, req.ForwardsFirst)
	}
	if !querySet && !req.JustContacts {
		count += forwardsCount
	}
	return domain.StoryViewList{
		Count:          count,
		ViewsCount:     viewsCount,
		ForwardsCount:  forwardsCount,
		ReactionsCount: reactionsCount,
		Views:          views,
		NextOffset:     nextOffset,
	}, nil
}

func (s *StoryStore) ListStoryReactions(ctx context.Context, req domain.StoryReactionListRequest) (domain.StoryReactionList, error) {
	if req.ViewerUserID == 0 {
		return domain.StoryReactionList{}, domain.ErrStoryPeerInvalid
	}
	if err := validatePGStoryIdentity(req.Owner, req.StoryID); err != nil {
		return domain.StoryReactionList{}, err
	}
	if err := domain.ValidateStoryReactionInteractionOffset(req.Offset, req.ForwardsFirst); err != nil {
		return domain.StoryReactionList{}, err
	}
	if _, err := s.getOwnerStory(ctx, req.Owner, req.StoryID); err != nil {
		return domain.StoryReactionList{}, err
	}
	filterSet := req.Reaction != nil
	reactionFilter, err := encodeStoryReaction(req.Reaction)
	if err != nil {
		return domain.StoryReactionList{}, err
	}
	var count int
	if err := s.db.QueryRow(ctx, `
SELECT (count(*))::int
FROM story_views
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND story_id = $3
  AND reaction <> '{}'::jsonb
  AND reaction <> 'null'::jsonb
  AND (NOT $4::boolean OR reaction = $5::jsonb)`,
		string(req.Owner.Type), req.Owner.ID, int32(req.StoryID), filterSet, reactionFilter).Scan(&count); err != nil {
		return domain.StoryReactionList{}, fmt.Errorf("count story reactions: %w", err)
	}
	if !filterSet {
		forwardsCount, err := s.storyForwardCount(ctx, req.Owner, req.StoryID, req.ViewerUserID)
		if err != nil {
			return domain.StoryReactionList{}, err
		}
		count += forwardsCount
	}
	limit := clampPGStoryInteractionLimit(req.Limit)
	cursor := parsePGStoryInteractionCursor(req.Offset)
	reactionGroup := pgStoryViewSortGroup(domain.StoryView{Reaction: &domain.MessageReaction{}}, false, req.ForwardsFirst)
	args := []any{string(req.Owner.Type), req.Owner.ID, int32(req.StoryID), filterSet, reactionFilter, int32(limit + 1)}
	cursorClause := ""
	if cursor.set {
		args = append(args, int32(reactionGroup), int32(cursor.group), int32(cursor.date), cursor.viewerID)
		cursorClause = `
  AND (
    $7::int > $8::int
    OR (
      $7::int = $8::int
      AND (
        (CASE WHEN reaction_date > 0 THEN reaction_date ELSE date END) < $9::int
        OR ((CASE WHEN reaction_date > 0 THEN reaction_date ELSE date END) = $9::int AND viewer_user_id < $10::bigint)
      )
    )
  )`
	}
	rows, err := s.db.Query(ctx, `
SELECT viewer_user_id, date, reaction_date, COALESCE(reaction::text, '{}')::text, false, false
FROM story_views
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND story_id = $3
  AND reaction <> '{}'::jsonb
  AND reaction <> 'null'::jsonb
  AND (NOT $4::boolean OR reaction = $5::jsonb)
`+cursorClause+`
ORDER BY (CASE WHEN reaction_date > 0 THEN reaction_date ELSE date END) DESC, viewer_user_id DESC
LIMIT $6`, args...)
	if err != nil {
		return domain.StoryReactionList{}, fmt.Errorf("list story reactions: %w", err)
	}
	reactions, err := scanPGStoryViews(rows, req.Owner, req.StoryID)
	if err != nil {
		return domain.StoryReactionList{}, err
	}
	for i := range reactions {
		if reactions[i].Reaction != nil {
			reactions[i].Date = reactions[i].ReactionEventDate()
		}
	}
	if !filterSet {
		reposts, err := s.listStoryRepostViews(ctx, domain.StoryViewListRequest{
			ViewerUserID:  req.ViewerUserID,
			Owner:         req.Owner,
			StoryID:       req.StoryID,
			ForwardsFirst: req.ForwardsFirst,
		}, limit+1, cursor)
		if err != nil {
			return domain.StoryReactionList{}, err
		}
		reactions = append(reactions, reposts...)
	}
	sortPGStoryViewsForList(reactions, false, req.ForwardsFirst)
	nextOffset := ""
	if len(reactions) > limit {
		reactions = reactions[:limit]
		nextOffset = formatPGStoryInteractionCursor(reactions[len(reactions)-1], false, req.ForwardsFirst)
	}
	return domain.StoryReactionList{Count: count, Reactions: reactions, NextOffset: nextOffset}, nil
}

func (s *StoryStore) ListStoryPublicForwards(ctx context.Context, req domain.StoryPublicForwardListRequest) (domain.StoryPublicForwardList, error) {
	if req.ViewerUserID == 0 {
		return domain.StoryPublicForwardList{}, domain.ErrStoryPeerInvalid
	}
	if err := validatePGStoryIdentity(req.Owner, req.StoryID); err != nil {
		return domain.StoryPublicForwardList{}, err
	}
	if err := domain.ValidateStoryInteractionOffset(req.Offset, false); err != nil {
		return domain.StoryPublicForwardList{}, err
	}
	if _, err := s.getOwnerStory(ctx, req.Owner, req.StoryID); err != nil {
		return domain.StoryPublicForwardList{}, err
	}
	count, err := s.storyForwardCount(ctx, req.Owner, req.StoryID, req.ViewerUserID)
	if err != nil {
		return domain.StoryPublicForwardList{}, err
	}
	limit := clampPGStoryInteractionLimit(req.Limit)
	cursor := parsePGStoryInteractionCursor(req.Offset)
	reposts, err := s.listStoryRepostViews(ctx, domain.StoryViewListRequest{
		ViewerUserID:  req.ViewerUserID,
		Owner:         req.Owner,
		StoryID:       req.StoryID,
		Offset:        req.Offset,
		Limit:         req.Limit,
		ForwardsFirst: true,
	}, limit+1, cursor)
	if err != nil {
		return domain.StoryPublicForwardList{}, err
	}
	sortPGStoryViewsForList(reposts, false, true)
	nextOffset := ""
	if len(reposts) > limit {
		reposts = reposts[:limit]
		nextOffset = formatPGStoryInteractionCursor(reposts[len(reposts)-1], false, true)
	}
	return domain.StoryPublicForwardList{Count: count, Forwards: reposts, NextOffset: nextOffset}, nil
}

func (s *StoryStore) ListStoryViewerIDs(ctx context.Context, owner domain.Peer, storyID, limit int) ([]int64, error) {
	if err := validatePGStoryIdentity(owner, storyID); err != nil {
		return nil, err
	}
	var exists bool
	if err := s.db.QueryRow(ctx, `
SELECT EXISTS (
  SELECT 1
  FROM stories
  WHERE owner_peer_type = $1
    AND owner_peer_id = $2
    AND story_id = $3
)`, string(owner.Type), owner.ID, int32(storyID)).Scan(&exists); err != nil {
		return nil, fmt.Errorf("check story for viewer ids: %w", err)
	}
	if !exists {
		return nil, domain.ErrStoryNotFound
	}
	limit = clampPGStoryPrivacyFanoutLimit(limit)
	rows, err := s.db.Query(ctx, `
SELECT viewer_user_id
FROM (
  SELECT viewer_user_id
  FROM story_views
  WHERE owner_peer_type = $1
    AND owner_peer_id = $2
    AND story_id = $3
  UNION
  SELECT viewer_user_id
  FROM story_exposures
  WHERE owner_peer_type = $1
    AND owner_peer_id = $2
    AND story_id = $3
) viewers
WHERE viewer_user_id <> 0
ORDER BY viewer_user_id ASC
LIMIT $4`, string(owner.Type), owner.ID, int32(storyID), int32(limit))
	if err != nil {
		return nil, fmt.Errorf("list story viewer ids: %w", err)
	}
	defer rows.Close()
	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan story viewer id: %w", err)
		}
		if id != 0 {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate story viewer ids: %w", err)
	}
	return ids, nil
}

func (s *StoryStore) recordStoryExposures(ctx context.Context, viewerUserID int64, stories []domain.Story) error {
	if viewerUserID == 0 || len(stories) == 0 {
		return nil
	}
	peerTypes := make([]string, 0, len(stories))
	peerIDs := make([]int64, 0, len(stories))
	storyIDs := make([]int32, 0, len(stories))
	dates := make([]int32, 0, len(stories))
	type exposureKey struct {
		peerType domain.PeerType
		peerID   int64
		storyID  int
	}
	seen := make(map[exposureKey]struct{}, len(stories))
	for _, story := range stories {
		if story.ID <= 0 || story.Owner.ID == 0 {
			continue
		}
		if story.Owner.Type == domain.PeerTypeUser && story.Owner.ID == viewerUserID {
			continue
		}
		key := exposureKey{peerType: story.Owner.Type, peerID: story.Owner.ID, storyID: story.ID}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		peerTypes = append(peerTypes, string(story.Owner.Type))
		peerIDs = append(peerIDs, story.Owner.ID)
		storyIDs = append(storyIDs, int32(story.ID))
		dates = append(dates, int32(story.Date))
	}
	if len(storyIDs) == 0 {
		return nil
	}
	if _, err := s.db.Exec(ctx, `
INSERT INTO story_exposures (owner_peer_type, owner_peer_id, story_id, viewer_user_id, date)
SELECT t.owner_peer_type, t.owner_peer_id, t.story_id, $1, t.date
FROM unnest($2::text[], $3::bigint[], $4::int[], $5::int[]) AS t(owner_peer_type, owner_peer_id, story_id, date)
ON CONFLICT (owner_peer_type, owner_peer_id, story_id, viewer_user_id) DO UPDATE SET
  date = GREATEST(story_exposures.date, EXCLUDED.date),
  updated_at = now()`, viewerUserID, peerTypes, peerIDs, storyIDs, dates); err != nil {
		return fmt.Errorf("record story exposures: %w", err)
	}
	return nil
}

func (s *StoryStore) EditStory(ctx context.Context, req domain.StoryEditRequest) (domain.StoryEditResult, error) {
	if err := validatePGStoryIdentity(req.Owner, req.ID); err != nil {
		return domain.StoryEditResult{}, err
	}
	current, err := s.getOwnerStory(ctx, req.Owner, req.ID)
	if err != nil {
		return domain.StoryEditResult{}, err
	}
	updated := clonePGStory(current)
	if req.UpdateMedia {
		updated.Media = req.Media
	}
	if req.UpdateCaption {
		updated.Caption = req.Caption
		updated.Entities = append([]domain.MessageEntity(nil), req.Entities...)
	}
	if req.UpdatePrivacy {
		updated.Public = req.Public
		updated.CloseFriends = req.CloseFriends
		updated.Contacts = req.Contacts
		updated.SelectedContacts = req.SelectedContacts
		updated.PrivacyRules = clonePGPrivacyRules(req.PrivacyRules)
		updated.AllowUserIDs = append([]int64(nil), req.AllowUserIDs...)
		updated.DisallowUserIDs = append([]int64(nil), req.DisallowUserIDs...)
	}
	if req.UpdateMediaAreas {
		updated.MediaAreas = clonePGStoryMediaAreas(req.MediaAreas)
	}
	if req.UpdateMusic {
		if req.Music == nil {
			updated.Music = nil
		} else {
			doc := clonePGDocument(*req.Music)
			updated.Music = &doc
		}
	}
	if reflect.DeepEqual(current, updated) {
		return domain.StoryEditResult{}, domain.ErrStoryNotModified
	}
	updated.Edited = true
	entities, err := encodeMessageEntities(updated.Entities)
	if err != nil {
		return domain.StoryEditResult{}, fmt.Errorf("encode story entities: %w", err)
	}
	media, err := encodeMessageMedia(updated.Media)
	if err != nil {
		return domain.StoryEditResult{}, fmt.Errorf("encode story media: %w", err)
	}
	mediaAreas, err := encodeStoryMediaAreas(updated.MediaAreas)
	if err != nil {
		return domain.StoryEditResult{}, fmt.Errorf("encode story media areas: %w", err)
	}
	music, err := encodeStoryMusic(updated.Music)
	if err != nil {
		return domain.StoryEditResult{}, fmt.Errorf("encode story music: %w", err)
	}
	privacyRules, err := encodePrivacyRules(updated.PrivacyRules)
	if err != nil {
		return domain.StoryEditResult{}, fmt.Errorf("encode story privacy rules: %w", err)
	}
	row := s.db.QueryRow(ctx, `
UPDATE stories
SET public = $4,
    close_friends = $5,
    contacts = $6,
    selected_contacts = $7,
    edited = true,
    privacy_rules = $8::jsonb,
    allow_user_ids = $9::bigint[],
    disallow_user_ids = $10::bigint[],
    caption = $11,
    entities = $12::jsonb,
    media = $13::jsonb,
    media_areas = $14::jsonb,
    music = $15::jsonb,
    updated_at = now()
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND story_id = $3
  AND deleted = false
RETURNING `+storyReturningColumns,
		string(req.Owner.Type), req.Owner.ID, int32(req.ID),
		updated.Public, updated.CloseFriends, updated.Contacts, updated.SelectedContacts,
		privacyRules, nonNullInt64s(updated.AllowUserIDs), nonNullInt64s(updated.DisallowUserIDs),
		updated.Caption, entities, media, mediaAreas, music)
	out, err := scanPGStory(row, req.Owner.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.StoryEditResult{}, domain.ErrStoryNotFound
	}
	if err != nil {
		return domain.StoryEditResult{}, fmt.Errorf("edit story: %w", err)
	}
	return domain.StoryEditResult{Story: out, Previous: clonePGStory(current)}, nil
}

func (s *StoryStore) DeleteStories(ctx context.Context, peer domain.Peer, ids []int, date int) (domain.StoryMutationResult, error) {
	_ = date
	if err := validatePGStoryPeer(peer); err != nil {
		return domain.StoryMutationResult{}, err
	}
	ids, err := normalizePGStoryIDsNonEmpty(ids)
	if err != nil {
		return domain.StoryMutationResult{}, err
	}
	beforeRows, err := s.db.Query(ctx, `
SELECT `+storySelectColumns+`
FROM stories s
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND story_id = ANY($3::int[])
  AND deleted = false`, string(peer.Type), peer.ID, int32s(ids))
	if err != nil {
		return domain.StoryMutationResult{}, fmt.Errorf("load stories before delete: %w", err)
	}
	before, err := scanPGStories(beforeRows, peer.ID)
	if err != nil {
		return domain.StoryMutationResult{}, err
	}
	rows, err := s.db.Query(ctx, `
UPDATE stories
SET deleted = true,
    pinned = false,
    pinned_to_top_order = 0,
    updated_at = now()
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND story_id = ANY($3::int[])
  AND deleted = false
RETURNING `+storyReturningColumns, string(peer.Type), peer.ID, int32s(ids))
	if err != nil {
		return domain.StoryMutationResult{}, fmt.Errorf("delete stories: %w", err)
	}
	stories, err := scanPGStories(rows, peer.ID)
	if err != nil {
		return domain.StoryMutationResult{}, err
	}
	previousByID := make(map[int]domain.Story, len(before))
	for _, story := range before {
		previousByID[story.ID] = story
	}
	previous := make([]domain.Story, 0, len(stories))
	for _, story := range stories {
		if prev, ok := previousByID[story.ID]; ok {
			previous = append(previous, prev)
		}
	}
	return domain.StoryMutationResult{Peer: peer, IDs: append([]int(nil), ids...), Stories: stories, Previous: previous}, nil
}

func (s *StoryStore) TogglePinned(ctx context.Context, peer domain.Peer, ids []int, pinned bool, date int) (domain.StoryMutationResult, error) {
	_ = date
	if err := validatePGStoryPeer(peer); err != nil {
		return domain.StoryMutationResult{}, err
	}
	ids, err := normalizePGStoryIDs(ids)
	if err != nil {
		return domain.StoryMutationResult{}, err
	}
	beforeRows, err := s.db.Query(ctx, `
SELECT `+storySelectColumns+`
FROM stories s
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND story_id = ANY($3::int[])
  AND deleted = false
  AND pinned <> $4`, string(peer.Type), peer.ID, int32s(ids), pinned)
	if err != nil {
		return domain.StoryMutationResult{}, fmt.Errorf("load stories before toggle pinned: %w", err)
	}
	before, err := scanPGStories(beforeRows, peer.ID)
	if err != nil {
		return domain.StoryMutationResult{}, err
	}
	rows, err := s.db.Query(ctx, `
UPDATE stories
SET pinned = $4,
    pinned_to_top_order = CASE WHEN $4::boolean THEN pinned_to_top_order ELSE 0 END,
    updated_at = now()
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND story_id = ANY($3::int[])
  AND deleted = false
  AND pinned <> $4
RETURNING `+storyReturningColumns, string(peer.Type), peer.ID, int32s(ids), pinned)
	if err != nil {
		return domain.StoryMutationResult{}, fmt.Errorf("toggle story pinned: %w", err)
	}
	stories, err := scanPGStories(rows, peer.ID)
	if err != nil {
		return domain.StoryMutationResult{}, err
	}
	previousByID := make(map[int]domain.Story, len(before))
	for _, story := range before {
		previousByID[story.ID] = story
	}
	previous := make([]domain.Story, 0, len(stories))
	for _, story := range stories {
		if prev, ok := previousByID[story.ID]; ok {
			previous = append(previous, prev)
		}
	}
	return domain.StoryMutationResult{Peer: peer, IDs: append([]int(nil), ids...), Stories: stories, Previous: previous}, nil
}

func (s *StoryStore) TogglePinnedToTop(ctx context.Context, peer domain.Peer, ids []int) error {
	if err := validatePGStoryPeer(peer); err != nil {
		return err
	}
	ids, err := normalizePGStoryPinnedToTopIDs(ids)
	if err != nil {
		return err
	}
	return withTx(ctx, s.db, "toggle story pinned to top", func(tx pgx.Tx) error {
		if len(ids) > 0 {
			var found int
			if err := tx.QueryRow(ctx, `
SELECT count(*)::int
FROM stories
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND story_id = ANY($3::int[])
  AND deleted = false
  AND pinned = true`, string(peer.Type), peer.ID, int32s(ids)).Scan(&found); err != nil {
				return fmt.Errorf("count pinned-to-top candidates: %w", err)
			}
			if found != len(ids) {
				return domain.ErrStoryIDInvalid
			}
		}
		if _, err := tx.Exec(ctx, `
UPDATE stories
SET pinned_to_top_order = 0,
    updated_at = now()
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND pinned_to_top_order <> 0`, string(peer.Type), peer.ID); err != nil {
			return fmt.Errorf("clear pinned-to-top order: %w", err)
		}
		for i, id := range ids {
			tag, err := tx.Exec(ctx, `
UPDATE stories
SET pinned_to_top_order = $4,
    updated_at = now()
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND story_id = $3
  AND deleted = false
  AND pinned = true`, string(peer.Type), peer.ID, int32(id), int32(i+1))
			if err != nil {
				return fmt.Errorf("set pinned-to-top order: %w", err)
			}
			if tag.RowsAffected() != 1 {
				return domain.ErrStoryIDInvalid
			}
		}
		return nil
	})
}

func (s *StoryStore) SetPeerHidden(ctx context.Context, viewerUserID int64, peer domain.Peer, hidden bool) error {
	if viewerUserID == 0 {
		return domain.ErrStoryPeerInvalid
	}
	if err := validatePGStoryPeer(peer); err != nil {
		return err
	}
	if hidden {
		_, err := s.db.Exec(ctx, `
INSERT INTO story_hidden_peers (viewer_user_id, owner_peer_type, owner_peer_id)
VALUES ($1, $2, $3)
ON CONFLICT (viewer_user_id, owner_peer_type, owner_peer_id) DO UPDATE SET updated_at = now()`,
			viewerUserID, string(peer.Type), peer.ID)
		if err != nil {
			return fmt.Errorf("set story peer hidden: %w", err)
		}
		return nil
	}
	if _, err := s.db.Exec(ctx, `
DELETE FROM story_hidden_peers
WHERE viewer_user_id = $1
  AND owner_peer_type = $2
  AND owner_peer_id = $3`, viewerUserID, string(peer.Type), peer.ID); err != nil {
		return fmt.Errorf("clear story peer hidden: %w", err)
	}
	return nil
}

func (s *StoryStore) SetAllStoriesHidden(ctx context.Context, viewerUserID int64, hidden bool, now int) error {
	if viewerUserID == 0 {
		return domain.ErrStoryPeerInvalid
	}
	if !hidden {
		if _, err := s.db.Exec(ctx, `
DELETE FROM story_hidden_peers
WHERE viewer_user_id = $1`, viewerUserID); err != nil {
			return fmt.Errorf("clear all hidden story peers: %w", err)
		}
		return nil
	}
	if _, err := s.db.Exec(ctx, `
INSERT INTO story_hidden_peers (viewer_user_id, owner_peer_type, owner_peer_id)
SELECT $1, s.owner_peer_type, s.owner_peer_id
FROM stories s
WHERE s.deleted = false
  AND s.expire_date > $2
  AND `+storyVisiblePredicate("$1")+`
GROUP BY s.owner_peer_type, s.owner_peer_id
ON CONFLICT (viewer_user_id, owner_peer_type, owner_peer_id) DO UPDATE SET updated_at = now()`,
		viewerUserID, int32(now)); err != nil {
		return fmt.Errorf("hide all active story peers: %w", err)
	}
	return nil
}

func (s *StoryStore) ListStoryAlbums(ctx context.Context, viewerUserID int64, owner domain.Peer) ([]domain.StoryAlbum, error) {
	return s.ListStoryAlbumsAt(ctx, viewerUserID, owner, int(time.Now().Unix()))
}

func (s *StoryStore) ListStoryAlbumsAt(ctx context.Context, viewerUserID int64, owner domain.Peer, now int) ([]domain.StoryAlbum, error) {
	if err := validatePGStoryPeer(owner); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `
SELECT owner_peer_type, owner_peer_id, album_id, title, sort_order, story_ids
FROM story_albums
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
ORDER BY sort_order ASC, album_id ASC`, string(owner.Type), owner.ID)
	if err != nil {
		return nil, fmt.Errorf("list story albums: %w", err)
	}
	albums, err := scanPGStoryAlbums(rows)
	if err != nil {
		return nil, err
	}
	if err := s.populatePGStoryAlbumIconsForViewer(ctx, viewerUserID, albums, now); err != nil {
		return nil, err
	}
	return albums, nil
}

func (s *StoryStore) GetStoryAlbumStories(ctx context.Context, viewerUserID int64, owner domain.Peer, albumID, offset, limit, now int) (domain.StoryList, error) {
	if err := validatePGStoryIdentity(owner, albumID); err != nil {
		return domain.StoryList{}, err
	}
	if limit <= 0 || limit > domain.MaxStoryListLimit {
		limit = domain.MaxStoryListLimit
	}
	if offset < 0 {
		offset = 0
	}
	album, err := s.getPGStoryAlbumAt(ctx, owner, albumID, now)
	if err != nil {
		return domain.StoryList{}, err
	}
	if len(album.StoryIDs) == 0 {
		return domain.StoryList{}, nil
	}
	rows, err := s.db.Query(ctx, `
SELECT `+storySelectColumns+`
FROM stories s
JOIN unnest($3::int[]) WITH ORDINALITY AS a(story_id, ord) ON a.story_id = s.story_id
WHERE s.owner_peer_type = $1
  AND s.owner_peer_id = $2
  AND s.deleted = false
  AND s.expire_date > $5
  AND `+storyVisiblePredicate("$4")+`
ORDER BY a.ord ASC`, string(owner.Type), owner.ID, int32s(album.StoryIDs), viewerUserID, int32(now))
	if err != nil {
		return domain.StoryList{}, fmt.Errorf("get story album stories: %w", err)
	}
	stories, err := scanPGStories(rows, viewerUserID)
	if err != nil {
		return domain.StoryList{}, err
	}
	total := len(stories)
	if offset >= total {
		stories = nil
	} else {
		stories = stories[offset:]
	}
	if len(stories) > limit {
		stories = stories[:limit]
	}
	if len(stories) > 0 {
		if err := s.populateStoryViewState(ctx, viewerUserID, stories); err != nil {
			return domain.StoryList{}, err
		}
		if err := s.recordStoryExposures(ctx, viewerUserID, stories); err != nil {
			return domain.StoryList{}, err
		}
	}
	return domain.StoryList{Count: total, Stories: stories}, nil
}

func (s *StoryStore) CreateStoryAlbum(ctx context.Context, req domain.StoryAlbumCreateRequest) (domain.StoryAlbum, error) {
	if err := validatePGStoryPeer(req.Owner); err != nil {
		return domain.StoryAlbum{}, err
	}
	if len(req.Stories) > domain.MaxStoryIDs {
		return domain.StoryAlbum{}, domain.ErrStoryIDInvalid
	}
	now := req.Now
	if now <= 0 {
		now = int(time.Now().Unix())
	}
	var albumID int
	err := withTx(ctx, s.db, "create story album", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
			"story-albums:"+string(req.Owner.Type)+":"+strconv.FormatInt(req.Owner.ID, 10)); err != nil {
			return fmt.Errorf("lock story album allocation: %w", err)
		}
		var nextID, nextOrder, count int
		if err := tx.QueryRow(ctx, `
SELECT COALESCE(MAX(album_id), 0) + 1, COALESCE(MAX(sort_order), 0) + 1, COUNT(*)::int
FROM story_albums
WHERE owner_peer_type = $1
  AND owner_peer_id = $2`, string(req.Owner.Type), req.Owner.ID).Scan(&nextID, &nextOrder, &count); err != nil {
			return fmt.Errorf("allocate story album id: %w", err)
		}
		if count >= domain.MaxStoryAlbums || nextID <= 0 || nextID > domain.MaxStoryID {
			return domain.ErrStoryIDInvalid
		}
		if err := validatePGAlbumStoryIDsTx(ctx, tx, req.Owner, req.Stories, true, now); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `
INSERT INTO story_albums (owner_peer_type, owner_peer_id, album_id, title, sort_order, story_ids)
VALUES ($1, $2, $3, $4, $5, $6::int[])
RETURNING album_id`, string(req.Owner.Type), req.Owner.ID, int32(nextID), req.Title, int32(nextOrder), nonNullInt32s(req.Stories)).Scan(&nextID); err != nil {
			return fmt.Errorf("insert story album: %w", err)
		}
		if len(req.Stories) > 0 {
			if _, err := tx.Exec(ctx, `
UPDATE stories
SET album_ids = (SELECT ARRAY(SELECT DISTINCT unnest(album_ids || $4::int[]) ORDER BY 1)),
    updated_at = now()
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND story_id = ANY($3::int[])
  AND deleted = false`, string(req.Owner.Type), req.Owner.ID, int32s(req.Stories), int32s([]int{nextID})); err != nil {
				return fmt.Errorf("project story album membership: %w", err)
			}
		}
		albumID = nextID
		return nil
	})
	if err != nil {
		return domain.StoryAlbum{}, err
	}
	return s.getPGStoryAlbumAt(ctx, req.Owner, albumID, now)
}

func (s *StoryStore) UpdateStoryAlbum(ctx context.Context, req domain.StoryAlbumUpdateRequest) (domain.StoryAlbum, error) {
	if err := validatePGStoryIdentity(req.Owner, req.ID); err != nil {
		return domain.StoryAlbum{}, err
	}
	now := req.Now
	if now <= 0 {
		now = int(time.Now().Unix())
	}
	err := withTx(ctx, s.db, "update story album", func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx, `
SELECT owner_peer_type, owner_peer_id, album_id, title, sort_order, story_ids
FROM story_albums
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND album_id = $3
FOR UPDATE`, string(req.Owner.Type), req.Owner.ID, int32(req.ID))
		album, err := scanPGStoryAlbum(row)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrStoryAlbumNotFound
		}
		if err != nil {
			return fmt.Errorf("load story album for update: %w", err)
		}
		updated := clonePGStoryAlbum(album)
		if req.UpdateTitle {
			updated.Title = req.Title
		}
		removed := make([]int, 0)
		if len(req.DeleteStories) > 0 {
			remove := make(map[int]struct{}, len(req.DeleteStories))
			for _, storyID := range req.DeleteStories {
				remove[storyID] = struct{}{}
			}
			kept := updated.StoryIDs[:0]
			for _, storyID := range updated.StoryIDs {
				if _, drop := remove[storyID]; drop {
					removed = append(removed, storyID)
					continue
				}
				kept = append(kept, storyID)
			}
			updated.StoryIDs = kept
		}
		if len(req.AddStories) > 0 {
			if err := validatePGAlbumStoryIDsTx(ctx, tx, req.Owner, req.AddStories, false, now); err != nil {
				return err
			}
			for _, storyID := range req.AddStories {
				if !pgIntSliceContains(updated.StoryIDs, storyID) {
					if len(updated.StoryIDs) >= domain.MaxStoryIDs {
						return domain.ErrStoryIDInvalid
					}
					updated.StoryIDs = append(updated.StoryIDs, storyID)
				}
			}
		}
		if req.UpdateOrder {
			if len(req.Order) != len(updated.StoryIDs) {
				return domain.ErrStoryIDInvalid
			}
			present := make(map[int]struct{}, len(updated.StoryIDs))
			for _, storyID := range updated.StoryIDs {
				present[storyID] = struct{}{}
			}
			seen := make(map[int]struct{}, len(req.Order))
			for _, storyID := range req.Order {
				if _, ok := present[storyID]; !ok {
					return domain.ErrStoryIDInvalid
				}
				if _, ok := seen[storyID]; ok {
					return domain.ErrStoryIDInvalid
				}
				seen[storyID] = struct{}{}
			}
			updated.StoryIDs = append([]int(nil), req.Order...)
		}
		if _, err := tx.Exec(ctx, `
UPDATE story_albums
SET title = $4,
    story_ids = $5::int[],
    updated_at = now()
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND album_id = $3`, string(req.Owner.Type), req.Owner.ID, int32(req.ID), updated.Title, nonNullInt32s(updated.StoryIDs)); err != nil {
			return fmt.Errorf("update story album: %w", err)
		}
		if len(removed) > 0 {
			if _, err := tx.Exec(ctx, `
UPDATE stories
SET album_ids = array_remove(album_ids, $4),
    updated_at = now()
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND story_id = ANY($3::int[])`, string(req.Owner.Type), req.Owner.ID, int32s(removed), int32(req.ID)); err != nil {
				return fmt.Errorf("remove story album membership: %w", err)
			}
		}
		if len(req.AddStories) > 0 {
			if _, err := tx.Exec(ctx, `
UPDATE stories
SET album_ids = (SELECT ARRAY(SELECT DISTINCT unnest(album_ids || $4::int[]) ORDER BY 1)),
    updated_at = now()
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND story_id = ANY($3::int[])
  AND deleted = false`, string(req.Owner.Type), req.Owner.ID, int32s(req.AddStories), int32s([]int{req.ID})); err != nil {
				return fmt.Errorf("add story album membership: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return domain.StoryAlbum{}, err
	}
	return s.getPGStoryAlbumAt(ctx, req.Owner, req.ID, now)
}

func (s *StoryStore) ReorderStoryAlbums(ctx context.Context, owner domain.Peer, order []int) error {
	if err := validatePGStoryPeer(owner); err != nil {
		return err
	}
	return withTx(ctx, s.db, "reorder story albums", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
SELECT album_id
FROM story_albums
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
ORDER BY sort_order ASC, album_id ASC
FOR UPDATE`, string(owner.Type), owner.ID)
		if err != nil {
			return fmt.Errorf("load story albums for reorder: %w", err)
		}
		existing := make([]int, 0)
		for rows.Next() {
			var id int32
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return fmt.Errorf("scan story album id: %w", err)
			}
			existing = append(existing, int(id))
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return fmt.Errorf("iterate story album ids: %w", err)
		}
		rows.Close()
		existingSet := make(map[int]struct{}, len(existing))
		for _, id := range existing {
			existingSet[id] = struct{}{}
		}
		used := make(map[int]struct{}, len(order))
		reordered := make([]int, 0, len(existing))
		for _, id := range order {
			if id <= 0 || id > domain.MaxStoryID {
				return domain.ErrStoryIDInvalid
			}
			if _, ok := existingSet[id]; !ok {
				return domain.ErrStoryAlbumNotFound
			}
			if _, duplicate := used[id]; duplicate {
				return domain.ErrStoryIDInvalid
			}
			used[id] = struct{}{}
			reordered = append(reordered, id)
		}
		for _, id := range existing {
			if _, ok := used[id]; ok {
				continue
			}
			reordered = append(reordered, id)
		}
		for i, id := range reordered {
			if _, err := tx.Exec(ctx, `
UPDATE story_albums
SET sort_order = $4,
    updated_at = now()
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND album_id = $3`, string(owner.Type), owner.ID, int32(id), int32(i+1)); err != nil {
				return fmt.Errorf("reorder story album: %w", err)
			}
		}
		return nil
	})
}

func (s *StoryStore) DeleteStoryAlbum(ctx context.Context, owner domain.Peer, albumID int) error {
	if err := validatePGStoryIdentity(owner, albumID); err != nil {
		return err
	}
	return withTx(ctx, s.db, "delete story album", func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
DELETE FROM story_albums
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND album_id = $3`, string(owner.Type), owner.ID, int32(albumID))
		if err != nil {
			return fmt.Errorf("delete story album: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrStoryAlbumNotFound
		}
		if _, err := tx.Exec(ctx, `
UPDATE stories
SET album_ids = array_remove(album_ids, $3),
    updated_at = now()
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND $3 = ANY(album_ids)`, string(owner.Type), owner.ID, int32(albumID)); err != nil {
			return fmt.Errorf("clear story album membership: %w", err)
		}
		return nil
	})
}

func (s *StoryStore) AttachStoryToAlbums(ctx context.Context, owner domain.Peer, storyID int, albumIDs []int) (domain.Story, error) {
	if err := validatePGStoryIdentity(owner, storyID); err != nil {
		return domain.Story{}, err
	}
	unique := sortedStoryAlbumIDs(albumIDs)
	if len(unique) > domain.MaxStoryAlbums {
		return domain.Story{}, domain.ErrStoryIDInvalid
	}
	for _, id := range unique {
		if id <= 0 || id > domain.MaxStoryID {
			return domain.Story{}, domain.ErrStoryIDInvalid
		}
	}
	var story domain.Story
	err := withTx(ctx, s.db, "attach story albums", func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx, `
UPDATE stories
SET album_ids = $4::int[],
    updated_at = now()
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND story_id = $3
  AND deleted = false
RETURNING `+storyReturningColumns, string(owner.Type), owner.ID, int32(storyID), nonNullInt32s(unique))
		updated, scanErr := scanPGStory(row, owner.ID)
		if errors.Is(scanErr, pgx.ErrNoRows) {
			return domain.ErrStoryNotFound
		}
		if scanErr != nil {
			return fmt.Errorf("update story album membership: %w", scanErr)
		}
		if err := attachPGStoryAlbumsTx(ctx, tx, owner, storyID, unique); err != nil {
			return err
		}
		story = updated
		return nil
	})
	if err != nil {
		return domain.Story{}, err
	}
	return story, nil
}

func (s *StoryStore) validatePGStoryAlbumsForAttach(ctx context.Context, owner domain.Peer, albumIDs []int) error {
	if len(albumIDs) == 0 {
		return nil
	}
	unique := make([]int, 0, len(albumIDs))
	seen := make(map[int]struct{}, len(albumIDs))
	for _, id := range albumIDs {
		if id <= 0 || id > domain.MaxStoryID {
			return domain.ErrStoryIDInvalid
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	if len(unique) > domain.MaxStoryAlbums {
		return domain.ErrStoryIDInvalid
	}
	var count int
	if err := s.db.QueryRow(ctx, `
SELECT COUNT(*)::int
FROM story_albums
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND album_id = ANY($3::int[])`, string(owner.Type), owner.ID, int32s(unique)).Scan(&count); err != nil {
		return fmt.Errorf("validate story albums for attach: %w", err)
	}
	if count != len(unique) {
		return domain.ErrStoryAlbumNotFound
	}
	return nil
}

func (s *StoryStore) attachPGStoryAlbums(ctx context.Context, owner domain.Peer, storyID int, albumIDs []int) error {
	return withTx(ctx, s.db, "attach story albums", func(tx pgx.Tx) error {
		return attachPGStoryAlbumsTx(ctx, tx, owner, storyID, albumIDs)
	})
}

func attachPGStoryAlbumsTx(ctx context.Context, tx pgx.Tx, owner domain.Peer, storyID int, albumIDs []int) error {
	wanted := make(map[int]struct{}, len(albumIDs))
	for _, albumID := range albumIDs {
		wanted[albumID] = struct{}{}
	}
	rows, err := tx.Query(ctx, `
SELECT album_id, story_ids
FROM story_albums
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
ORDER BY album_id
FOR UPDATE`, string(owner.Type), owner.ID)
	if err != nil {
		return fmt.Errorf("load story albums for attach: %w", err)
	}
	type albumMembership struct {
		albumID  int
		storyIDs []int32
	}
	albums := make([]albumMembership, 0)
	foundWanted := make(map[int]struct{}, len(wanted))
	for rows.Next() {
		var albumID int32
		var storyIDs []int32
		if err := rows.Scan(&albumID, &storyIDs); err != nil {
			rows.Close()
			return fmt.Errorf("scan story album for attach: %w", err)
		}
		albums = append(albums, albumMembership{albumID: int(albumID), storyIDs: storyIDs})
		if _, ok := wanted[int(albumID)]; ok {
			foundWanted[int(albumID)] = struct{}{}
			if !pgIntSliceContains(int32sToInts(storyIDs), storyID) && len(storyIDs) >= domain.MaxStoryIDs {
				rows.Close()
				return domain.ErrStoryIDInvalid
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("iterate story albums for attach: %w", err)
	}
	rows.Close()
	if len(foundWanted) != len(wanted) {
		return domain.ErrStoryAlbumNotFound
	}
	for _, album := range albums {
		ids := int32sToInts(album.storyIDs)
		contains := pgIntSliceContains(ids, storyID)
		_, want := wanted[album.albumID]
		changed := false
		if want && !contains {
			ids = append(ids, storyID)
			changed = true
		} else if !want && contains {
			kept := make([]int, 0, len(ids))
			for _, id := range ids {
				if id != storyID {
					kept = append(kept, id)
				}
			}
			ids = kept
			changed = true
		}
		if !changed {
			continue
		}
		if _, err := tx.Exec(ctx, `
UPDATE story_albums
SET story_ids = $4::int[],
    updated_at = now()
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND album_id = $3`, string(owner.Type), owner.ID, int32(album.albumID), nonNullInt32s(ids)); err != nil {
			return fmt.Errorf("update story album membership: %w", err)
		}
	}
	return nil
}

func (s *StoryStore) getPGStoryAlbumAt(ctx context.Context, owner domain.Peer, albumID, now int) (domain.StoryAlbum, error) {
	row := s.db.QueryRow(ctx, `
SELECT owner_peer_type, owner_peer_id, album_id, title, sort_order, story_ids
FROM story_albums
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND album_id = $3`, string(owner.Type), owner.ID, int32(albumID))
	album, err := scanPGStoryAlbum(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.StoryAlbum{}, domain.ErrStoryAlbumNotFound
	}
	if err != nil {
		return domain.StoryAlbum{}, fmt.Errorf("get story album: %w", err)
	}
	albums := []domain.StoryAlbum{album}
	if err := s.populatePGStoryAlbumIconsActive(ctx, albums, now); err != nil {
		return domain.StoryAlbum{}, err
	}
	return albums[0], nil
}

func (s *StoryStore) populatePGStoryAlbumIconsActive(ctx context.Context, albums []domain.StoryAlbum, now int) error {
	if len(albums) == 0 {
		return nil
	}
	owner := albums[0].Owner
	ids := make([]int, 0)
	seen := make(map[int]struct{})
	for _, album := range albums {
		for _, id := range album.StoryIDs {
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		for i := range albums {
			albums[i].StoryIDs = nil
			albums[i].IconPhoto = nil
			albums[i].IconVideo = nil
		}
		return nil
	}
	rows, err := s.db.Query(ctx, `
SELECT `+storySelectColumns+`
FROM stories s
WHERE s.owner_peer_type = $1
  AND s.owner_peer_id = $2
  AND s.story_id = ANY($3::int[])
  AND s.deleted = false
  AND s.expire_date > $4`, string(owner.Type), owner.ID, int32s(ids), int32(now))
	if err != nil {
		return fmt.Errorf("load story album icons: %w", err)
	}
	stories, err := scanPGStories(rows, 0)
	if err != nil {
		return err
	}
	byID := make(map[int]domain.Story, len(stories))
	for _, story := range stories {
		byID[story.ID] = story
	}
	for i := range albums {
		activeIDs := make([]int, 0, len(albums[i].StoryIDs))
		albums[i].IconPhoto = nil
		albums[i].IconVideo = nil
		for _, storyID := range albums[i].StoryIDs {
			story, ok := byID[storyID]
			if !ok {
				continue
			}
			activeIDs = append(activeIDs, storyID)
			if albums[i].IconPhoto == nil && albums[i].IconVideo == nil && story.Media != nil {
				setStoryAlbumIcon(&albums[i], story)
			}
		}
		albums[i].StoryIDs = activeIDs
	}
	return nil
}

func (s *StoryStore) populatePGStoryAlbumIconsForViewer(ctx context.Context, viewerUserID int64, albums []domain.StoryAlbum, now int) error {
	if len(albums) == 0 {
		return nil
	}
	owner := albums[0].Owner
	ids := make([]int, 0)
	seen := make(map[int]struct{})
	for _, album := range albums {
		for _, id := range album.StoryIDs {
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		for i := range albums {
			albums[i].StoryIDs = nil
			albums[i].IconPhoto = nil
			albums[i].IconVideo = nil
		}
		return nil
	}
	rows, err := s.db.Query(ctx, `
SELECT `+storySelectColumns+`
FROM stories s
WHERE s.owner_peer_type = $1
  AND s.owner_peer_id = $2
  AND s.story_id = ANY($3::int[])
  AND s.deleted = false
  AND s.expire_date > $5
  AND `+storyVisiblePredicate("$4"), string(owner.Type), owner.ID, int32s(ids), viewerUserID, int32(now))
	if err != nil {
		return fmt.Errorf("load visible story album icons: %w", err)
	}
	stories, err := scanPGStories(rows, viewerUserID)
	if err != nil {
		return err
	}
	byID := make(map[int]domain.Story, len(stories))
	for _, story := range stories {
		byID[story.ID] = story
	}
	for i := range albums {
		visibleIDs := make([]int, 0, len(albums[i].StoryIDs))
		albums[i].IconPhoto = nil
		albums[i].IconVideo = nil
		for _, storyID := range albums[i].StoryIDs {
			story, ok := byID[storyID]
			if !ok {
				continue
			}
			visibleIDs = append(visibleIDs, storyID)
			if albums[i].IconPhoto == nil && albums[i].IconVideo == nil && story.Media != nil {
				setStoryAlbumIcon(&albums[i], story)
			}
		}
		albums[i].StoryIDs = visibleIDs
	}
	return nil
}

func setStoryAlbumIcon(album *domain.StoryAlbum, story domain.Story) {
	if album == nil || story.Media == nil {
		return
	}
	switch story.Media.Kind {
	case domain.MessageMediaKindPhoto:
		if story.Media.Photo != nil {
			album.IconPhoto = domain.ClonePhotoPtr(story.Media.Photo)
		}
	case domain.MessageMediaKindDocument:
		if story.Media.Document != nil {
			for _, attr := range story.Media.Document.Attributes {
				if attr.Kind == domain.DocAttrVideo {
					doc := clonePGDocument(*story.Media.Document)
					album.IconVideo = &doc
					break
				}
			}
		}
	}
}

func validatePGAlbumStoryIDsTx(ctx context.Context, tx pgx.Tx, owner domain.Peer, storyIDs []int, allowEmpty bool, now int) error {
	if len(storyIDs) == 0 {
		if allowEmpty {
			return nil
		}
		return domain.ErrStoryIDInvalid
	}
	seen := make(map[int]struct{}, len(storyIDs))
	unique := make([]int, 0, len(storyIDs))
	for _, id := range storyIDs {
		if id <= 0 || id > domain.MaxStoryID {
			return domain.ErrStoryIDInvalid
		}
		if _, duplicate := seen[id]; duplicate {
			return domain.ErrStoryIDInvalid
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	var count int
	if err := tx.QueryRow(ctx, `
SELECT COUNT(*)::int
FROM stories
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND story_id = ANY($3::int[])
  AND deleted = false
  AND expire_date > $4`, string(owner.Type), owner.ID, int32s(unique), int32(now)).Scan(&count); err != nil {
		return fmt.Errorf("validate story album stories: %w", err)
	}
	if count != len(unique) {
		return domain.ErrStoryNotFound
	}
	return nil
}

func scanPGStoryAlbums(rows pgx.Rows) ([]domain.StoryAlbum, error) {
	defer rows.Close()
	out := make([]domain.StoryAlbum, 0)
	for rows.Next() {
		album, err := scanPGStoryAlbum(rows)
		if err != nil {
			return nil, fmt.Errorf("scan story album: %w", err)
		}
		out = append(out, album)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate story albums: %w", err)
	}
	return out, nil
}

func scanPGStoryAlbum(row rowScanner) (domain.StoryAlbum, error) {
	var album domain.StoryAlbum
	var peerType string
	var storyIDs []int32
	if err := row.Scan(&peerType, &album.Owner.ID, &album.ID, &album.Title, &album.SortOrder, &storyIDs); err != nil {
		return domain.StoryAlbum{}, err
	}
	album.Owner.Type = domain.PeerType(peerType)
	album.StoryIDs = int32sToInts(storyIDs)
	return album, nil
}

func clonePGStoryAlbum(album domain.StoryAlbum) domain.StoryAlbum {
	album.StoryIDs = append([]int(nil), album.StoryIDs...)
	album.IconPhoto = domain.ClonePhotoPtr(album.IconPhoto)
	if album.IconVideo != nil {
		doc := clonePGDocument(*album.IconVideo)
		album.IconVideo = &doc
	}
	return album
}

func int32sToInts(in []int32) []int {
	if len(in) == 0 {
		return nil
	}
	out := make([]int, len(in))
	for i, id := range in {
		out[i] = int(id)
	}
	return out
}

func pgIntSliceContains(ids []int, needle int) bool {
	for _, id := range ids {
		if id == needle {
			return true
		}
	}
	return false
}

func (s *StoryStore) getVisibleStory(ctx context.Context, viewerUserID int64, peer domain.Peer, storyID int) (domain.Story, error) {
	row := s.db.QueryRow(ctx, `
SELECT `+storySelectColumns+`
FROM stories s
WHERE s.owner_peer_type = $1
  AND s.owner_peer_id = $2
  AND s.story_id = $3
  AND s.deleted = false
  AND `+storyVisiblePredicate("$4"), string(peer.Type), peer.ID, int32(storyID), viewerUserID)
	story, err := scanPGStory(row, viewerUserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Story{}, domain.ErrStoryNotFound
	}
	if err != nil {
		return domain.Story{}, fmt.Errorf("get visible story: %w", err)
	}
	return story, nil
}

func (s *StoryStore) storyByRandomID(ctx context.Context, peer domain.Peer, randomID int64) (domain.Story, bool, error) {
	row := s.db.QueryRow(ctx, `
SELECT `+storySelectColumns+`
FROM stories s
WHERE s.owner_peer_type = $1
  AND s.owner_peer_id = $2
  AND s.random_id = $3`, string(peer.Type), peer.ID, randomID)
	story, err := scanPGStory(row, peer.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Story{}, false, nil
	}
	if err != nil {
		return domain.Story{}, false, fmt.Errorf("load story by random id: %w", err)
	}
	return story, true, nil
}

func (s *StoryStore) getOwnerStory(ctx context.Context, peer domain.Peer, storyID int) (domain.Story, error) {
	row := s.db.QueryRow(ctx, `
SELECT `+storySelectColumns+`
FROM stories s
WHERE s.owner_peer_type = $1
  AND s.owner_peer_id = $2
  AND s.story_id = $3
  AND s.deleted = false`, string(peer.Type), peer.ID, int32(storyID))
	story, err := scanPGStory(row, peer.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Story{}, domain.ErrStoryNotFound
	}
	if err != nil {
		return domain.Story{}, fmt.Errorf("get owner story: %w", err)
	}
	return story, nil
}

func (s *StoryStore) getReadState(ctx context.Context, viewerUserID int64, peer domain.Peer) (domain.StoryReadState, error) {
	if viewerUserID == 0 {
		return domain.StoryReadState{ViewerID: viewerUserID, Peer: peer}, nil
	}
	var state domain.StoryReadState
	var peerType string
	err := s.db.QueryRow(ctx, `
SELECT viewer_user_id, owner_peer_type, owner_peer_id, max_read_id, date
FROM story_read_states
WHERE viewer_user_id = $1
  AND owner_peer_type = $2
  AND owner_peer_id = $3`, viewerUserID, string(peer.Type), peer.ID).Scan(
		&state.ViewerID, &peerType, &state.Peer.ID, &state.MaxReadID, &state.Date,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.StoryReadState{ViewerID: viewerUserID, Peer: peer}, nil
	}
	if err != nil {
		return domain.StoryReadState{}, fmt.Errorf("get story read state: %w", err)
	}
	state.Peer.Type = domain.PeerType(peerType)
	return state, nil
}

func (s *StoryStore) populateStoryViewState(ctx context.Context, viewerUserID int64, stories []domain.Story) error {
	if len(stories) == 0 {
		return nil
	}
	peerTypes := make([]string, 0, len(stories))
	peerIDs := make([]int64, 0, len(stories))
	storyIDs := make([]int32, 0, len(stories))
	for _, story := range stories {
		peerTypes = append(peerTypes, string(story.Owner.Type))
		peerIDs = append(peerIDs, story.Owner.ID)
		storyIDs = append(storyIDs, int32(story.ID))
	}
	rows, err := s.db.Query(ctx, `
WITH input AS (
  SELECT p.peer_type, i.peer_id, sid.story_id, p.ord
  FROM unnest($1::text[]) WITH ORDINALITY AS p(peer_type, ord)
  JOIN unnest($2::bigint[]) WITH ORDINALITY AS i(peer_id, ord) USING (ord)
  JOIN unnest($3::int[]) WITH ORDINALITY AS sid(story_id, ord) USING (ord)
)
SELECT input.ord, v.viewer_user_id, v.date, COALESCE(v.reaction::text, '{}')::text
FROM input
JOIN story_views v
  ON v.owner_peer_type = input.peer_type
 AND v.owner_peer_id = input.peer_id
 AND v.story_id = input.story_id
ORDER BY input.ord ASC, v.date DESC, v.viewer_user_id DESC`, peerTypes, peerIDs, storyIDs)
	if err != nil {
		return fmt.Errorf("load story view state: %w", err)
	}
	defer rows.Close()
	for i := range stories {
		stories[i].Views = domain.StoryViews{}
		stories[i].SentReaction = nil
	}
	for rows.Next() {
		var ord int
		var viewerID int64
		var date int
		var reactionRaw string
		if err := rows.Scan(&ord, &viewerID, &date, &reactionRaw); err != nil {
			return fmt.Errorf("scan story view state: %w", err)
		}
		_ = date
		idx := ord - 1
		if idx < 0 || idx >= len(stories) {
			continue
		}
		view := &stories[idx].Views
		view.ViewsCount++
		view.HasViewers = true
		if len(view.RecentViewers) < 3 {
			view.RecentViewers = append(view.RecentViewers, viewerID)
		}
		reaction, err := decodeStoryReaction(reactionRaw)
		if err != nil {
			return fmt.Errorf("decode story view reaction: %w", err)
		}
		if reaction != nil {
			view.ReactionsCount++
			addPGStoryReactionCount(view, *reaction)
		}
		if viewerID == viewerUserID {
			stories[idx].SentReaction = reaction
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("scan story view states: %w", err)
	}
	repostRows, err := s.db.Query(ctx, `
WITH input AS (
  SELECT p.peer_type, i.peer_id, sid.story_id, p.ord
  FROM unnest($1::text[]) WITH ORDINALITY AS p(peer_type, ord)
  JOIN unnest($2::bigint[]) WITH ORDINALITY AS i(peer_id, ord) USING (ord)
  JOIN unnest($3::int[]) WITH ORDINALITY AS sid(story_id, ord) USING (ord)
)
SELECT input.ord, COUNT(r.story_id)::int
FROM input
LEFT JOIN stories r
  ON r.deleted = false
 AND r.public = true
 AND `+storyForwardSourceTypeSQL("r")+` = input.peer_type
 AND `+storyForwardSourceIDSQL("r")+` = input.peer_id
 AND CASE WHEN COALESCE(r.fwd_from->>'StoryID', '') ~ '^[0-9]+$' THEN (r.fwd_from->>'StoryID')::int ELSE 0 END = input.story_id
 AND `+storyPublicRepostVisiblePredicateFor("r", "$4")+`
GROUP BY input.ord
ORDER BY input.ord ASC`, peerTypes, peerIDs, storyIDs, viewerUserID)
	if err != nil {
		return fmt.Errorf("load story forward state: %w", err)
	}
	defer repostRows.Close()
	for repostRows.Next() {
		var ord, count int
		if err := repostRows.Scan(&ord, &count); err != nil {
			return fmt.Errorf("scan story forward state: %w", err)
		}
		idx := ord - 1
		if idx < 0 || idx >= len(stories) {
			continue
		}
		stories[idx].Views.ForwardsCount = count
	}
	if err := repostRows.Err(); err != nil {
		return fmt.Errorf("scan story forward states: %w", err)
	}
	return nil
}

func (s *StoryStore) storyViewCounts(ctx context.Context, peer domain.Peer, storyID int) (viewsCount, reactionsCount int, err error) {
	err = s.db.QueryRow(ctx, `
SELECT
  (count(*))::int,
  (count(*) FILTER (WHERE reaction <> '{}'::jsonb AND reaction <> 'null'::jsonb))::int
FROM story_views
WHERE owner_peer_type = $1
  AND owner_peer_id = $2
  AND story_id = $3`, string(peer.Type), peer.ID, int32(storyID)).Scan(&viewsCount, &reactionsCount)
	if err != nil {
		return 0, 0, fmt.Errorf("count story views: %w", err)
	}
	return viewsCount, reactionsCount, nil
}

func (s *StoryStore) storyForwardCount(ctx context.Context, peer domain.Peer, storyID int, viewerUserID int64) (int, error) {
	var count int
	if err := s.db.QueryRow(ctx, `
SELECT COUNT(*)::int
FROM stories r
WHERE r.deleted = false
  AND r.public = true
  AND `+storyForwardSourceTypeSQL("r")+` = $1
  AND `+storyForwardSourceIDSQL("r")+` = $2
  AND CASE WHEN COALESCE(r.fwd_from->>'StoryID', '') ~ '^[0-9]+$' THEN (r.fwd_from->>'StoryID')::int ELSE 0 END = $3
  AND `+storyPublicRepostVisiblePredicateFor("r", "$4"),
		string(peer.Type), peer.ID, int32(storyID), viewerUserID).Scan(&count); err != nil {
		return 0, fmt.Errorf("count story forwards: %w", err)
	}
	return count, nil
}

func (s *StoryStore) listStoryRepostViews(ctx context.Context, req domain.StoryViewListRequest, limit int, cursor storyInteractionCursor) ([]domain.StoryView, error) {
	limit = clampPGStoryProbeLimit(limit)
	group := pgStoryViewSortGroup(domain.StoryView{Repost: &domain.Story{}}, req.ReactionsFirst, req.ForwardsFirst)
	args := []any{string(req.Owner.Type), req.Owner.ID, int32(req.StoryID), req.ViewerUserID, int32(limit)}
	cursorClause := ""
	if cursor.set {
		args = append(args, int32(group), int32(cursor.group), int32(cursor.date), cursor.viewerID, int32(cursor.messageID))
		cursorClause = fmt.Sprintf(`
  AND (
    $6::int > $7::int
    OR (
      $6::int = $7::int
      AND (
        s.date < $8::int
        OR (
          s.date = $8::int
          AND (
            (CASE WHEN s.owner_peer_type = 'channel' THEN -s.owner_peer_id ELSE s.owner_peer_id END) < $9::bigint
            OR (
              (CASE WHEN s.owner_peer_type = 'channel' THEN -s.owner_peer_id ELSE s.owner_peer_id END) = $9::bigint
              AND 0 < $10::int
            )
          )
        )
      )
    )
  )`)
	}
	rows, err := s.db.Query(ctx, `
SELECT `+storySelectColumns+`
FROM stories s
WHERE s.deleted = false
  AND s.public = true
  AND `+storyForwardSourceTypeSQL("s")+` = $1
  AND `+storyForwardSourceIDSQL("s")+` = $2
  AND CASE WHEN COALESCE(s.fwd_from->>'StoryID', '') ~ '^[0-9]+$' THEN (s.fwd_from->>'StoryID')::int ELSE 0 END = $3
  AND `+storyPublicRepostVisiblePredicateFor("s", "$4")+cursorClause+`
ORDER BY s.date DESC, (CASE WHEN s.owner_peer_type = 'channel' THEN -s.owner_peer_id ELSE s.owner_peer_id END) DESC
LIMIT $5`, args...)
	if err != nil {
		return nil, fmt.Errorf("list story repost views: %w", err)
	}
	reposts, err := scanPGStories(rows, req.ViewerUserID)
	if err != nil {
		return nil, err
	}
	out := make([]domain.StoryView, 0, len(reposts))
	for _, repost := range reposts {
		item := clonePGStory(repost)
		out = append(out, domain.StoryView{
			Owner:    req.Owner,
			StoryID:  req.StoryID,
			ViewerID: pgStoryPeerCursorKey(item.Owner),
			Date:     item.Date,
			Repost:   &item,
		})
	}
	return out, nil
}

func scanPGStoryViews(rows pgx.Rows, owner domain.Peer, storyID int) ([]domain.StoryView, error) {
	defer rows.Close()
	out := make([]domain.StoryView, 0)
	for rows.Next() {
		var view domain.StoryView
		var reactionRaw string
		if err := rows.Scan(
			&view.ViewerID,
			&view.Date,
			&view.ReactionDate,
			&reactionRaw,
			&view.Blocked,
			&view.BlockedMyStoriesFrom,
		); err != nil {
			return nil, fmt.Errorf("scan story view: %w", err)
		}
		reaction, err := decodeStoryReaction(reactionRaw)
		if err != nil {
			return nil, fmt.Errorf("decode story list reaction: %w", err)
		}
		view.Owner = owner
		view.StoryID = storyID
		view.Reaction = reaction
		out = append(out, view)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scan story views: %w", err)
	}
	return out, nil
}

func scanPGStories(rows pgx.Rows, viewerUserID int64) ([]domain.Story, error) {
	defer rows.Close()
	stories := make([]domain.Story, 0)
	for rows.Next() {
		story, err := scanPGStory(rows, viewerUserID)
		if err != nil {
			return nil, fmt.Errorf("scan story: %w", err)
		}
		stories = append(stories, story)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scan stories: %w", err)
	}
	return stories, nil
}

func scanPGStory(row rowScanner, viewerUserID int64) (domain.Story, error) {
	var story domain.Story
	var peerType string
	var privacyRulesJSON, entitiesJSON, mediaJSON, mediaAreasJSON, forwardJSON, musicJSON string
	var albumIDs []int32
	if err := row.Scan(
		&peerType,
		&story.Owner.ID,
		&story.ID,
		&story.RandomID,
		&story.Date,
		&story.ExpireDate,
		&story.Deleted,
		&story.Pinned,
		&story.PinnedToTopOrder,
		&story.Public,
		&story.CloseFriends,
		&story.Contacts,
		&story.SelectedContacts,
		&story.NoForwards,
		&story.Edited,
		&privacyRulesJSON,
		&story.AllowUserIDs,
		&story.DisallowUserIDs,
		&story.Caption,
		&entitiesJSON,
		&mediaJSON,
		&mediaAreasJSON,
		&forwardJSON,
		&albumIDs,
		&musicJSON,
	); err != nil {
		return domain.Story{}, err
	}
	story.Owner.Type = domain.PeerType(peerType)
	story.Albums = int32sToInts(albumIDs)
	privacyRules, err := decodePrivacyRulesJSON(privacyRulesJSON)
	if err != nil {
		return domain.Story{}, fmt.Errorf("decode story privacy rules: %w", err)
	}
	story.PrivacyRules = privacyRules
	entities, err := decodeMessageEntities(entitiesJSON)
	if err != nil {
		return domain.Story{}, fmt.Errorf("decode story entities: %w", err)
	}
	story.Entities = entities
	media, err := decodeMessageMedia(mediaJSON)
	if err != nil {
		return domain.Story{}, fmt.Errorf("decode story media: %w", err)
	}
	story.Media = media
	mediaAreas, err := decodeStoryMediaAreas(mediaAreasJSON)
	if err != nil {
		return domain.Story{}, fmt.Errorf("decode story media areas: %w", err)
	}
	story.MediaAreas = mediaAreas
	forward, err := decodeStoryForward(forwardJSON)
	if err != nil {
		return domain.Story{}, fmt.Errorf("decode story forward: %w", err)
	}
	story.Forward = forward
	music, err := decodeStoryMusic(musicJSON)
	if err != nil {
		return domain.Story{}, fmt.Errorf("decode story music: %w", err)
	}
	story.Music = music
	story.Out = story.Owner.Type == domain.PeerTypeUser && story.Owner.ID == viewerUserID
	return story, nil
}

func groupPGPeerStories(stories []domain.Story, reads []domain.StoryReadState) []domain.PeerStories {
	readByPeer := make(map[domain.Peer]int, len(reads))
	for _, read := range reads {
		readByPeer[read.Peer] = read.MaxReadID
	}
	index := make(map[domain.Peer]int)
	out := make([]domain.PeerStories, 0)
	for _, story := range stories {
		i, ok := index[story.Owner]
		if !ok {
			i = len(out)
			index[story.Owner] = i
			out = append(out, domain.PeerStories{Peer: story.Owner, MaxReadID: readByPeer[story.Owner]})
		}
		out[i].Stories = append(out[i].Stories, clonePGStory(story))
	}
	for i := range out {
		sort.Slice(out[i].Stories, func(a, b int) bool {
			if out[i].Stories[a].ID != out[i].Stories[b].ID {
				return out[i].Stories[a].ID < out[i].Stories[b].ID
			}
			return out[i].Stories[a].Date < out[i].Stories[b].Date
		})
	}
	return out
}

func validatePGStoryIdentity(peer domain.Peer, id int) error {
	if err := validatePGStoryPeer(peer); err != nil {
		return err
	}
	if id <= 0 || id > domain.MaxStoryID {
		return domain.ErrStoryIDInvalid
	}
	return nil
}

func validatePGStoryPeer(peer domain.Peer) error {
	switch peer.Type {
	case domain.PeerTypeUser, domain.PeerTypeChannel:
		if peer.ID > 0 {
			return nil
		}
	}
	return domain.ErrStoryPeerInvalid
}

func validatePGStoryIDs(ids []int) error {
	if len(ids) > domain.MaxStoryIDs {
		return domain.ErrStoryIDInvalid
	}
	for _, id := range ids {
		if id <= 0 || id > domain.MaxStoryID {
			return domain.ErrStoryIDInvalid
		}
	}
	return nil
}

func validatePGStoryIDsNonEmpty(ids []int) error {
	if len(ids) == 0 {
		return domain.ErrStoryIDInvalid
	}
	return validatePGStoryIDs(ids)
}

func normalizePGStoryIDsNonEmpty(ids []int) ([]int, error) {
	if err := validatePGStoryIDsNonEmpty(ids); err != nil {
		return nil, err
	}
	return normalizePGStoryIDsUnchecked(ids), nil
}

func normalizePGStoryIDs(ids []int) ([]int, error) {
	if err := validatePGStoryIDs(ids); err != nil {
		return nil, err
	}
	return normalizePGStoryIDsUnchecked(ids), nil
}

func normalizePGStoryPinnedToTopIDs(ids []int) ([]int, error) {
	ids, err := normalizePGStoryIDs(ids)
	if err != nil {
		return nil, err
	}
	if len(ids) > domain.MaxStoryPinnedToTop {
		return nil, domain.ErrStoryIDInvalid
	}
	return ids, nil
}

func normalizePGStoryIDsUnchecked(ids []int) []int {
	seen := make(map[int]struct{}, len(ids))
	out := make([]int, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func clampPGStoryLimit(limit int) int {
	if limit <= 0 || limit > domain.MaxStoryListLimit {
		return domain.MaxStoryListLimit
	}
	return limit
}

func clampPGStoryProbeLimit(limit int) int {
	max := domain.MaxStoryListLimit + 1
	if limit <= 0 || limit > max {
		return max
	}
	return limit
}

func clampPGStoryInteractionLimit(limit int) int {
	if limit <= 0 || limit > domain.MaxStoryInteractionListLimit {
		return domain.MaxStoryInteractionListLimit
	}
	return limit
}

func clampPGStoryPrivacyFanoutLimit(limit int) int {
	if limit <= 0 || limit > domain.MaxStoryPrivacyFanoutTargets {
		return domain.MaxStoryPrivacyFanoutTargets
	}
	return limit
}

type storyInteractionCursor struct {
	set       bool
	group     int
	date      int
	viewerID  int64
	messageID int
}

func parsePGStoryInteractionCursor(offset string) storyInteractionCursor {
	if offset == "" {
		return storyInteractionCursor{}
	}
	parts := strings.Split(offset, ":")
	if len(parts) != 3 && len(parts) != 4 {
		return storyInteractionCursor{}
	}
	group, err1 := strconv.Atoi(parts[0])
	date, err2 := strconv.Atoi(parts[1])
	viewerID, err3 := strconv.ParseInt(parts[2], 10, 64)
	var messageID int
	var err4 error
	if len(parts) == 4 {
		messageID, err4 = strconv.Atoi(parts[3])
	}
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || group < 0 || viewerID == 0 || messageID < 0 {
		return storyInteractionCursor{}
	}
	return storyInteractionCursor{set: true, group: group, date: date, viewerID: viewerID, messageID: messageID}
}

func formatPGStoryInteractionCursor(view domain.StoryView, reactionsFirst, forwardsFirst bool) string {
	group := pgStoryViewSortGroup(view, reactionsFirst, forwardsFirst)
	out := strconv.Itoa(group) + ":" + strconv.Itoa(view.InteractionDate(reactionsFirst)) + ":" + strconv.FormatInt(pgStoryViewCursorKey(view), 10)
	if id := pgStoryViewCursorMessageID(view); id > 0 {
		out += ":" + strconv.Itoa(id)
	}
	return out
}

func pgStoryViewSortGroup(view domain.StoryView, reactionsFirst, forwardsFirst bool) int {
	if forwardsFirst {
		if view.Repost != nil || view.PublicForward != nil {
			return 0
		}
		return 1
	}
	if reactionsFirst && view.Reaction == nil && view.Repost == nil && view.PublicForward == nil {
		return 1
	}
	return 0
}

func pgStoryViewCursorKey(view domain.StoryView) int64 {
	if view.PublicForward != nil {
		return pgStoryPeerCursorKey(domain.Peer{Type: domain.PeerTypeChannel, ID: view.PublicForward.Message.ChannelID})
	}
	if view.Repost != nil {
		return pgStoryPeerCursorKey(view.Repost.Owner)
	}
	return view.ViewerID
}

func pgStoryViewCursorMessageID(view domain.StoryView) int {
	if view.PublicForward != nil {
		return view.PublicForward.Message.ID
	}
	return 0
}

func pgStoryPeerCursorKey(peer domain.Peer) int64 {
	if peer.Type == domain.PeerTypeChannel {
		return -peer.ID
	}
	return peer.ID
}

func sortPGStoryViewsForList(views []domain.StoryView, reactionsFirst, forwardsFirst bool) {
	sort.Slice(views, func(i, j int) bool {
		gi := pgStoryViewSortGroup(views[i], reactionsFirst, forwardsFirst)
		gj := pgStoryViewSortGroup(views[j], reactionsFirst, forwardsFirst)
		if gi != gj {
			return gi < gj
		}
		if views[i].InteractionDate(reactionsFirst) != views[j].InteractionDate(reactionsFirst) {
			return views[i].InteractionDate(reactionsFirst) > views[j].InteractionDate(reactionsFirst)
		}
		if pgStoryViewCursorKey(views[i]) != pgStoryViewCursorKey(views[j]) {
			return pgStoryViewCursorKey(views[i]) > pgStoryViewCursorKey(views[j])
		}
		return pgStoryViewCursorMessageID(views[i]) > pgStoryViewCursorMessageID(views[j])
	})
}

func encodeStoryReaction(reaction *domain.MessageReaction) ([]byte, error) {
	if reaction == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(reaction)
}

func decodeStoryReaction(raw string) (*domain.MessageReaction, error) {
	if raw == "" || raw == "{}" || raw == "null" {
		return nil, nil
	}
	var reaction domain.MessageReaction
	if err := json.Unmarshal([]byte(raw), &reaction); err != nil {
		return nil, err
	}
	if reaction.Type == "" {
		return nil, nil
	}
	return &reaction, nil
}

func encodePrivacyRules(rules []domain.PrivacyRule) ([]byte, error) {
	if len(rules) == 0 {
		return []byte("[]"), nil
	}
	return json.Marshal(rules)
}

func encodeStoryMediaAreas(areas []domain.StoryMediaArea) ([]byte, error) {
	if len(areas) == 0 {
		return []byte("[]"), nil
	}
	raw, err := json.Marshal(areas)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func decodeStoryMediaAreas(raw string) ([]domain.StoryMediaArea, error) {
	if raw == "" || raw == "[]" || raw == "null" {
		return nil, nil
	}
	var areas []domain.StoryMediaArea
	if err := json.Unmarshal([]byte(raw), &areas); err != nil {
		return nil, err
	}
	return clonePGStoryMediaAreas(areas), nil
}

func encodeStoryForward(forward *domain.StoryForward) ([]byte, error) {
	if forward == nil {
		return []byte("{}"), nil
	}
	raw, err := json.Marshal(forward)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func decodeStoryForward(raw string) (*domain.StoryForward, error) {
	if raw == "" || raw == "{}" || raw == "null" {
		return nil, nil
	}
	var forward domain.StoryForward
	if err := json.Unmarshal([]byte(raw), &forward); err != nil {
		return nil, err
	}
	if forward.From.Type == "" && forward.FromName == "" && forward.StoryID == 0 {
		return nil, nil
	}
	return clonePGStoryForward(&forward), nil
}

func encodeStoryMusic(doc *domain.Document) ([]byte, error) {
	if doc == nil || doc.ID == 0 {
		return []byte("{}"), nil
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func decodeStoryMusic(raw string) (*domain.Document, error) {
	if raw == "" || raw == "{}" || raw == "null" {
		return nil, nil
	}
	var doc domain.Document
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, err
	}
	if doc.ID == 0 {
		return nil, nil
	}
	cloned := clonePGDocument(doc)
	return &cloned, nil
}

func clonePGDocument(in domain.Document) domain.Document {
	out := in
	out.FileReference = append([]byte(nil), in.FileReference...)
	out.Attributes = append([]domain.DocumentAttribute(nil), in.Attributes...)
	out.Thumbs = append([]domain.PhotoSize(nil), in.Thumbs...)
	return out
}

// nonNullInt32s is int32s but encodes an empty list as the Postgres empty array
// rather than NULL, for NOT NULL array columns such as stories.album_ids.
func nonNullInt32s(ids []int) []int32 {
	out := int32s(ids)
	if out == nil {
		return []int32{}
	}
	return out
}

func sortedStoryAlbumIDs(ids []int) []int {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[int]struct{}, len(ids))
	out := make([]int, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Ints(out)
	return out
}

func addPGStoryReactionCount(views *domain.StoryViews, reaction domain.MessageReaction) {
	for i := range views.Reactions {
		if views.Reactions[i].Reaction == reaction {
			views.Reactions[i].Count++
			return
		}
	}
	views.Reactions = append(views.Reactions, domain.ChannelMessageReactionCount{
		Reaction:    reaction,
		Count:       1,
		ChosenOrder: len(views.Reactions),
	})
}

func samePGReaction(a, b *domain.MessageReaction) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func clonePGStory(story domain.Story) domain.Story {
	story.PrivacyRules = clonePGPrivacyRules(story.PrivacyRules)
	story.AllowUserIDs = append([]int64(nil), story.AllowUserIDs...)
	story.DisallowUserIDs = append([]int64(nil), story.DisallowUserIDs...)
	story.Entities = append([]domain.MessageEntity(nil), story.Entities...)
	story.MediaAreas = clonePGStoryMediaAreas(story.MediaAreas)
	story.Forward = clonePGStoryForward(story.Forward)
	story.Albums = append([]int(nil), story.Albums...)
	if story.Music != nil {
		doc := clonePGDocument(*story.Music)
		story.Music = &doc
	}
	story.Views.Reactions = append([]domain.ChannelMessageReactionCount(nil), story.Views.Reactions...)
	story.Views.RecentViewers = append([]int64(nil), story.Views.RecentViewers...)
	story.SentReaction = clonePGReactionPtr(story.SentReaction)
	return story
}

func clonePGStoryForward(in *domain.StoryForward) *domain.StoryForward {
	if in == nil {
		return nil
	}
	out := *in
	return &out
}

func clonePGStoryMediaAreas(in []domain.StoryMediaArea) []domain.StoryMediaArea {
	if len(in) == 0 {
		return nil
	}
	out := make([]domain.StoryMediaArea, len(in))
	for i, area := range in {
		out[i] = area
		out[i].Reaction = clonePGReactionPtr(area.Reaction)
		if area.Geo != nil {
			geo := *area.Geo
			out[i].Geo = &geo
		}
		if area.GeoAddress != nil {
			address := *area.GeoAddress
			out[i].GeoAddress = &address
		}
		if area.Venue != nil {
			venue := *area.Venue
			out[i].Venue = &venue
		}
	}
	return out
}

func fanoutPGStorySnapshot(story domain.Story) domain.Story {
	story = clonePGStory(story)
	story.Out = false
	story.Views = domain.StoryViews{}
	story.SentReaction = nil
	return story
}

func clonePGPrivacyRules(in []domain.PrivacyRule) []domain.PrivacyRule {
	if len(in) == 0 {
		return nil
	}
	out := make([]domain.PrivacyRule, len(in))
	for i, rule := range in {
		out[i] = rule
		out[i].UserIDs = append([]int64(nil), rule.UserIDs...)
		out[i].ChatIDs = append([]int64(nil), rule.ChatIDs...)
	}
	return out
}

func clonePGReactionPtr(in *domain.MessageReaction) *domain.MessageReaction {
	if in == nil {
		return nil
	}
	out := *in
	return &out
}
