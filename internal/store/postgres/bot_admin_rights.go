package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/domain"
)

// botAdminRightsJSON is the private on-disk shape for bot_default_admin_rights.
// It is deliberately separate from domain.ChannelAdminRights: that struct is
// also persisted in channel_members/community_members JSONB using Go's default
// field names, and must not change its wire/DB shape.
type botAdminRightsJSON struct {
	ChangeInfo            bool `json:"change_info"`
	PostMessages          bool `json:"post_messages"`
	EditMessages          bool `json:"edit_messages"`
	DeleteMessages        bool `json:"delete_messages"`
	PostStories           bool `json:"post_stories"`
	EditStories           bool `json:"edit_stories"`
	DeleteStories         bool `json:"delete_stories"`
	BanUsers              bool `json:"ban_users"`
	InviteUsers           bool `json:"invite_users"`
	PinMessages           bool `json:"pin_messages"`
	AddAdmins             bool `json:"add_admins"`
	ManageCall            bool `json:"manage_call"`
	ManageChat            bool `json:"manage_chat"`
	ManageTopics          bool `json:"manage_topics"`
	Anonymous             bool `json:"anonymous"`
	ManageRanks           bool `json:"manage_ranks"`
	ManageLinkedPeers     bool `json:"manage_linked_peers"`
	ManageWelcomeMessages bool `json:"manage_welcome_messages"`
	ManageDirectMessages  bool `json:"manage_direct_messages"`
}

func encodeBotAdminRights(r domain.ChannelAdminRights) botAdminRightsJSON {
	return botAdminRightsJSON{
		ChangeInfo: r.ChangeInfo, PostMessages: r.PostMessages, EditMessages: r.EditMessages,
		DeleteMessages: r.DeleteMessages, PostStories: r.PostStories, EditStories: r.EditStories,
		DeleteStories: r.DeleteStories, BanUsers: r.BanUsers, InviteUsers: r.InviteUsers,
		PinMessages: r.PinMessages, AddAdmins: r.AddAdmins, ManageCall: r.ManageCall,
		ManageChat: r.ManageChat, ManageTopics: r.ManageTopics, Anonymous: r.Anonymous,
		ManageRanks: r.ManageRanks, ManageLinkedPeers: r.ManageLinkedPeers,
		ManageWelcomeMessages: r.ManageWelcomeMessages, ManageDirectMessages: r.ManageDirectMessages,
	}
}

func (v botAdminRightsJSON) domain() domain.ChannelAdminRights {
	return domain.ChannelAdminRights{
		ChangeInfo: v.ChangeInfo, PostMessages: v.PostMessages, EditMessages: v.EditMessages,
		DeleteMessages: v.DeleteMessages, PostStories: v.PostStories, EditStories: v.EditStories,
		DeleteStories: v.DeleteStories, BanUsers: v.BanUsers, InviteUsers: v.InviteUsers,
		PinMessages: v.PinMessages, AddAdmins: v.AddAdmins, ManageCall: v.ManageCall,
		ManageChat: v.ManageChat, ManageTopics: v.ManageTopics, Anonymous: v.Anonymous,
		ManageRanks: v.ManageRanks, ManageLinkedPeers: v.ManageLinkedPeers,
		ManageWelcomeMessages: v.ManageWelcomeMessages, ManageDirectMessages: v.ManageDirectMessages,
	}
}

// SetBotDefaultAdminRights upserts the bot's default administrator rights for
// the group/channel scope.
func (s *BotStore) SetBotDefaultAdminRights(ctx context.Context, botUserID int64, forChannels bool, rights domain.ChannelAdminRights) error {
	if botUserID == 0 {
		return domain.ErrBotNotFound
	}
	payload, err := json.Marshal(encodeBotAdminRights(rights))
	if err != nil {
		return fmt.Errorf("encode default admin rights: %w", err)
	}
	if _, err := s.db.Exec(ctx, `
INSERT INTO bot_default_admin_rights (bot_user_id, for_channels, rights)
VALUES ($1, $2, $3)
ON CONFLICT (bot_user_id, for_channels)
DO UPDATE SET rights = EXCLUDED.rights, updated_at = now()`, botUserID, forChannels, payload); err != nil {
		return fmt.Errorf("set default admin rights: %w", err)
	}
	return nil
}

// GetBotDefaultAdminRights reads the stored set; found is false when the bot has
// never set one for that scope.
func (s *BotStore) GetBotDefaultAdminRights(ctx context.Context, botUserID int64, forChannels bool) (domain.ChannelAdminRights, bool, error) {
	if botUserID == 0 {
		return domain.ChannelAdminRights{}, false, nil
	}
	var payload []byte
	err := s.db.QueryRow(ctx, `
SELECT rights FROM bot_default_admin_rights
WHERE bot_user_id = $1 AND for_channels = $2`, botUserID, forChannels).Scan(&payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ChannelAdminRights{}, false, nil
	}
	if err != nil {
		return domain.ChannelAdminRights{}, false, fmt.Errorf("get default admin rights: %w", err)
	}
	var stored botAdminRightsJSON
	if err := json.Unmarshal(payload, &stored); err != nil {
		return domain.ChannelAdminRights{}, false, fmt.Errorf("decode default admin rights: %w", err)
	}
	return stored.domain(), true, nil
}
