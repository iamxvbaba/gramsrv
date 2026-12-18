package store

import (
	"context"
	"time"

	"telesrv/internal/domain"
)

// PasswordStore persists account 2FA/SRP settings.
type PasswordStore interface {
	GetByUser(ctx context.Context, userID int64) (domain.PasswordSettings, bool, error)
	LoginEmailOwner(ctx context.Context, email string) (int64, bool, error)
	Save(ctx context.Context, userID int64, settings domain.PasswordSettings) error
}

// TmpPasswordStore persists account.getTmpPassword grants, at most one per
// permanent auth key: PutTmpPassword replaces that authorization's previous
// grant. Durable implementations delete the grant with its authorization and
// return ErrAuthorizationStateChanged when the authorization no longer exists.
type TmpPasswordStore interface {
	PutTmpPassword(ctx context.Context, grant domain.TmpPasswordGrant) error
	TmpPasswordByAuthKey(ctx context.Context, authKeyID [8]byte) (domain.TmpPasswordGrant, bool, error)
	// DeleteTmpPassword removes the grant only if it still matches the proof and
	// has not expired, returning whether a row was deleted. It is the single-use
	// guard for callers outside the ledger transaction (the on-chain wallet path).
	DeleteTmpPassword(ctx context.Context, authKeyID [8]byte, userID int64, secretHash [32]byte, now time.Time) (bool, error)
}

// AccountReactionSettingsStore persists account-level reaction preferences.
type AccountReactionSettingsStore interface {
	GetReactionSettings(ctx context.Context, userID int64) (domain.AccountReactionSettings, bool, error)
	SaveReactionSettings(ctx context.Context, userID int64, settings domain.AccountReactionSettings) error
}

// AccountSettingsStore persists account-level singleton settings (global privacy,
// account TTL, sensitive-content toggle, contact-signup notification).
type AccountSettingsStore interface {
	GetAccountSettings(ctx context.Context, userID int64) (domain.AccountSettings, bool, error)
	SaveAccountSettings(ctx context.Context, userID int64, settings domain.AccountSettings) error
}

// AccountSettingsMutator is an optional AccountSettingsStore capability that
// performs an atomic read-modify-write of one user's singleton settings under
// a store-level lock/transaction so concurrent updates cannot overwrite each
// other.
type AccountSettingsMutator interface {
	MutateAccountSettings(
		ctx context.Context,
		userID int64,
		mutate func(domain.AccountSettings) (domain.AccountSettings, bool, error),
	) (domain.AccountSettings, bool, error)
}

// AccountSettingsBatchStore is the cold-load boundary for the per-user account
// settings read model. Production stores implement it so a 100-user
// users.getRequirementsToContact request never becomes 100 SQL queries.
type AccountSettingsBatchStore interface {
	GetAccountSettingsBatch(ctx context.Context, userIDs []int64) (map[int64]domain.AccountSettings, error)
}

// NotifySettingsStore persists per-scope notification settings (specific peer /
// forum topic / the three category defaults: users, chats, broadcasts).
type NotifySettingsStore interface {
	// GetForumTopicNotifySettings loads one bounded topic page for one owner and peer.
	GetForumTopicNotifySettings(ctx context.Context, ownerUserID int64, peer domain.Peer, topicIDs []int) (map[int]domain.PeerNotifySettings, error)
	GetNotifySettings(ctx context.Context, ownerUserID int64, scope domain.NotifyScope) (domain.PeerNotifySettings, bool, error)
	SaveNotifySettings(ctx context.Context, ownerUserID int64, scope domain.NotifyScope, settings domain.PeerNotifySettings) error
	ResetNotifySettings(ctx context.Context, ownerUserID int64) error
	// GetPeerNotifySettings batch-loads whole-peer (topic 0) settings for the dialog list.
	GetPeerNotifySettings(ctx context.Context, ownerUserID int64, peers []domain.Peer) (map[domain.Peer]domain.PeerNotifySettings, error)
	// AllPeerNotifySettings loads every whole-peer (topic 0) setting for one owner in a single
	// owner-scoped indexed query, for the per-user notify cache (dialog list + Full overlays).
	AllPeerNotifySettings(ctx context.Context, ownerUserID int64) (map[domain.Peer]domain.PeerNotifySettings, error)
	// ListNotifyExceptions lists all per-peer non-default settings (account.getNotifyExceptions).
	ListNotifyExceptions(ctx context.Context, ownerUserID int64) ([]domain.NotifyException, error)
}

