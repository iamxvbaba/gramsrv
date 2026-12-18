package postgres

import (
	"context"
	"fmt"
)

// CompactExpiredNotifySettingEvents prunes notify_setting_events older than
// before while preserving the newest pre-cutoff event for each owner/scope, so
// historical mute replay still observes the effective state at the retention
// boundary without retaining unbounded event history.
func (s *PasswordStore) CompactExpiredNotifySettingEvents(ctx context.Context, before, limit int) (int, error) {
	if s == nil || s.db == nil || limit <= 0 {
		return 0, nil
	}
	tag, err := s.db.Exec(ctx, `
WITH doomed AS (
    SELECT e.id
    FROM notify_setting_events e
    WHERE (
        EXISTS (
          SELECT 1 FROM channels c
          WHERE c.deleted AND e.scope_kind = 'peer'
            AND e.peer_type = 'channel' AND e.peer_id = c.id
        )
        OR (
          e.event_date < $1
          AND EXISTS (
            SELECT 1
            FROM notify_setting_events newer
            WHERE newer.owner_user_id = e.owner_user_id
              AND newer.scope_kind = e.scope_kind
              AND newer.peer_type = e.peer_type
              AND newer.peer_id = e.peer_id
              AND newer.topic_id = e.topic_id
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
DELETE FROM notify_setting_events e
USING doomed d
WHERE e.id = d.id`, before, limit)
	if err != nil {
		return 0, fmt.Errorf("compact expired notify setting events: %w", err)
	}
	return int(tag.RowsAffected()), nil
}
