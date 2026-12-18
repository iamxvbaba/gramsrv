package rpc

import (
	"context"
	"errors"
	"time"

	"telesrv/internal/domain"
)

// botAPIChatError maps the channel business errors onto the Bot API markers the
// HTTP gateway recognises, so a denied admin action is not flattened to
// BAD_REQUEST.
func botAPIChatError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, domain.ErrChannelAdminRequired):
		return errors.New("CHAT_ADMIN_REQUIRED")
	case errors.Is(err, domain.ErrChannelWriteForbidden):
		return errors.New("CHAT_WRITE_FORBIDDEN")
	case errors.Is(err, domain.ErrUserNotParticipant):
		return errors.New("USER_NOT_PARTICIPANT")
	case errors.Is(err, domain.ErrChannelPrivate), errors.Is(err, domain.ErrChannelInvalid):
		return errors.New("CHAT_ID_INVALID")
	case errors.Is(err, domain.ErrChannelTitleInvalid):
		return errors.New("CHAT_TITLE_INVALID")
	case errors.Is(err, domain.ErrChannelUserCreator):
		return errors.New("USER_ID_INVALID")
	case errors.Is(err, domain.ErrMegagroupIDInvalid):
		return errors.New("CHAT_ID_INVALID")
	case errors.Is(err, domain.ErrChatPublicRequired):
		return errors.New("CHAT_PUBLIC_REQUIRED")
	case errors.Is(err, domain.ErrChatDiscussionUnallowed):
		return errors.New("CHAT_DISCUSSION_UNALLOWED")
	case errors.Is(err, domain.ErrChannelRightForbidden):
		return errors.New("RIGHT_FORBIDDEN")
	case errors.Is(err, domain.ErrChannelNotModified):
		return errors.New("CHAT_NOT_MODIFIED")
	case errors.Is(err, domain.ErrMessageIDInvalid):
		return errors.New("MESSAGE_ID_INVALID")
	case errors.Is(err, domain.ErrChannelForumMissing):
		return errors.New("MESSAGE_THREAD_ID_INVALID")
	}
	return err
}

func botAPIRequireChannelPeer(chatID int64) (int64, bool) {
	peer, ok := botAPIPeerFromChatID(chatID)
	if !ok || peer.Type != domain.PeerTypeChannel || peer.ID <= 0 {
		return 0, false
	}
	return peer.ID, true
}

func (r *Router) BotAPIGetChatChannel(ctx context.Context, botID, chatID int64) (domain.ChannelView, error) {
	channelID, ok := botAPIRequireChannelPeer(chatID)
	if r == nil || r.deps.Channels == nil || botID == 0 || !ok {
		return domain.ChannelView{}, errors.New("CHAT_ID_INVALID")
	}
	view, err := r.deps.Channels.GetChannel(ctx, botID, channelID)
	if err != nil {
		return domain.ChannelView{}, botAPIChatError(err)
	}
	return view, nil
}

func (r *Router) BotAPIGetChatUser(ctx context.Context, botID, userID int64) (domain.User, error) {
	if r == nil || r.deps.Users == nil || botID == 0 || userID <= 0 {
		return domain.User{}, errors.New("CHAT_ID_INVALID")
	}
	user, found, err := r.deps.Users.ByID(ctx, botID, userID)
	if err != nil {
		return domain.User{}, err
	}
	if !found {
		return domain.User{}, errors.New("CHAT_ID_INVALID")
	}
	return user, nil
}

// botAPIChatViewer returns the acting bot's own channel membership so the Bot API
// layer can project can_be_edited accurately. Missing membership yields a zero
// member (no edit rights).
func (r *Router) botAPIChatViewer(ctx context.Context, botID, channelID int64) domain.ChannelMember {
	if r == nil || r.deps.Channels == nil {
		return domain.ChannelMember{}
	}
	member, err := r.deps.Channels.GetParticipant(ctx, botID, channelID, botID)
	if err != nil {
		return domain.ChannelMember{}
	}
	return member
}