// NotifySettingsHistoryStore is the optional durable history extension of
// NotifySettingsStore. Implementations record notification changes at the
// caller-supplied Unix timestamp for statistics replay; the base store methods
// remain valid and use the current wall clock.
type NotifySettingsHistoryStore interface {
	SaveNotifySettingsAt(ctx context.Context, ownerUserID int64, scope domain.NotifyScope, settings domain.PeerNotifySettings, date int) error
	ResetNotifySettingsAt(ctx context.Context, ownerUserID int64, date int) error
}

// StickerCollectionStore persists per-user personal sticker/GIF collections
// (faved / recent / recent-attached stickers, saved GIFs).
type StickerCollectionStore interface {
	// SaveStickerCollectionItem adds (move-to-front, capped at max) or removes a document.
	SaveStickerCollectionItem(ctx context.Context, userID int64, kind domain.StickerCollectionKind, documentID int64, unsave bool, now, max int) error
	ListStickerCollection(ctx context.Context, userID int64, kind domain.StickerCollectionKind, limit int) ([]domain.StickerCollectionItem, error)
	ClearStickerCollection(ctx context.Context, userID int64, kind domain.StickerCollectionKind) error
}

// UserStickerSetStore persists per-user installed sticker set state.
// Sticker set metadata remains in MediaStore; this store only owns account-local
// installation/archive/order facts.
type UserStickerSetStore interface {
	InstallUserStickerSet(ctx context.Context, userID int64, setID int64, kind domain.StickerSetKind, archived bool, installedDate int) error
	UninstallUserStickerSet(ctx context.Context, userID int64, setID int64) error
	SetUserStickerSetArchived(ctx context.Context, userID int64, setID int64, archived bool, now int) error
	ReorderUserStickerSets(ctx context.Context, userID int64, kind domain.StickerSetKind, order []int64, now int) error
	ListUserStickerSets(ctx context.Context, userID int64, kind domain.StickerSetKind, archived *bool, offsetID int64, limit int) ([]domain.UserStickerSet, int, error)
}

// MaxFeaturedStickerReadIDsPerUser bounds the persisted featured sticker read
// set per account so repeated readFeaturedStickers calls cannot grow it without limit.
const MaxFeaturedStickerReadIDsPerUser = 10000

// FeaturedStickerReadStore persists the account's read featured sticker/emoji
// set IDs (messages.getFeaturedStickers unread state / readFeaturedStickers).
type FeaturedStickerReadStore interface {
	ListFeaturedStickerReadIDs(ctx context.Context, userID int64, limit int) ([]int64, error)
	MarkFeaturedStickersRead(ctx context.Context, userID int64, setIDs []int64) error
}

// AccountAppearanceStore persists saved notification sounds, wallpapers and
// user-uploaded custom wallpapers.
type AccountAppearanceStore interface {
	SaveRingtone(ctx context.Context, userID, documentID int64, unsave bool) error
	ListRingtoneIDs(ctx context.Context, userID int64, limit int) ([]int64, error)
	SaveWallPaper(ctx context.Context, userID int64, ref domain.AccountWallPaperRef, settings domain.AccountWallPaperSettings, unsave bool) error
	RemoveSavedWallPaper(ctx context.Context, userID int64, ref domain.AccountWallPaperRef) error
	InstallWallPaper(ctx context.Context, userID int64, ref domain.AccountWallPaperRef, settings domain.AccountWallPaperSettings) error
	ResetWallPapers(ctx context.Context, userID int64) error
	ListSavedWallPapers(ctx context.Context, userID int64) ([]domain.SavedWallPaper, error)
	CreateCustomWallPaper(ctx context.Context, wallpaper domain.CustomWallPaper) error
	GetCustomWallPaper(ctx context.Context, id, accessHash int64) (domain.CustomWallPaper, bool, error)
	GetCustomWallPaperBySlug(ctx context.Context, slug string) (domain.CustomWallPaper, bool, error)
	ListCustomWallPapersByCreator(ctx context.Context, userID int64) ([]domain.CustomWallPaper, error)
}

