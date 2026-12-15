package botapi

import (
	"encoding/json"
	"errors"
	"strings"

	"telesrv/internal/domain"
)

// botAPIChannelChatIDBase mirrors the MTProto<->Bot API chat id offset used by
// botAPIPeerFromChatID in the rpc package: a supergroup/channel with id C is
// addressed as -1000000000000 - C.
const botAPIChannelChatIDBase int64 = 1000000000000

// botAPIChannelChatID converts a channel/supergroup id into a Bot API chat id.
func botAPIChannelChatID(channelID int64) int64 {
	return -botAPIChannelChatIDBase - channelID
}

// apiPrivateChat projects a user into the Bot API Chat object of a private chat.
func apiPrivateChat(u domain.User) map[string]any {
	out := map[string]any{"id": u.ID, "type": "private"}
	if strings.TrimSpace(u.FirstName) != "" {
		out["first_name"] = u.FirstName
	}
	if u.LastName != "" {
		out["last_name"] = u.LastName
	}
	if u.Username != "" {
		out["username"] = u.Username
	}
	return out
}

// apiChannelChat projects a channel/supergroup into a full Bot API Chat object.
func apiChannelChat(channel domain.Channel) map[string]any {
	chatType := "channel"
	if channel.Megagroup || !channel.Broadcast {
		chatType = "supergroup"
	}
	out := map[string]any{
		"id":   botAPIChannelChatID(channel.ID),
		"type": chatType,
	}
	if channel.Title != "" {
		out["title"] = channel.Title
	}
	if channel.Username != "" {
		out["username"] = channel.Username
	}
	if channel.Forum {
		out["is_forum"] = true
	}
	if channel.NoForwards {
		out["has_protected_content"] = true
	}
	if channel.SlowmodeSeconds > 0 {
		out["slow_mode_delay"] = channel.SlowmodeSeconds
	}
	out["permissions"] = apiChatPermissions(channel.DefaultBannedRights)
	return out
}

// apiChatPermissions converts the domain banned-rights set (where true means the
// action is forbidden) into the Bot API ChatPermissions object (where true means
// the action is allowed). The coarse SendMessages/SendMedia flags block their
// whole class, mirroring ChannelBannedRightsBlockMessage.
func apiChatPermissions(banned domain.ChannelBannedRights) map[string]any {
	allow := func(blocked bool) bool { return !blocked && !banned.SendMessages }
	return map[string]any{
		"can_send_messages":         allow(banned.SendPlain),
		"can_send_audios":           allow(banned.SendAudios || banned.SendMedia),
		"can_send_documents":        allow(banned.SendDocs || banned.SendMedia),
		"can_send_photos":           allow(banned.SendPhotos || banned.SendMedia),
		"can_send_videos":           allow(banned.SendVideos || banned.SendMedia),
		"can_send_video_notes":      allow(banned.SendRoundvideos || banned.SendMedia),
		"can_send_voice_notes":      allow(banned.SendVoices || banned.SendMedia),
		"can_send_polls":            allow(banned.SendPolls || banned.SendMedia),
		"can_send_other_messages":   allow(banned.SendInline || banned.SendGifs || banned.SendStickers || banned.SendGames || banned.SendMedia),
		"can_add_web_page_previews": allow(banned.EmbedLinks),
		"can_change_info":           !banned.ChangeInfo,
		"can_invite_users":          !banned.InviteUsers,
		"can_pin_messages":          !banned.PinMessages,
		"can_manage_topics":         !banned.ManageTopics,
		"can_send_reactions":        allow(banned.SendReactions),
	}
}

// apiChatAdministratorRights converts domain admin rights into the Bot API
// ChatMemberAdministrator rights fields.
func apiChatAdministratorRightsMap(rights domain.ChannelAdminRights) map[string]any {
	return map[string]any{
		"is_anonymous":               rights.Anonymous,
		"can_manage_chat":            rights.ManageChat,
		"can_delete_messages":        rights.DeleteMessages,
		"can_manage_video_chats":     rights.ManageCall,
		"can_restrict_members":       rights.BanUsers,
		"can_promote_members":        rights.AddAdmins,
		"can_change_info":            rights.ChangeInfo,
		"can_invite_users":           rights.InviteUsers,
		"can_post_stories":           rights.PostStories,
		"can_edit_stories":           rights.EditStories,
		"can_delete_stories":         rights.DeleteStories,
		"can_post_messages":          rights.PostMessages,
		"can_edit_messages":          rights.EditMessages,
		"can_pin_messages":           rights.PinMessages,
		"can_manage_topics":          rights.ManageTopics,
		"can_manage_direct_messages": rights.ManageDirectMessages,
	}
}

// domainAdminRightsFromAPI converts the Bot API administrator-rights fields into
// domain admin rights.
func domainAdminRightsFromAPI(in apiChatAdministratorRights) domain.ChannelAdminRights {
	return domain.ChannelAdminRights{
		Anonymous:            in.IsAnonymous,
		ManageChat:           in.CanManageChat,
		DeleteMessages:       in.CanDeleteMessages,
		ManageCall:           in.CanManageVideoChats,
		BanUsers:             in.CanRestrictMembers,
		AddAdmins:            in.CanPromoteMembers,
		ChangeInfo:           in.CanChangeInfo,
		InviteUsers:          in.CanInviteUsers,
		PostStories:          in.CanPostStories,
		EditStories:          in.CanEditStories,
		DeleteStories:        in.CanDeleteStories,
		PostMessages:         in.CanPostMessages,
		EditMessages:         in.CanEditMessages,
		PinMessages:          in.CanPinMessages,
		ManageTopics:         in.CanManageTopics,
		ManageDirectMessages: in.CanManageDirectMessages,
	}
}

