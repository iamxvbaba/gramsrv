package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/domain"
)

// CompactExpiredChannelMemberEvents prunes channel_member_events older than
// before while preserving the newest pre-cutoff event per (channel, user), so
// the membership baseline query still reconstructs the active set correctly.
func (s *ChannelStore) CompactExpiredChannelMemberEvents(ctx context.Context, before, limit int) (int, error) {
	if s == nil || s.db == nil || limit <= 0 {
		return 0, nil
	}
	tag, err := s.db.Exec(ctx, `
WITH doomed AS (
    SELECT e.id
    FROM channel_member_events e
    LEFT JOIN channels c ON c.id = e.channel_id
    WHERE (
        c.deleted
        OR (
          e.event_date < $1
          AND EXISTS (
            SELECT 1
            FROM channel_member_events newer
            WHERE newer.channel_id = e.channel_id
              AND newer.user_id = e.user_id
              AND newer.event_date < $1
              AND (
                newer.event_date > e.event_date
                OR (newer.event_date = e.event_date AND newer.id > e.id)
              )
          )
        )
      )
    ORDER BY e.event_date, e.id
    LIMIT $2
)
DELETE FROM channel_member_events e
USING doomed d
WHERE e.id = d.id`, before, limit)
	if err != nil {
		return 0, fmt.Errorf("compact expired channel member events: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

func insertChannelMemberEventTx(
	ctx context.Context,
	tx pgx.Tx,
	channelID, userID int64,
	eventType domain.ChannelMemberEventType,
	date int,
	source domain.ChannelMemberSource,
	inviterUserID int64,
	inviteHash string,
) error {
	if channelID == 0 || userID == 0 {
		return nil
	}
	source = domain.NormalizeChannelMemberSource(source)
	if inviterUserID == userID {
		inviterUserID = 0
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO channel_member_events (
    channel_id, user_id, event_type, event_date, source_kind, inviter_user_id, invite_hash
)
VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		channelID, userID, string(eventType), date, string(source), inviterUserID, inviteHash); err != nil {
		return fmt.Errorf("insert channel member %s event: %w", eventType, err)
	}
	return nil
}

func insertChannelMemberJoinEventTx(
	ctx context.Context,
	tx pgx.Tx,
	channelID, userID int64,
	date int,
	source domain.ChannelMemberSource,
	inviterUserID int64,
	inviteHash string,
) error {
	return insertChannelMemberEventTx(ctx, tx, channelID, userID, domain.ChannelMemberEventJoin, date, source, inviterUserID, inviteHash)
}

func insertChannelMemberExitEventTx(
	ctx context.Context,
	tx pgx.Tx,
	channelID, userID int64,
	date int,
	eventType domain.ChannelMemberEventType,
) error {
	if !eventType.IsExit() {
		return nil
	}
	return insertChannelMemberEventTx(ctx, tx, channelID, userID, eventType, date, domain.ChannelMemberSourceUnknown, 0, "")
}

func insertChannelMemberJoinEventsBatchTx(
	ctx context.Context,
	tx pgx.Tx,
	channelID int64,
	date int,
	source domain.ChannelMemberSource,
	inviterUserIDs []int64,
	userIDs []int64,
) error {
	if channelID == 0 || len(userIDs) == 0 {
		return nil
	}
	if len(inviterUserIDs) != len(userIDs) {
		return fmt.Errorf("batch insert channel member join events: inviter/user length mismatch")
	}
	source = domain.NormalizeChannelMemberSource(source)
	normalizedInviters := make([]int64, len(inviterUserIDs))
	for i, inviterID := range inviterUserIDs {
		if inviterID != userIDs[i] {
			normalizedInviters[i] = inviterID
		}
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO channel_member_events (
    channel_id, user_id, event_type, event_date, source_kind, inviter_user_id, invite_hash
)
SELECT $1, user_id, 'join', $2, $3, inviter_user_id, ''
FROM unnest($4::bigint[], $5::bigint[]) AS value(user_id, inviter_user_id)
ORDER BY user_id`,
		channelID, date, string(source), userIDs, normalizedInviters); err != nil {
		return fmt.Errorf("batch insert channel member join events: %w", err)
	}
	return nil
}
