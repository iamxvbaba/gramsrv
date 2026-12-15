package botapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"telesrv/internal/domain"
)

type fakeChatAdminGateway struct {
	*fakeBotAPIGateway

	channel     domain.Channel
	channelErr  error
	user        domain.User
	viewer      domain.ChannelMember
	member      domain.ChannelMember
	memberUser  domain.User
	members     []domain.ChannelMember
	memberUsers []domain.User
	count       int
	boosts      domain.PremiumBoostList

	titleCalled   bool
	titleChatID   int64
	titleValue    string
	descCalled    bool
	descValue     string
	photoCalled   bool
	photoBytes    []byte
	deletePhoto   bool
	leaveCalled   bool
	pinCalled     bool
	pinMessageID  int
	pinSilent     bool
	unpinCalled   bool
	unpinAll      bool
	banUserID     int64
	banUntil      int64
	banRevoke     bool
	unbanCalled   bool
	restrictPerms domain.ChannelBannedRights
	promoteRights domain.ChannelAdminRights
	permsValue    domain.ChannelBannedRights
	permsCalled   bool
}

func (f *fakeChatAdminGateway) BotAPIGetChatChannel(context.Context, int64, int64) (domain.ChannelView, error) {
	if f.channelErr != nil {
		return domain.ChannelView{}, f.channelErr
	}
	return domain.ChannelView{Channel: f.channel}, nil
}

func (f *fakeChatAdminGateway) BotAPIGetChatUser(context.Context, int64, int64) (domain.User, error) {
	return f.user, nil
}

func (f *fakeChatAdminGateway) BotAPIGetChatMember(context.Context, int64, int64, int64) (domain.Channel, domain.ChannelMember, domain.ChannelMember, domain.User, error) {
	return f.channel, f.member, f.viewer, f.memberUser, nil
}

func (f *fakeChatAdminGateway) BotAPIGetChatAdministrators(context.Context, int64, int64) (domain.Channel, domain.ChannelMember, []domain.ChannelMember, []domain.User, error) {
	return f.channel, f.viewer, f.members, f.memberUsers, nil
}

func (f *fakeChatAdminGateway) BotAPIGetChatMemberCount(context.Context, int64, int64) (int, error) {
	return f.count, nil
}

func (f *fakeChatAdminGateway) BotAPIGetUserChatBoosts(context.Context, int64, int64, int64) (domain.PremiumBoostList, error) {
	return f.boosts, nil
}

func (f *fakeChatAdminGateway) BotAPILeaveChat(context.Context, int64, int64) error {
	f.leaveCalled = true
	return nil
}

func (f *fakeChatAdminGateway) BotAPISetChatTitle(_ context.Context, _ int64, chatID int64, title string) error {
	f.titleCalled, f.titleChatID, f.titleValue = true, chatID, title
	return nil
}

func (f *fakeChatAdminGateway) BotAPISetChatDescription(_ context.Context, _ int64, _ int64, description string) error {
	f.descCalled, f.descValue = true, description
	return nil
}

func (f *fakeChatAdminGateway) BotAPISetChatPhoto(_ context.Context, _ int64, _ int64, file domain.BotAPIFileInput) error {
	f.photoCalled, f.photoBytes = true, file.Bytes
	return nil
}

func (f *fakeChatAdminGateway) BotAPIDeleteChatPhoto(context.Context, int64, int64) error {
	f.deletePhoto = true
	return nil
}

func (f *fakeChatAdminGateway) BotAPIPinChatMessage(_ context.Context, _ int64, _ int64, messageID int, silent bool) error {
	f.pinCalled, f.pinMessageID, f.pinSilent = true, messageID, silent
	return nil
}

func (f *fakeChatAdminGateway) BotAPIUnpinChatMessage(context.Context, int64, int64, int) error {
	f.unpinCalled = true
	return nil
}

func (f *fakeChatAdminGateway) BotAPIUnpinAllChatMessages(context.Context, int64, int64) error {
	f.unpinAll = true
	return nil
}

func (f *fakeChatAdminGateway) BotAPIBanChatMember(_ context.Context, _ int64, _ int64, userID int64, untilDate int64, revoke bool) error {
	f.banUserID, f.banUntil, f.banRevoke = userID, untilDate, revoke
	return nil
}