func (r *Router) BotAPIGetChatMember(ctx context.Context, botID, chatID, userID int64) (domain.Channel, domain.ChannelMember, domain.ChannelMember, domain.User, error) {
	channelID, ok := botAPIRequireChannelPeer(chatID)
	if r == nil || r.deps.Channels == nil || botID == 0 || !ok || userID <= 0 {
		return domain.Channel{}, domain.ChannelMember{}, domain.ChannelMember{}, domain.User{}, errors.New("CHAT_ID_INVALID")
	}
	view, err := r.deps.Channels.GetChannel(ctx, botID, channelID)
	if err != nil {
		return domain.Channel{}, domain.ChannelMember{}, domain.ChannelMember{}, domain.User{}, botAPIChatError(err)
	}
	member, err := r.deps.Channels.GetParticipant(ctx, botID, channelID, userID)
	if err != nil {
		return domain.Channel{}, domain.ChannelMember{}, domain.ChannelMember{}, domain.User{}, botAPIChatError(err)
	}
	var user domain.User
	if r.deps.Users != nil {
		if resolved, found, err := r.deps.Users.ByID(ctx, botID, userID); err == nil && found {
			user = resolved
		}
	}
	return view.Channel, member, r.botAPIChatViewer(ctx, botID, channelID), user, nil
}

func (r *Router) BotAPIGetChatAdministrators(ctx context.Context, botID, chatID int64) (domain.Channel, domain.ChannelMember, []domain.ChannelMember, []domain.User, error) {
	channelID, ok := botAPIRequireChannelPeer(chatID)
	if r == nil || r.deps.Channels == nil || botID == 0 || !ok {
		return domain.Channel{}, domain.ChannelMember{}, nil, nil, errors.New("CHAT_ID_INVALID")
	}
	view, err := r.deps.Channels.GetChannel(ctx, botID, channelID)
	if err != nil {
		return domain.Channel{}, domain.ChannelMember{}, nil, nil, botAPIChatError(err)
	}
	list, err := r.deps.Channels.GetParticipants(ctx, botID, channelID, domain.ChannelParticipantsFilter{Kind: domain.ChannelParticipantsAdmins}, 0, 200)
	if err != nil {
		return domain.Channel{}, domain.ChannelMember{}, nil, nil, botAPIChatError(err)
	}
	return view.Channel, r.botAPIChatViewer(ctx, botID, channelID), list.Participants, list.Users, nil
}

func (r *Router) BotAPIGetChatMemberCount(ctx context.Context, botID, chatID int64) (int, error) {
	channelID, ok := botAPIRequireChannelPeer(chatID)
	if r == nil || r.deps.Channels == nil || botID == 0 || !ok {
		return 0, errors.New("CHAT_ID_INVALID")
	}
	view, err := r.deps.Channels.GetChannel(ctx, botID, channelID)
	if err != nil {
		return 0, botAPIChatError(err)
	}
	return view.Channel.ParticipantsCount, nil
}

func (r *Router) BotAPIGetUserProfilePhotos(ctx context.Context, botID, userID int64, offset, limit int) ([]domain.Photo, int, error) {
	if r == nil || r.deps.Users == nil || r.deps.Files == nil || botID == 0 || userID <= 0 {
		return nil, 0, errors.New("USER_ID_INVALID")
	}
	target, found, err := r.deps.Users.ByID(ctx, botID, userID)
	if err != nil {
		return nil, 0, err
	}
	if !found || target.ID == 0 {
		return nil, 0, errors.New("USER_ID_INVALID")
	}
	if offset < 0 {
		return nil, 0, errors.New("OFFSET_INVALID")
	}
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	if target.Deleted {
		return []domain.Photo{}, 0, nil
	}
	if target.ID != botID {
		if r.deps.Privacy == nil {
			// Fail closed when privacy evaluation is not wired, mirroring
			// photos.getUserPhotos: a bot must not bypass hidden profile photos
			// because the dependency is missing.
			return []domain.Photo{}, 0, nil
		}
		allowed, err := r.deps.Privacy.CanSee(ctx, target.ID, botID, domain.PrivacyKeyProfilePhoto)
		if err != nil {
			return nil, 0, err
		}
		if !allowed {
			return []domain.Photo{}, 0, nil
		}
	}
	photos, total, err := r.deps.Files.GetProfilePhotos(ctx, domain.PeerTypeUser, userID, offset, limit, 0)
	if err != nil {
		return nil, 0, err
	}
	return photos, total, nil
}

