package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/domain"
)

func insertChannelMemberJoinEventTx(
	ctx context.Context,
	tx pgx.Tx,
	channelID, userID int64,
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
VALUES ($1, $2, 'join', $3, $4, $5, $6)`,
		channelID, userID, date, string(source), inviterUserID, inviteHash); err != nil {
		return fmt.Errorf("insert channel member join event: %w", err)
	}
	return nil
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
