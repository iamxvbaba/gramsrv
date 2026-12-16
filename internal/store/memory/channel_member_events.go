package memory

import "telesrv/internal/domain"

func (s *ChannelStore) appendChannelMemberJoinLocked(channelID, userID int64, date int, source domain.ChannelMemberSource, inviterUserID int64, inviteHash string) {
	if channelID == 0 || userID == 0 {
		return
	}
	source = domain.NormalizeChannelMemberSource(source)
	if inviterUserID == userID {
		inviterUserID = 0
	}
	s.memberEvents[channelID] = append(s.memberEvents[channelID], domain.ChannelMemberEvent{
		ChannelID:     channelID,
		UserID:        userID,
		Date:          date,
		Type:          domain.ChannelMemberEventJoin,
		Source:        source,
		InviterUserID: inviterUserID,
		InviteHash:    inviteHash,
	})
}

func (s *ChannelStore) appendChannelMemberExitLocked(channelID, userID int64, date int, eventType domain.ChannelMemberEventType) {
	if channelID == 0 || userID == 0 || !eventType.IsExit() {
		return
	}
	s.memberEvents[channelID] = append(s.memberEvents[channelID], domain.ChannelMemberEvent{
		ChannelID: channelID,
		UserID:    userID,
		Date:      date,
		Type:      eventType,
		Source:    domain.ChannelMemberSourceUnknown,
	})
}