func (f *fakeChatAdminGateway) BotAPIUnbanChatMember(context.Context, int64, int64, int64, bool) error {
	f.unbanCalled = true
	return nil
}

func (f *fakeChatAdminGateway) BotAPIRestrictChatMember(_ context.Context, _ int64, _ int64, _ int64, permissions domain.ChannelBannedRights, _ int) error {
	f.restrictPerms = permissions
	return nil
}

func (f *fakeChatAdminGateway) BotAPIPromoteChatMember(_ context.Context, _ int64, _ int64, _ int64, rights domain.ChannelAdminRights) error {
	f.promoteRights = rights
	return nil
}

func (f *fakeChatAdminGateway) BotAPISetChatPermissions(_ context.Context, _ int64, _ int64, permissions domain.ChannelBannedRights) error {
	f.permsValue, f.permsCalled = permissions, true
	return nil
}

func newChatAdminHandler(gateway *fakeChatAdminGateway) http.Handler {
	bots := &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}}
	return (&handler{bots: bots, gateway: gateway}).routes()
}

func TestGetChatChannel(t *testing.T) {
	channel := domain.Channel{ID: 55, Title: "Shared", Username: "shared_chat", Megagroup: true, ParticipantsCount: 12, DefaultBannedRights: domain.ChannelBannedRights{SendMessages: true}}
	gateway := &fakeChatAdminGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}, channel: channel}
	h := newChatAdminHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "getChat", `{"chat_id":-1000000000055}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp apiResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	var chat map[string]any
	if err := json.Unmarshal(resp.Result, &chat); err != nil {
		t.Fatal(err)
	}
	if chat["id"].(float64) != -1000000000055 || chat["type"] != "supergroup" || chat["title"] != "Shared" || chat["username"] != "shared_chat" {
		t.Fatalf("chat=%#v", chat)
	}
	perms := chat["permissions"].(map[string]any)
	if perms["can_send_messages"] != false {
		t.Fatalf("permissions=%#v", perms)
	}
}

func TestGetChatPrivate(t *testing.T) {
	gateway := &fakeChatAdminGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}, user: domain.User{ID: 7, FirstName: "Ann", Username: "ann"}}
	h := newChatAdminHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "getChat", `{"chat_id":7}`)
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	var chat map[string]any
	_ = json.Unmarshal(resp.Result, &chat)
	if chat["type"] != "private" || chat["first_name"] != "Ann" {
		t.Fatalf("chat=%#v", chat)
	}
}

func TestGetChatMemberAdministrator(t *testing.T) {
	member := domain.ChannelMember{UserID: 9, Role: domain.ChannelRoleAdmin, Status: domain.ChannelMemberActive, AdminRights: domain.ChannelAdminRights{DeleteMessages: true, BanUsers: true}, Rank: "Mod"}
	gateway := &fakeChatAdminGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}, member: member, memberUser: domain.User{ID: 9, FirstName: "Mod"}}
	h := newChatAdminHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "getChatMember", `{"chat_id":-1000000000055,"user_id":9}`)
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	var out map[string]any
	_ = json.Unmarshal(resp.Result, &out)
	if out["status"] != "administrator" || out["can_delete_messages"] != true || out["can_restrict_members"] != true || out["custom_title"] != "Mod" {
		t.Fatalf("member=%#v", out)
	}
}

func TestGetChatAdministrators(t *testing.T) {
	gateway := &fakeChatAdminGateway{
		fakeBotAPIGateway: &fakeBotAPIGateway{},
		members: []domain.ChannelMember{
			{UserID: 1, Role: domain.ChannelRoleCreator, Status: domain.ChannelMemberActive},
			{UserID: 9, Role: domain.ChannelRoleAdmin, Status: domain.ChannelMemberActive},
		},
		memberUsers: []domain.User{{ID: 1, FirstName: "Owner"}, {ID: 9, FirstName: "Mod"}},
	}
	h := newChatAdminHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "getChatAdministrators", `{"chat_id":-1000000000055}`)
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	var out []map[string]any
	_ = json.Unmarshal(resp.Result, &out)
	if len(out) != 2 || out[0]["status"] != "creator" || out[1]["status"] != "administrator" {
		t.Fatalf("admins=%#v", out)
	}
}

func TestGetChatMemberCount(t *testing.T) {
	gateway := &fakeChatAdminGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}, count: 42}
	h := newChatAdminHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "getChatMemberCount", `{"chat_id":-1000000000055}`)
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	var count int
	_ = json.Unmarshal(resp.Result, &count)
	if count != 42 {
		t.Fatalf("count=%d", count)
	}
}

func TestSetChatTitleValidation(t *testing.T) {
	gateway := &fakeChatAdminGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}}
	h := newChatAdminHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "setChatTitle", `{"chat_id":-1000000000055,"title":"New"}`)
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.OK || !gateway.titleCalled || gateway.titleValue != "New" {
		t.Fatalf("ok=%v called=%v value=%q body=%s", resp.OK, gateway.titleCalled, gateway.titleValue, rec.Body.String())
	}
	rec = performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "setChatTitle", `{"chat_id":-1000000000055,"title":"   "}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("blank title accepted: %d %s", rec.Code, rec.Body.String())
	}
}