func (r *Router) BotAPIGetUserChatBoosts(ctx context.Context, botID, chatID, userID int64) (domain.PremiumBoostList, error) {
	channelID, ok := botAPIRequireChannelPeer(chatID)
	if r == nil || r.deps.Channels == nil || botID == 0 || !ok || userID <= 0 {
		return domain.PremiumBoostList{}, errors.New("CHAT_ID_INVALID")
	}
	list, err := r.deps.Channels.GetPremiumUserBoosts(ctx, botID, channelID, userID, int(time.Now().Unix()))
	if err != nil {
		return domain.PremiumBoostList{}, botAPIChatError(err)
	}
	return list, nil
}

func (r *Router) BotAPILeaveChat(ctx context.Context, botID, chatID int64) error {
	peer, ok := botAPIPeerFromChatID(chatID)
	if r == nil || r.deps.Channels == nil || botID == 0 || !ok {
		return errors.New("CHAT_ID_INVALID")
	}
	if peer.Type != domain.PeerTypeChannel {
		// Leaving a private chat is a no-op; the bot is a participant by definition.
		return nil
	}
	_, _, err := r.applyChannelLeave(ctx, botID, peer.ID)
	return botAPIChatError(err)
}

func (r *Router) BotAPISetChatTitle(ctx context.Context, botID, chatID int64, title string) error {
	channelID, ok := botAPIRequireChannelPeer(chatID)
	if r == nil || r.deps.Channels == nil || botID == 0 || !ok {
		return errors.New("CHAT_ID_INVALID")
	}
	_, _, err := r.applyChannelEditTitle(ctx, botID, channelID, title)
	return botAPIChatError(err)
}

func (r *Router) BotAPISetChatDescription(ctx context.Context, botID, chatID int64, description string) error {
	channelID, ok := botAPIRequireChannelPeer(chatID)
	if r == nil || r.deps.Channels == nil || botID == 0 || !ok {
		return errors.New("CHAT_ID_INVALID")
	}
	_, err := r.applyChannelEditAbout(ctx, botID, channelID, description)
	return botAPIChatError(err)
}

func (r *Router) BotAPISetChatPhoto(ctx context.Context, botID, chatID int64, file domain.BotAPIFileInput) error {
	channelID, ok := botAPIRequireChannelPeer(chatID)
	if r == nil || r.deps.Channels == nil || r.deps.Files == nil || botID == 0 || !ok {
		return errors.New("CHAT_ID_INVALID")
	}
	// Check the change-info right before deriving/fetching an avatar, so an
	// unauthorized bot cannot force upload or remote-fetch work.
	if _, err := r.deps.Channels.GetChannelForChangeInfo(ctx, botID, channelID); err != nil {
		return botAPIChatError(err)
	}
	var (
		photo domain.Photo
		err   error
	)
	switch {
	case len(file.Bytes) > 0:
		photo, err = r.deps.Files.CreatePhotoFromBytes(ctx, file.Bytes)
	case file.RemoteURL != "":
		photo, err = r.deps.Files.CreatePhotoFromURL(ctx, file.RemoteURL)
	default:
		return errors.New("FILE_ID_INVALID")
	}
	if err != nil {
		return botAPIChatError(err)
	}
	_, _, err = r.applyChannelEditPhoto(ctx, botID, channelID, &photo)
	return botAPIChatError(err)
}

func (r *Router) BotAPIDeleteChatPhoto(ctx context.Context, botID, chatID int64) error {
	channelID, ok := botAPIRequireChannelPeer(chatID)
	if r == nil || r.deps.Channels == nil || botID == 0 || !ok {
		return errors.New("CHAT_ID_INVALID")
	}
	_, err := r.applyChannelDeletePhoto(ctx, botID, channelID)
	return botAPIChatError(err)
}