// SavedMusicStore persists one account's ordered profile music list.
type SavedMusicStore interface {
	SaveMusic(ctx context.Context, req domain.SaveMusicRequest) error
	ListSavedMusicIDs(ctx context.Context, userID int64, limit int) ([]int64, error)
	ListSavedMusic(ctx context.Context, userID int64, offset, limit int) (domain.SavedMusicList, error)
	GetSavedMusicByIDs(ctx context.Context, userID int64, ids []int64) (domain.SavedMusicList, error)
}

// BusinessAutomationStore persists account-local Telegram Business settings.
type BusinessAutomationStore interface {
	HasBusinessAutomation(ctx context.Context, userID int64) (bool, error)
	GetBusinessProfile(ctx context.Context, userID int64) (domain.BusinessProfile, bool, error)
	SaveBusinessProfile(ctx context.Context, profile domain.BusinessProfile) error
	ListBusinessChatLinks(ctx context.Context, ownerUserID int64) ([]domain.BusinessChatLink, error)
	CreateBusinessChatLink(ctx context.Context, link domain.BusinessChatLink) (domain.BusinessChatLink, error)
	UpdateBusinessChatLink(ctx context.Context, ownerUserID int64, slug string, input domain.BusinessChatLinkInput) (domain.BusinessChatLink, error)
	DeleteBusinessChatLink(ctx context.Context, ownerUserID int64, slug string) (bool, error)
	ResolveBusinessChatLink(ctx context.Context, slug string, bumpViews bool) (domain.BusinessChatLink, bool, error)
	ListQuickReplies(ctx context.Context, ownerUserID int64, includeTopMessages bool) (domain.QuickReplyList, error)
	CheckQuickReplyShortcut(ctx context.Context, ownerUserID int64, shortcut string) (bool, error)
	SaveQuickReplyText(ctx context.Context, ownerUserID int64, shortcut string, msg domain.QuickReplyMessage) (domain.QuickReplyMutation, error)
	GetQuickReplyMessages(ctx context.Context, ownerUserID int64, shortcutID int, ids []int) (domain.QuickReplyMessages, error)
	RenameQuickReplyShortcut(ctx context.Context, ownerUserID int64, shortcutID int, shortcut string) (domain.QuickReplyMutation, error)
	ReorderQuickReplies(ctx context.Context, ownerUserID int64, order []int) (domain.QuickReplyMutation, error)
	DeleteQuickReplyShortcut(ctx context.Context, ownerUserID int64, shortcutID int) (domain.QuickReplyMutation, error)
	DeleteQuickReplyMessages(ctx context.Context, ownerUserID int64, shortcutID int, ids []int) (domain.QuickReplyMutation, error)
	ReserveBusinessAutomationDelivery(ctx context.Context, delivery domain.BusinessAutomationDelivery) (bool, error)
	LastBusinessAutomationDelivery(ctx context.Context, ownerUserID, peerUserID int64, kind domain.BusinessAutomationKind) (domain.BusinessAutomationDelivery, bool, error)
	GetConnectedBusinessBot(ctx context.Context, ownerUserID int64) (domain.ConnectedBusinessBot, bool, error)
	SaveConnectedBusinessBot(ctx context.Context, bot domain.ConnectedBusinessBot) (domain.ConnectedBusinessBot, error)
	DeleteConnectedBusinessBot(ctx context.Context, ownerUserID, botUserID int64) (bool, error)
	SetConnectedBusinessBotPaused(ctx context.Context, ownerUserID, peerUserID int64, paused bool) (domain.ConnectedBusinessBotPeerState, error)
	DisableConnectedBusinessBotForPeer(ctx context.Context, ownerUserID, peerUserID int64) (domain.ConnectedBusinessBotPeerState, error)
	GetConnectedBusinessBotPeerState(ctx context.Context, ownerUserID, peerUserID int64) (domain.ConnectedBusinessBotPeerState, bool, error)
}