func TestBanChatMember(t *testing.T) {
	gateway := &fakeChatAdminGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}}
	h := newChatAdminHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "banChatMember", `{"chat_id":-1000000000055,"user_id":7,"until_date":123,"revoke_messages":true}`)
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.OK || gateway.banUserID != 7 || gateway.banUntil != 123 || !gateway.banRevoke {
		t.Fatalf("ok=%v user=%d until=%d revoke=%v", resp.OK, gateway.banUserID, gateway.banUntil, gateway.banRevoke)
	}
}

func TestPromoteChatMemberMapsRights(t *testing.T) {
	gateway := &fakeChatAdminGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}}
	h := newChatAdminHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "promoteChatMember", `{"chat_id":-1000000000055,"user_id":7,"can_delete_messages":true,"can_manage_video_chats":true,"is_anonymous":true}`)
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.OK {
		t.Fatalf("body=%s", rec.Body.String())
	}
	if !gateway.promoteRights.DeleteMessages || !gateway.promoteRights.ManageCall || !gateway.promoteRights.Anonymous {
		t.Fatalf("rights=%+v", gateway.promoteRights)
	}
}

func TestSetChatPermissionsParsesNested(t *testing.T) {
	gateway := &fakeChatAdminGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}}
	h := newChatAdminHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "setChatPermissions", `{"chat_id":-1000000000055,"permissions":{"can_send_messages":true,"can_send_polls":false}}`)
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.OK || !gateway.permsCalled {
		t.Fatalf("ok=%v body=%s", resp.OK, rec.Body.String())
	}
	if gateway.permsValue.SendMessages || !gateway.permsValue.SendPolls {
		t.Fatalf("perms=%+v", gateway.permsValue)
	}
}

func TestGetUserChatBoosts(t *testing.T) {
	gateway := &fakeChatAdminGateway{
		fakeBotAPIGateway: &fakeBotAPIGateway{},
		boosts: domain.PremiumBoostList{
			Count:  1,
			Boosts: []domain.PremiumBoostSlot{{UserID: 7, Slot: 1, Date: 10, Expires: 20}},
			Users:  []domain.User{{ID: 7, FirstName: "Ann"}},
		},
	}
	h := newChatAdminHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "getUserChatBoosts", `{"chat_id":-1000000000055,"user_id":7}`)
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	var out struct {
		Boosts []map[string]any `json:"boosts"`
	}
	_ = json.Unmarshal(resp.Result, &out)
	if len(out.Boosts) != 1 || out.Boosts[0]["boost_id"].(float64) != 1 {
		t.Fatalf("boosts=%#v", out.Boosts)
	}
}

func TestChatAdminErrorMapping(t *testing.T) {
	gateway := &fakeChatAdminGateway{fakeBotAPIGateway: &fakeBotAPIGateway{}, channelErr: errors.New("CHAT_ADMIN_REQUIRED")}
	h := newChatAdminHandler(gateway)
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "getChat", `{"chat_id":-1000000000055}`)
	var resp apiResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.OK || resp.Description != "CHAT_ADMIN_REQUIRED" {
		t.Fatalf("resp=%+v", resp)
	}
}

func TestChatAdminUnsupportedGateway(t *testing.T) {
	h := (&handler{bots: &fakeBotAPIBots{profile: domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}}, gateway: &fakeBotAPIGateway{}}).routes()
	rec := performBotAPIRequest(t, h, domain.BotProfile{BotUserID: 1001, TokenSecret: "secret"}, "getChat", `{"chat_id":-1000000000055}`)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}