// parseAPIChatPermissions decodes a required Bot API ChatPermissions object into
// the domain banned-rights set (permission true => not banned). Fields absent
// from the JSON are treated as false => banned, matching Telegram's "unspecified
// means not allowed" rule. An empty/omitted object is rejected rather than
// silently clearing restrictions.
func parseAPIChatPermissions(raw string) (domain.ChannelBannedRights, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return domain.ChannelBannedRights{}, errors.New("PERMISSIONS_INVALID")
	}
	var payload struct {
		SendMessages       *bool `json:"can_send_messages"`
		SendAudios         *bool `json:"can_send_audios"`
		SendDocuments      *bool `json:"can_send_documents"`
		SendPhotos         *bool `json:"can_send_photos"`
		SendVideos         *bool `json:"can_send_videos"`
		SendVideoNotes     *bool `json:"can_send_video_notes"`
		SendVoiceNotes     *bool `json:"can_send_voice_notes"`
		SendPolls          *bool `json:"can_send_polls"`
		SendOtherMessages  *bool `json:"can_send_other_messages"`
		AddWebPagePreviews *bool `json:"can_add_web_page_previews"`
		ChangeInfo         *bool `json:"can_change_info"`
		InviteUsers        *bool `json:"can_invite_users"`
		PinMessages        *bool `json:"can_pin_messages"`
		ManageTopics       *bool `json:"can_manage_topics"`
		SendReactions      *bool `json:"can_send_reactions"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return domain.ChannelBannedRights{}, errors.New("PERMISSIONS_INVALID")
	}
	allowed := func(v *bool) bool { return v != nil && *v }
	other := !allowed(payload.SendOtherMessages)
	return domain.ChannelBannedRights{
		// Plain text is gated by SendPlain; SendMessages is the legacy coarse
		// all-messages flag and would also block media sends, so it stays false.
		SendPlain:       !allowed(payload.SendMessages),
		SendAudios:      !allowed(payload.SendAudios),
		SendDocs:        !allowed(payload.SendDocuments),
		SendPhotos:      !allowed(payload.SendPhotos),
		SendVideos:      !allowed(payload.SendVideos),
		SendRoundvideos: !allowed(payload.SendVideoNotes),
		SendVoices:      !allowed(payload.SendVoiceNotes),
		SendPolls:       !allowed(payload.SendPolls),
		SendInline:      other,
		SendGifs:        other,
		SendStickers:    other,
		SendGames:       other,
		EmbedLinks:      !allowed(payload.AddWebPagePreviews),
		ChangeInfo:      !allowed(payload.ChangeInfo),
		InviteUsers:     !allowed(payload.InviteUsers),
		PinMessages:     !allowed(payload.PinMessages),
		ManageTopics:    !allowed(payload.ManageTopics),
		// Bot API does not express reactions in older payloads; only ban them
		// when explicitly denied.
		SendReactions: payload.SendReactions != nil && !*payload.SendReactions,
	}, nil
}

// apiChatMember projects a channel member into the correct ChatMember variant.
// canEdit reflects whether the requesting bot may edit an administrator's rights.
func apiChatMember(member domain.ChannelMember, users map[int64]domain.User, canEdit bool) map[string]any {
	user := users[member.UserID]
	if user.ID == 0 {
		user = domain.User{ID: member.UserID}
	}
	out := map[string]any{"user": apiUser(user)}
	switch {
	case member.Role == domain.ChannelRoleCreator:
		out["status"] = "creator"
		out["is_anonymous"] = member.AdminRights.Anonymous
		if member.Rank != "" {
			out["custom_title"] = member.Rank
		}
	case member.Role == domain.ChannelRoleAdmin:
		out["status"] = "administrator"
		for k, v := range apiChatAdministratorRightsMap(member.AdminRights) {
			out[k] = v
		}
		out["can_be_edited"] = canEdit
		if member.Rank != "" {
			out["custom_title"] = member.Rank
		}
	case member.Status == domain.ChannelMemberBanned || member.Status == domain.ChannelMemberKicked:
		out["status"] = "kicked"
		out["until_date"] = member.BannedRights.UntilDate
	case member.Status == domain.ChannelMemberLeft:
		out["status"] = "left"
		out["is_member"] = false
	case member.BannedRights != (domain.ChannelBannedRights{}):
		out["status"] = "restricted"
		out["is_member"] = member.Status == domain.ChannelMemberActive
		out["permissions"] = apiChatPermissions(member.BannedRights)
		out["until_date"] = member.BannedRights.UntilDate
	default:
		out["status"] = "member"
	}
	return out
}

// canEditAdmin reports whether viewer may edit member's administrator rights.
func canEditAdmin(viewer, member domain.ChannelMember) bool {
	if member.Role != domain.ChannelRoleAdmin {
		return false
	}
	if viewer.Role == domain.ChannelRoleCreator {
		return true
	}
	return viewer.Role == domain.ChannelRoleAdmin && viewer.AdminRights.AddAdmins && viewer.UserID != member.UserID
}