func (r *Router) BotAPIPinChatMessage(ctx context.Context, botID, chatID int64, messageID int, silent bool) error {
	return r.botAPISetPinned(ctx, botID, chatID, messageID, true, silent)
}

func (r *Router) BotAPIUnpinChatMessage(ctx context.Context, botID, chatID int64, messageID int) error {
	return r.botAPISetPinned(ctx, botID, chatID, messageID, false, false)
}

func (r *Router) botAPISetPinned(ctx context.Context, botID, chatID int64, messageID int, pinned, silent bool) error {
	peer, ok := botAPIPeerFromChatID(chatID)
	if r == nil || botID == 0 || !ok || messageID <= 0 {
		return errors.New("CHAT_ID_INVALID")
	}
	date := int(time.Now().Unix())
	if peer.Type == domain.PeerTypeChannel {
		if r.deps.Channels == nil {
			return errors.New("CHAT_ID_INVALID")
		}
		_, _, err := r.applyChannelSetPinned(ctx, botID, peer.ID, messageID, pinned, silent)
		return botAPIChatError(err)
	}
	if r.deps.Messages == nil {
		return errors.New("CHAT_ID_INVALID")
	}
	_, err := r.deps.Messages.PinPrivateMessage(ctx, botID, domain.PinPrivateMessageRequest{
		OwnerUserID: botID, Peer: peer, MessageID: messageID, Pinned: pinned, Silent: silent, Date: date,
	})
	return botAPIChatError(err)
}

func (r *Router) BotAPIUnpinAllChatMessages(ctx context.Context, botID, chatID int64) error {
	peer, ok := botAPIPeerFromChatID(chatID)
	if r == nil || botID == 0 || !ok {
		return errors.New("CHAT_ID_INVALID")
	}
	date := int(time.Now().Unix())
	if peer.Type == domain.PeerTypeChannel {
		if r.deps.Channels == nil {
			return errors.New("CHAT_ID_INVALID")
		}
		_, err := r.applyChannelUnpinAll(ctx, botID, peer.ID)
		if errors.Is(err, domain.ErrChannelNotModified) {
			return nil
		}
		return botAPIChatError(err)
	}
	if r.deps.Messages == nil {
		return errors.New("CHAT_ID_INVALID")
	}
	_, err := r.deps.Messages.UnpinAllPrivateMessages(ctx, botID, domain.UnpinAllPrivateMessagesRequest{OwnerUserID: botID, Peer: peer, Date: date})
	return botAPIChatError(err)
}

func (r *Router) BotAPIBanChatMember(ctx context.Context, botID, chatID, userID int64, untilDate int64, revoke bool) error {
	channelID, ok := botAPIRequireChannelPeer(chatID)
	if r == nil || r.deps.Channels == nil || botID == 0 || !ok || userID <= 0 {
		return errors.New("CHAT_ID_INVALID")
	}
	if userID == botID {
		return errors.New("USER_ID_INVALID")
	}
	// Prove both the ban (BanUsers / not the creator) and the revoke
	// (DeleteMessages) are allowed before deleting anything: the revoke loop is
	// irreversible, so a later EditBanned failure must not be able to leave
	// destroyed messages behind.
	if err := r.botAPIPrecheckBan(ctx, botID, channelID, userID, revoke); err != nil {
		return err
	}
	if revoke {
		const maxHistoryPages = 1000
		for page := 0; page < maxHistoryPages; page++ {
			res, err := r.applyDeleteChannelParticipantHistoryPage(ctx, botID, channelID, userID)
			if err != nil {
				if errors.Is(err, domain.ErrUserNotParticipant) {
					break
				}
				return botAPIChatError(err)
			}
			if res.Offset == 0 {
				break
			}
		}
	}
	rights := domain.ChannelBannedRights{ViewMessages: true, SendMessages: true, SendPlain: true, SendMedia: true}
	if untilDate > 0 && untilDate <= 2147483647 {
		rights.UntilDate = int(untilDate)
	}
	_, _, err := r.applyChannelEditBanned(ctx, botID, channelID, domain.Peer{Type: domain.PeerTypeUser, ID: userID}, rights)
	return botAPIChatError(err)
}

