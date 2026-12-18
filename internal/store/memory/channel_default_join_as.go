package memory

import (
	"context"

	"telesrv/internal/domain"
)

func (s *ChannelStore) SaveDefaultGroupCallJoinAs(_ context.Context, userID, channelID int64, peer domain.Peer) error {
	if userID <= 0 || channelID <= 0 || (peer.Type != domain.PeerTypeUser && peer.Type != domain.PeerTypeChannel) || peer.ID <= 0 {
		return domain.ErrChannelInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	channel, ok := s.channels[channelID]
	if !ok || channel.Deleted {
		return domain.ErrChannelInvalid
	}
	if s.defaultJoinAs == nil {
		s.defaultJoinAs = make(map[channelDefaultJoinAsKey]domain.Peer)
	}
	s.defaultJoinAs[channelDefaultJoinAsKey{userID: userID, channelID: channelID}] = peer
	return nil
}

func (s *ChannelStore) GetDefaultGroupCallJoinAs(_ context.Context, userID, channelID int64) (domain.Peer, bool, error) {
	if userID <= 0 || channelID <= 0 {
		return domain.Peer{}, false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	peer, ok := s.defaultJoinAs[channelDefaultJoinAsKey{userID: userID, channelID: channelID}]
	return peer, ok, nil
}
