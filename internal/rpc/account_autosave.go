package rpc

import (
	"context"
	"errors"

	"github.com/iamxvbaba/td/tg"

	"telesrv/internal/domain"
)

func domainAutoSaveSettings(in tg.AutoSaveSettings) domain.AutoSaveSettings {
	out := domain.AutoSaveSettings{Photos: in.Photos, Videos: in.Videos}
	if value, ok := in.GetVideoMaxSize(); ok && value > 0 {
		out.VideoMaxSize = value
	}
	return out.Normalize()
}

func tgAutoSaveSettings(in domain.AutoSaveSettings) tg.AutoSaveSettings {
	in = in.Normalize()
	out := tg.AutoSaveSettings{Photos: in.Photos, Videos: in.Videos}
	if in.VideoMaxSize > 0 {
		out.SetVideoMaxSize(in.VideoMaxSize)
	}
	return out
}

func (r *Router) onAccountGetAutoSaveSettings(ctx context.Context) (*tg.AccountAutoSaveSettings, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	settings, err := r.cachedAccountSettings(ctx, userID)
	if err != nil {
		return nil, internalErr()
	}
	autoSave := domain.NormalizeAutoSaveSettings(settings.AutoSave)
	out := &tg.AccountAutoSaveSettings{
		UsersSettings:      tgAutoSaveSettings(autoSave.Users),
		ChatsSettings:      tgAutoSaveSettings(autoSave.Chats),
		BroadcastsSettings: tgAutoSaveSettings(autoSave.Broadcasts),
		Exceptions:         make([]tg.AutoSaveException, 0, len(autoSave.Exceptions)),
	}
	userIDs := make([]int64, 0)
	channelIDs := make([]int64, 0)
	for _, exception := range autoSave.Exceptions {
		peer := tgPeer(exception.Peer)
		if peer == nil {
			continue
		}
		out.Exceptions = append(out.Exceptions, tg.AutoSaveException{
			Peer:     peer,
			Settings: tgAutoSaveSettings(exception.Settings),
		})
		switch exception.Peer.Type {
		case domain.PeerTypeUser:
			userIDs = append(userIDs, exception.Peer.ID)
		case domain.PeerTypeChannel:
			channelIDs = append(channelIDs, exception.Peer.ID)
		}
	}
	if len(userIDs) > 0 {
		out.Users = r.tgUsersForIDs(ctx, userID, userIDs)
	}
	if len(channelIDs) > 0 {
		out.Chats = r.tgChatsForChannelIDs(ctx, userID, channelIDs)
	}
	r.applyPeerReadModels(ctx, userID, out.Users, out.Chats)
	return out, nil
}

func (r *Router) onAccountSaveAutoSaveSettings(ctx context.Context, req *tg.AccountSaveAutoSaveSettingsRequest) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if req == nil {
		return false, inputRequestInvalidErr()
	}
	var peer *domain.Peer
	if input, ok := req.GetPeer(); ok && input != nil {
		resolved, err := r.checkedDomainPeerFromInputPeer(ctx, userID, input)
		if err != nil {
			return false, err
		}
		if resolved.Type != domain.PeerTypeUser && resolved.Type != domain.PeerTypeChannel {
			return false, peerIDInvalidErr()
		}
		if err := r.validateAutoSaveExceptionPeer(ctx, userID, resolved); err != nil {
			return false, err
		}
		peer = &resolved
	}
	if svc, ok := r.accountSettingsSvc(); ok {
		saved, err := svc.SaveAutoSaveSettings(ctx, userID, req.Users, req.Chats, req.Broadcasts, peer, domainAutoSaveSettings(req.Settings))
		if err != nil {
			switch {
			case errors.Is(err, domain.ErrAutoSavePeerInvalid):
				return false, peerIDInvalidErr()
			case errors.Is(err, domain.ErrAutoSaveLimit):
				return false, limitInvalidErr()
			default:
				return false, internalErr()
			}
		}
		r.accountSettings.Store(userID, saved)
	}
	return true, nil
}

func (r *Router) validateAutoSaveExceptionPeer(ctx context.Context, userID int64, peer domain.Peer) error {
	switch peer.Type {
	case domain.PeerTypeUser:
		if peer.ID <= 0 || r.deps.Users == nil {
			return peerIDInvalidErr()
		}
		target, found, err := r.deps.Users.ByID(ctx, userID, peer.ID)
		if err != nil {
			return internalErr()
		}
		if !found || target.ID == 0 || target.Deleted {
			return peerIDInvalidErr()
		}
		return nil
	case domain.PeerTypeChannel:
		if peer.ID <= 0 || r.deps.Channels == nil {
			return peerIDInvalidErr()
		}
		if _, err := r.deps.Channels.ResolveChannel(ctx, userID, peer.ID); err != nil {
			return peerIDInvalidErr()
		}
		return nil
	default:
		return peerIDInvalidErr()
	}
}

func (r *Router) onAccountDeleteAutoSaveExceptions(ctx context.Context) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if svc, ok := r.accountSettingsSvc(); ok {
		saved, err := svc.DeleteAutoSaveExceptions(ctx, userID)
		if err != nil {
			return false, internalErr()
		}
		r.accountSettings.Store(userID, saved)
	}
	return true, nil
}