// botAPIPrecheckBan mirrors the store's EditBanned authorization (actor must be
// creator or admin with BanUsers; the creator cannot be banned) and, when
// revoke_messages is requested, the DeleteParticipantHistory requirement (actor
// must be creator or admin with DeleteMessages). The store still re-checks both
// in its own transaction; this only prevents destructive work from running when
// the final mutation would be refused.
func (r *Router) botAPIPrecheckBan(ctx context.Context, botID, channelID, targetID int64, revoke bool) error {
	view, err := r.deps.Channels.GetChannel(ctx, botID, channelID)
	if err != nil {
		return botAPIChatError(err)
	}
	if targetID == view.Channel.CreatorUserID {
		return errors.New("USER_ID_INVALID")
	}
	creator := view.Self.Role == domain.ChannelRoleCreator || view.Channel.CreatorUserID == botID
	canBan := creator || (view.Self.Role == domain.ChannelRoleAdmin && view.Self.AdminRights.BanUsers)
	if !canBan {
		return errors.New("CHAT_ADMIN_REQUIRED")
	}
	if revoke {
		canDelete := creator || (view.Self.Role == domain.ChannelRoleAdmin && view.Self.AdminRights.DeleteMessages)
		if !canDelete {
			return errors.New("CHAT_ADMIN_REQUIRED")
		}
	}
	return nil
}

func (r *Router) BotAPIUnbanChatMember(ctx context.Context, botID, chatID, userID int64, onlyIfBanned bool) error {
	channelID, ok := botAPIRequireChannelPeer(chatID)
	if r == nil || r.deps.Channels == nil || botID == 0 || !ok || userID <= 0 {
		return errors.New("CHAT_ID_INVALID")
	}
	if onlyIfBanned {
		member, err := r.deps.Channels.GetParticipant(ctx, botID, channelID, userID)
		if errors.Is(err, domain.ErrUserNotParticipant) {
			return nil
		}
		if err != nil {
			return botAPIChatError(err)
		}
		if member.Status != domain.ChannelMemberBanned && member.Status != domain.ChannelMemberKicked {
			return nil
		}
	}
	_, _, err := r.applyChannelEditBanned(ctx, botID, channelID, domain.Peer{Type: domain.PeerTypeUser, ID: userID}, domain.ChannelBannedRights{})
	return botAPIChatError(err)
}

func (r *Router) BotAPIRestrictChatMember(ctx context.Context, botID, chatID, userID int64, permissions domain.ChannelBannedRights, untilDate int) error {
	channelID, ok := botAPIRequireChannelPeer(chatID)
	if r == nil || r.deps.Channels == nil || botID == 0 || !ok || userID <= 0 {
		return errors.New("CHAT_ID_INVALID")
	}
	if untilDate > 0 && untilDate <= 2147483647 {
		permissions.UntilDate = untilDate
	}
	_, _, err := r.applyChannelEditBanned(ctx, botID, channelID, domain.Peer{Type: domain.PeerTypeUser, ID: userID}, permissions)
	return botAPIChatError(err)
}

func (r *Router) BotAPIPromoteChatMember(ctx context.Context, botID, chatID, userID int64, rights domain.ChannelAdminRights) error {
	channelID, ok := botAPIRequireChannelPeer(chatID)
	if r == nil || r.deps.Channels == nil || botID == 0 || !ok || userID <= 0 {
		return errors.New("CHAT_ID_INVALID")
	}
	if userID == botID {
		return errors.New("USER_ID_INVALID")
	}
	_, _, err := r.applyChannelEditAdmin(ctx, botID, channelID, userID, rights, false, "")
	return botAPIChatError(err)
}

func (r *Router) BotAPISetChatPermissions(ctx context.Context, botID, chatID int64, permissions domain.ChannelBannedRights) error {
	channelID, ok := botAPIRequireChannelPeer(chatID)
	if r == nil || r.deps.Channels == nil || botID == 0 || !ok {
		return errors.New("CHAT_ID_INVALID")
	}
	_, _, err := r.applyChannelDefaultBannedRights(ctx, botID, channelID, permissions)
	return botAPIChatError(err)
}
