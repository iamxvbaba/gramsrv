package postgres

import (
	"context"
	"fmt"
	"sort"

	"telesrv/internal/domain"
)

const pgUnreadPollVoteExists = `EXISTS (
  SELECT 1
  FROM polls p
  JOIN poll_votes pv ON pv.poll_id = p.poll_id
  WHERE p.poll_id = CASE
      WHEN (%[1]s #>> '{poll,id}') ~ '^[0-9]+$'
      THEN (%[1]s #>> '{poll,id}')::bigint
      ELSE 0
    END
    AND p.creator_user_id = %[2]s
    AND pv.vote_date > %[3]s
)`

// ListChannelUnreadPollVoteMessages directly queries the channel's poll
// messages that are authored by viewerUserID and have poll votes newer than
// filter.ReadDate, avoiding a bounded history scan in messages.getUnreadPollVotes.
func (s *ChannelStore) ListChannelUnreadPollVoteMessages(ctx context.Context, viewerUserID int64, filter domain.UnreadPollVotesFilter) (domain.ChannelHistory, error) {
	if viewerUserID == 0 || filter.Peer.Type != domain.PeerTypeChannel || filter.Peer.ID == 0 {
		return domain.ChannelHistory{}, domain.ErrChannelInvalid
	}
	channelID := filter.Peer.ID
	channel, member, _, err := s.getChannelForViewer(ctx, s.db, viewerUserID, channelID)
	if err != nil {
		return domain.ChannelHistory{}, err
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > domain.MaxGetMessageIDs {
		limit = domain.MaxGetMessageIDs
	}
	args := []any{channelID, viewerUserID, int32(filter.ReadDate)}
	base := `cm.channel_id = $1 AND NOT cm.deleted AND cm.media->>'kind' = 'poll' AND ` +
		fmt.Sprintf(pgUnreadPollVoteExists, "cm.media", "$2", "$3")
	if member.AvailableMinID > 0 {
		args = append(args, member.AvailableMinID)
		base += fmt.Sprintf(" AND cm.id > $%d", len(args))
	}
	if channel.Monoforum {
		if member.CanManageDirectMessages() {
			base += " AND cm.saved_peer_id = 0"
		} else {
			args = append(args, string(domain.PeerTypeUser), viewerUserID)
			base += fmt.Sprintf(" AND cm.saved_peer_type = $%d AND cm.saved_peer_id = $%d", len(args)-1, len(args))
		}
	}
	if filter.TopMsgID > 0 {
		args = append(args, filter.TopMsgID)
		base += " AND " + pgChannelTopicMatch("cm", fmt.Sprintf("$%d", len(args)))
	}
	if filter.MaxID > 0 {
		args = append(args, filter.MaxID)
		base += fmt.Sprintf(" AND cm.id <= $%d", len(args))
	}
	if filter.MinID > 0 {
		args = append(args, filter.MinID)
		base += fmt.Sprintf(" AND cm.id > $%d", len(args))
	}
	var total int
	if err := s.db.QueryRow(ctx, `SELECT count(*)::int FROM channel_messages cm WHERE `+base, args...).Scan(&total); err != nil {
		return domain.ChannelHistory{}, fmt.Errorf("count channel unread poll vote messages: %w", err)
	}
	out := domain.ChannelHistory{Channel: channel, Self: member, Count: total}
	if channel.Monoforum && channel.LinkedMonoforumID != 0 {
		if parent, parentErr := s.channelByID(ctx, s.db, channel.LinkedMonoforumID); parentErr == nil {
			out.Channels = append(out.Channels, parent)
		}
	}
	if limit <= 0 || total == 0 {
		return out, nil
	}
	queryIDs := func(where string, qargs []any, order string, lim int) ([]int, error) {
		if lim <= 0 {
			return nil, nil
		}
		qargs = append(qargs, lim)
		rows, err := s.db.Query(ctx, `SELECT cm.id FROM channel_messages cm WHERE `+where+
			` ORDER BY cm.id `+order+fmt.Sprintf(" LIMIT $%d", len(qargs)), qargs...)
		if err != nil {
			return nil, fmt.Errorf("list channel unread poll vote ids: %w", err)
		}
		defer rows.Close()
		ids := make([]int, 0, lim)
		for rows.Next() {
			var id int32
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			ids = append(ids, int(id))
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return ids, nil
	}
	addOffset := domain.ClampMessageHistoryAddOffset(filter.AddOffset)
	ids := make([]int, 0, limit)
	switch {
	case addOffset < 0 && addOffset+limit > 0:
		fwdLimit := min(-addOffset, limit)
		bwdLimit := limit + addOffset
		fwdArgs := append([]any{}, args...)
		fwdWhere := base
		if filter.OffsetID > 0 {
			fwdArgs = append(fwdArgs, filter.OffsetID)
			fwdWhere += fmt.Sprintf(" AND cm.id > $%d", len(fwdArgs))
		} else {
			fwdWhere += " AND false"
		}
		newer, err := queryIDs(fwdWhere, fwdArgs, "ASC", fwdLimit)
		if err != nil {
			return domain.ChannelHistory{}, err
		}
		bwdArgs := append([]any{}, args...)
		bwdWhere := base
		if filter.OffsetID > 0 {
			bwdArgs = append(bwdArgs, filter.OffsetID)
			bwdWhere += fmt.Sprintf(" AND cm.id <= $%d", len(bwdArgs))
		}
		older, err := queryIDs(bwdWhere, bwdArgs, "DESC", bwdLimit)
		if err != nil {
			return domain.ChannelHistory{}, err
		}
		ids = append(ids, newer...)
		ids = append(ids, older...)
	case addOffset < 0:
		fwdArgs := append([]any{}, args...)
		fwdWhere := base
		if filter.OffsetID > 0 {
			fwdArgs = append(fwdArgs, filter.OffsetID)
			fwdWhere += fmt.Sprintf(" AND cm.id > $%d", len(fwdArgs))
		} else {
			fwdWhere += " AND false"
		}
		newer, err := queryIDs(fwdWhere, fwdArgs, "ASC", limit)
		if err != nil {
			return domain.ChannelHistory{}, err
		}
		ids = append(ids, newer...)
	default:
		bwdArgs := append([]any{}, args...)
		bwdWhere := base
		if filter.OffsetID > 0 {
			bwdArgs = append(bwdArgs, filter.OffsetID)
			bwdWhere += fmt.Sprintf(" AND cm.id < $%d", len(bwdArgs))
		}
		older, err := queryIDs(bwdWhere, bwdArgs, "DESC", addOffset+limit)
		if err != nil {
			return domain.ChannelHistory{}, err
		}
		if addOffset >= len(older) {
			older = nil
		} else if addOffset > 0 {
			older = older[addOffset:]
		}
		if len(older) > limit {
			older = older[:limit]
		}
		ids = append(ids, older...)
	}
	if len(ids) == 0 {
		return out, nil
	}
	history, err := s.getChannelMessagesForMember(ctx, viewerUserID, channel, member, ids)
	if err != nil {
		return domain.ChannelHistory{}, err
	}
	history.Channels = append(out.Channels, history.Channels...)
	history.Count = total
	return history, nil
}

// ListUnreadPollVoteMessages directly queries private poll messages authored by
// userID with poll votes newer than filter.ReadDate.
func (s *MessageStore) ListUnreadPollVoteMessages(ctx context.Context, userID int64, filter domain.UnreadPollVotesFilter) (domain.MessageList, error) {
	if userID == 0 || filter.Peer.Type != domain.PeerTypeUser || filter.Peer.ID == 0 {
		return domain.MessageList{}, domain.ErrMessageIDInvalid
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > domain.MaxGetMessageIDs {
		limit = domain.MaxGetMessageIDs
	}
	args := []any{userID, filter.Peer.ID, int32(filter.ReadDate)}
	base := `mb.owner_user_id = $1 AND mb.peer_type = 'user' AND mb.peer_id = $2 AND NOT mb.deleted
  AND mb.media->>'kind' = 'poll' AND ` + fmt.Sprintf(pgUnreadPollVoteExists, "mb.media", "$1", "$3")
	if filter.MaxID > 0 {
		args = append(args, filter.MaxID)
		base += fmt.Sprintf(" AND mb.box_id < $%d", len(args))
	}
	if filter.MinID > 0 {
		args = append(args, filter.MinID)
		base += fmt.Sprintf(" AND mb.box_id > $%d", len(args))
	}
	var total int
	if err := s.db.QueryRow(ctx, `SELECT count(*)::int FROM message_boxes mb WHERE `+base, args...).Scan(&total); err != nil {
		return domain.MessageList{}, fmt.Errorf("count unread poll vote messages: %w", err)
	}
	out := domain.MessageList{Count: total}
	if total == 0 {
		return out, nil
	}
	queryIDs := func(where string, qargs []any, order string, lim, offset int) ([]int, error) {
		if lim <= 0 {
			return nil, nil
		}
		qargs = append(qargs, lim)
		query := `SELECT mb.box_id FROM message_boxes mb WHERE ` + where +
			` ORDER BY mb.box_id ` + order + fmt.Sprintf(" LIMIT $%d", len(qargs))
		if offset > 0 {
			qargs = append(qargs, offset)
			query += fmt.Sprintf(" OFFSET $%d", len(qargs))
		}
		rows, err := s.db.Query(ctx, query, qargs...)
		if err != nil {
			return nil, fmt.Errorf("list unread poll vote ids: %w", err)
		}
		defer rows.Close()
		ids := make([]int, 0, lim)
		for rows.Next() {
			var id int32
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			ids = append(ids, int(id))
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return ids, nil
	}
	addOffset := domain.ClampMessageHistoryAddOffset(filter.AddOffset)
	ids := make([]int, 0, limit)
	switch {
	case addOffset < 0 && addOffset+limit > 0:
		fwdLimit := min(-addOffset, limit)
		bwdLimit := limit + addOffset
		fwdArgs := append([]any{}, args...)
		fwdWhere := base
		if filter.OffsetID > 0 {
			fwdArgs = append(fwdArgs, filter.OffsetID)
			fwdWhere += fmt.Sprintf(" AND mb.box_id >= $%d", len(fwdArgs))
		} else {
			fwdWhere += " AND false"
		}
		newer, err := queryIDs(fwdWhere, fwdArgs, "ASC", fwdLimit, 0)
		if err != nil {
			return domain.MessageList{}, err
		}
		bwdArgs := append([]any{}, args...)
		bwdWhere := base
		if filter.OffsetID > 0 {
			bwdArgs = append(bwdArgs, filter.OffsetID)
			bwdWhere += fmt.Sprintf(" AND mb.box_id < $%d", len(bwdArgs))
		}
		older, err := queryIDs(bwdWhere, bwdArgs, "DESC", bwdLimit, 0)
		if err != nil {
			return domain.MessageList{}, err
		}
		ids = append(ids, newer...)
		ids = append(ids, older...)
	case addOffset < 0:
		fwdArgs := append([]any{}, args...)
		fwdWhere := base
		if filter.OffsetID > 0 {
			fwdArgs = append(fwdArgs, filter.OffsetID)
			fwdWhere += fmt.Sprintf(" AND mb.box_id >= $%d", len(fwdArgs))
		} else {
			fwdWhere += " AND false"
		}
		// Match private history forward pagination: skip the
		// GREATEST(-add_offset-limit, 0) rows before taking the page.
		skip := max(-addOffset-limit, 0)
		newer, err := queryIDs(fwdWhere, fwdArgs, "ASC", limit, skip)
		if err != nil {
			return domain.MessageList{}, err
		}
		ids = append(ids, newer...)
	default:
		bwdArgs := append([]any{}, args...)
		bwdWhere := base
		if filter.OffsetID > 0 {
			bwdArgs = append(bwdArgs, filter.OffsetID)
			bwdWhere += fmt.Sprintf(" AND mb.box_id < $%d", len(bwdArgs))
		}
		older, err := queryIDs(bwdWhere, bwdArgs, "DESC", addOffset+limit, 0)
		if err != nil {
			return domain.MessageList{}, err
		}
		if addOffset >= len(older) {
			older = nil
		} else if addOffset > 0 {
			older = older[addOffset:]
		}
		if len(older) > limit {
			older = older[:limit]
		}
		ids = append(ids, older...)
	}
	if len(ids) == 0 {
		return out, nil
	}
	// GetByIDs returns rows in the requested order; history pages are newest-first.
	sort.Sort(sort.Reverse(sort.IntSlice(ids)))
	list, err := s.GetByIDs(ctx, userID, ids)
	if err != nil {
		return domain.MessageList{}, err
	}
	list.Count = total
	return list, nil
}
