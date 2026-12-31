package rpc

import (
	"context"
	"errors"
	"net/url"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tlprofile"

	"telesrv/internal/branding"
	"telesrv/internal/compat/tdesktop"
	"telesrv/internal/domain"
	"telesrv/internal/seed/catalog"
	"telesrv/internal/store"
)

// documentHashLookup is an optional FilesService capability for
// messages.getDocumentByHash. Production storage hashes blobs by content; when
// a backend does not index documents by digest the RPC answers DocumentEmpty.
type documentHashLookup interface {
	GetDocumentByHash(ctx context.Context, sha256 []byte, size int64, mimeType string) (domain.Document, bool, error)
}

// transcriptionRatingService is an optional TranscriptionService capability
// for persisting messages.rateTranscribedAudio feedback.
type transcriptionRatingService interface {
	RateTranscription(ctx context.Context, userID int64, documentID int64, transcriptionID int64, good bool) error
}

// registerStage1Handlers wires the first implementation stage's previously
// unregistered canonical methods and replaces a handful of static stubs.
func (r *Router) registerStage1Handlers(d *tlprofile.Dispatcher) {
	registerRPC[*tg.MessagesGetEmojiURLRequest](d, tlprofile.SemanticMethodMessagesGetEmojiURL, func(ctx context.Context, req *tg.MessagesGetEmojiURLRequest) (any, error) {
		return r.onMessagesGetEmojiURL(ctx, req.LangCode)
	})
	registerRPC[*tg.MessagesGetDocumentByHashRequest](d, tlprofile.SemanticMethodMessagesGetDocumentByHash, func(ctx context.Context, req *tg.MessagesGetDocumentByHashRequest) (any, error) {
		return r.onMessagesGetDocumentByHash(ctx, req)
	})
	registerRPC[*tg.MessagesSearchCustomEmojiRequest](d, tlprofile.SemanticMethodMessagesSearchCustomEmoji, func(ctx context.Context, req *tg.MessagesSearchCustomEmojiRequest) (any, error) {
		return r.onMessagesSearchCustomEmoji(ctx, req)
	})
	registerRPC[*tg.MessagesRateTranscribedAudioRequest](d, tlprofile.SemanticMethodMessagesRateTranscribedAudio, func(ctx context.Context, req *tg.MessagesRateTranscribedAudioRequest) (any, error) {
		return r.onMessagesRateTranscribedAudio(ctx, req)
	})
	registerRPC[*tg.MessagesSendScreenshotNotificationRequest](d, tlprofile.SemanticMethodMessagesSendScreenshotNotification, func(ctx context.Context, req *tg.MessagesSendScreenshotNotificationRequest) (any, error) {
		return r.onMessagesSendScreenshotNotification(ctx, req)
	})
	registerRPC[*tg.MessagesDeletePhoneCallHistoryRequest](d, tlprofile.SemanticMethodMessagesDeletePhoneCallHistory, func(ctx context.Context, req *tg.MessagesDeletePhoneCallHistoryRequest) (any, error) {
		return r.onMessagesDeletePhoneCallHistory(ctx, req)
	})
	registerRPC[*tg.MessagesGetSplitRangesRequest](d, tlprofile.SemanticMethodMessagesGetSplitRanges, func(ctx context.Context, _ *tg.MessagesGetSplitRangesRequest) (any, error) {
		if _, _, err := r.currentUserID(ctx); err != nil {
			return nil, internalErr()
		}
		return []tg.MessageRange{}, nil
	})
	registerRPC[*tg.MessagesReadFeaturedStickersRequest](d, tlprofile.SemanticMethodMessagesReadFeaturedStickers, func(ctx context.Context, req *tg.MessagesReadFeaturedStickersRequest) (any, error) {
		return r.onMessagesReadFeaturedStickers(ctx, req.ID)
	})
	registerRPC[*tg.UsersSuggestBirthdayRequest](d, tlprofile.SemanticMethodUsersSuggestBirthday, func(ctx context.Context, req *tg.UsersSuggestBirthdayRequest) (any, error) {
		return r.onUsersSuggestBirthday(ctx, req)
	})
	registerRPC[*tg.HelpGetSupportRequest](d, tlprofile.SemanticMethodHelpGetSupport, func(ctx context.Context, _ *tg.HelpGetSupportRequest) (any, error) {
		return r.onHelpGetSupport(ctx)
	})
	registerRPC[*tg.HelpGetSupportNameRequest](d, tlprofile.SemanticMethodHelpGetSupportName, func(ctx context.Context, _ *tg.HelpGetSupportNameRequest) (any, error) {
		return r.onHelpGetSupportName(ctx)
	})
	registerRPC[*tg.HelpGetUserInfoRequest](d, tlprofile.SemanticMethodHelpGetUserInfo, func(ctx context.Context, req *tg.HelpGetUserInfoRequest) (any, error) {
		return r.onHelpGetUserInfo(ctx, req.UserID)
	})
	registerRPC[*tg.HelpEditUserInfoRequest](d, tlprofile.SemanticMethodHelpEditUserInfo, func(ctx context.Context, req *tg.HelpEditUserInfoRequest) (any, error) {
		return r.onHelpEditUserInfo(ctx, req)
	})
	registerRPC[*tg.ContactsToggleTopPeersRequest](d, tlprofile.SemanticMethodContactsToggleTopPeers, func(ctx context.Context, req *tg.ContactsToggleTopPeersRequest) (any, error) {
		return r.onContactsToggleTopPeers(ctx, req.Enabled)
	})
	registerRPC[*tg.ContactsResetTopPeerRatingRequest](d, tlprofile.SemanticMethodContactsResetTopPeerRating, func(ctx context.Context, req *tg.ContactsResetTopPeerRatingRequest) (any, error) {
		return r.onContactsResetTopPeerRating(ctx, req)
	})
	registerRPC[*tg.ContactsDeleteByPhonesRequest](d, tlprofile.SemanticMethodContactsDeleteByPhones, func(ctx context.Context, req *tg.ContactsDeleteByPhonesRequest) (any, error) {
		return r.onContactsDeleteByPhones(ctx, req.Phones)
	})
	registerRPC[*tg.ContactsGetSavedRequest](d, tlprofile.SemanticMethodContactsGetSaved, func(ctx context.Context, _ *tg.ContactsGetSavedRequest) (any, error) {
		return r.onContactsGetSaved(ctx)
	})
	registerRPC[*tg.ContactsResetSavedRequest](d, tlprofile.SemanticMethodContactsResetSaved, func(ctx context.Context, _ *tg.ContactsResetSavedRequest) (any, error) {
		return r.onContactsResetSaved(ctx)
	})
	registerRPC[*tg.ContactsExportContactTokenRequest](d, tlprofile.SemanticMethodContactsExportContactToken, func(ctx context.Context, _ *tg.ContactsExportContactTokenRequest) (any, error) {
		return r.onContactsExportContactToken(ctx)
	})
	registerRPC[*tg.ContactsImportContactTokenRequest](d, tlprofile.SemanticMethodContactsImportContactToken, func(ctx context.Context, req *tg.ContactsImportContactTokenRequest) (any, error) {
		return r.onContactsImportContactToken(ctx, req.Token)
	})
	registerRPC[*tg.ContactsBlockFromRepliesRequest](d, tlprofile.SemanticMethodContactsBlockFromReplies, func(ctx context.Context, req *tg.ContactsBlockFromRepliesRequest) (any, error) {
		return r.onContactsBlockFromReplies(ctx, req)
	})
	registerRPC[*tg.ContactsGetLocatedRequest](d, tlprofile.SemanticMethodContactsGetLocated, func(ctx context.Context, _ *tg.ContactsGetLocatedRequest) (any, error) {
		if _, _, err := r.currentUserID(ctx); err != nil {
			return nil, internalErr()
		}
		return tgEmptyUpdates(int(r.clock.Now().Unix())), nil
	})
}

func (r *Router) supportUser(ctx context.Context) domain.User {
	if r.deps.Users != nil {
		if lookup, ok := r.deps.Users.(interface {
			AdminUser(ctx context.Context, userID int64) (domain.User, bool, error)
		}); ok {
			if u, found, err := lookup.AdminUser(ctx, domain.OfficialSystemUserID); err == nil && found {
				return u
			}
		} else if u, err := r.deps.Users.Self(ctx, domain.OfficialSystemUserID); err == nil && u.ID != 0 {
			return u
		}
	}
	return domain.OfficialSystemUser()
}

func (r *Router) onHelpGetSupport(ctx context.Context) (*tg.HelpSupport, error) {
	user := r.supportUser(ctx)
	return &tg.HelpSupport{
		PhoneNumber: user.Phone,
		User:        r.tgUser(user),
	}, nil
}

func (r *Router) onHelpGetSupportName(ctx context.Context) (*tg.HelpSupportName, error) {
	if _, _, err := r.currentUserID(ctx); err != nil {
		return nil, internalErr()
	}
	return &tg.HelpSupportName{Name: branding.ProductName() + " Support"}, nil
}

func (r *Router) onHelpGetUserInfo(ctx context.Context, input tg.InputUserClass) (tg.HelpUserInfoClass, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	target, found, err := r.userFromInput(ctx, userID, input)
	if err != nil {
		return nil, internalErr()
	}
	if !found || !target.Support {
		return &tg.HelpUserInfoEmpty{}, nil
	}
	if info, ok, loadErr := r.loadSupportInfo(ctx, int64(target.ID)); loadErr != nil {
		return nil, internalErr()
	} else if ok {
		return tgHelpUserInfo(info), nil
	}
	return tgHelpUserInfo(domain.HelpSupportInfo{
		Message: "Support", Author: branding.ProductName(), Date: int(r.clock.Now().Unix()),
	}), nil
}

const maxSupportInfoEntries = 1024

type helpSupportInfoService interface {
	GetSupportInfo(ctx context.Context, userID int64) (domain.HelpSupportInfo, bool, error)
	SetSupportInfo(ctx context.Context, userID int64, info domain.HelpSupportInfo) error
}

func (r *Router) loadSupportInfo(ctx context.Context, userID int64) (domain.HelpSupportInfo, bool, error) {
	if service, ok := r.deps.Help.(helpSupportInfoService); ok {
		info, found, err := service.GetSupportInfo(ctx, userID)
		if err != nil {
			return domain.HelpSupportInfo{}, false, err
		}
		if found {
			return info, true, nil
		}
	}
	r.supportInfoMu.Lock()
	defer r.supportInfoMu.Unlock()
	info, ok := r.supportInfo[userID]
	return info, ok, nil
}

func (r *Router) storeSupportInfo(ctx context.Context, userID int64, info domain.HelpSupportInfo) error {
	if service, ok := r.deps.Help.(helpSupportInfoService); ok {
		if err := service.SetSupportInfo(ctx, userID, info); err == nil {
			return nil
		} else if !errors.Is(err, domain.ErrHelpSupportInfoUnavailable) {
			return err
		}
	}
	r.supportInfoMu.Lock()
	defer r.supportInfoMu.Unlock()
	if r.supportInfo == nil {
		r.supportInfo = make(map[int64]domain.HelpSupportInfo)
	}
	if _, exists := r.supportInfo[userID]; exists {
		for i, id := range r.supportInfoOrder {
			if id == userID {
				r.supportInfoOrder = append(r.supportInfoOrder[:i], r.supportInfoOrder[i+1:]...)
				break
			}
		}
	} else if len(r.supportInfoOrder) >= maxSupportInfoEntries {
		oldest := r.supportInfoOrder[0]
		r.supportInfoOrder = r.supportInfoOrder[1:]
		delete(r.supportInfo, oldest)
	}
	r.supportInfo[userID] = info
	r.supportInfoOrder = append(r.supportInfoOrder, userID)
	return nil
}

func (r *Router) onHelpEditUserInfo(ctx context.Context, req *tg.HelpEditUserInfoRequest) (tg.HelpUserInfoClass, error) {
	if req == nil {
		return nil, inputRequestInvalidErr()
	}
	userID, authorized, err := r.currentUserID(ctx)
	if err != nil || !authorized || userID == 0 {
		return nil, internalErr()
	}
	// help.editUserInfo is internal-use support tooling: only authenticated
	// support accounts may edit support user info, never ordinary accounts
	// (including against the official system user).
	if r.deps.Users == nil {
		return nil, userIDInvalidErr()
	}
	actor, actorFound, err := r.deps.Users.ByID(ctx, userID, userID)
	if err != nil {
		return nil, internalErr()
	}
	if !actorFound || !actor.Support {
		return nil, userIDInvalidErr()
	}
	target, found, err := r.userFromInput(ctx, userID, req.UserID)
	if err != nil {
		return nil, internalErr()
	}
	if !found || target.ID == 0 || !target.Support {
		return nil, userIDInvalidErr()
	}
	message := req.Message
	if utf8.RuneCountInString(message) > maxHelpUserInfoLength {
		return nil, aboutTooLongErr()
	}
	if len(req.Entities) > maxMessageEntityCount {
		return nil, limitInvalidErr()
	}
	entities := domainMessageEntities(req.Entities)
	if !validEphemeralEntityBounds(message, entities) {
		return nil, limitInvalidErr()
	}
	for _, entity := range entities {
		if len(entity.URL) > maxHelpUserInfoLength || len(entity.OldText) > maxHelpUserInfoLength ||
			len(entity.Language) > maxHelpUserInfoLength {
			return nil, limitInvalidErr()
		}
	}
	info := domain.HelpSupportInfo{
		Message:  message,
		Entities: entities,
		Author:   branding.ProductName(),
		Date:     int(r.clock.Now().Unix()),
	}
	if err := r.storeSupportInfo(ctx, int64(target.ID), info); err != nil {
		return nil, internalErr()
	}
	return tgHelpUserInfo(info), nil
}

const maxHelpUserInfoLength = 4096

func tgHelpUserInfo(info domain.HelpSupportInfo) *tg.HelpUserInfo {
	return &tg.HelpUserInfo{
		Message:  info.Message,
		Entities: tgMessageEntities(info.Entities),
		Author:   info.Author,
		Date:     info.Date,
	}
}

func (r *Router) onContactsToggleTopPeers(ctx context.Context, enabled bool) (bool, error) {
	if _, _, err := r.currentUserID(ctx); err != nil {
		return false, internalErr()
	}
	return true, nil
}

func (r *Router) onContactsResetTopPeerRating(ctx context.Context, req *tg.ContactsResetTopPeerRatingRequest) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if req == nil || req.Category == nil || req.Peer == nil {
		return false, inputRequestInvalidErr()
	}
	if _, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer); err != nil {
		return false, err
	}
	return true, nil
}

func (r *Router) onContactsDeleteByPhones(ctx context.Context, phones []string) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if len(phones) > maxContactDeleteBatch {
		return false, limitInvalidErr()
	}
	if r.deps.Contacts == nil {
		return true, nil
	}
	identity, _ := r.deps.Users.(UserIdentityService)
	ids := make([]int64, 0, len(phones))
	seen := make(map[int64]struct{}, len(phones))
	for _, phone := range phones {
		if len(phone) > maxContactPhoneLength {
			return false, limitInvalidErr()
		}
		if identity == nil {
			continue
		}
		u, found, err := identity.ResolvePhone(ctx, userID, phone)
		if err != nil {
			return false, internalErr()
		}
		if !found || u.ID == 0 || u.ID == userID {
			continue
		}
		if _, ok := seen[u.ID]; ok {
			continue
		}
		seen[u.ID] = struct{}{}
		ids = append(ids, u.ID)
	}
	if len(ids) == 0 {
		return true, nil
	}
	if _, err := r.deps.Contacts.DeleteContacts(ctx, userID, ids); err != nil {
		return false, internalErr()
	}
	if err := r.recordContactsReset(ctx, userID); err != nil {
		return false, internalErr()
	}
	r.invalidateRPCProjectionForViewer(userID)
	r.pushContactsReset(ctx, userID)
	return true, nil
}

func (r *Router) onContactsGetSaved(ctx context.Context) ([]tg.SavedPhoneContact, error) {
	if _, _, err := r.currentUserID(ctx); err != nil {
		return nil, internalErr()
	}
	return []tg.SavedPhoneContact{}, nil
}

func (r *Router) onContactsResetSaved(ctx context.Context) (bool, error) {
	if _, _, err := r.currentUserID(ctx); err != nil {
		return false, internalErr()
	}
	return true, nil
}

func (r *Router) onContactsExportContactToken(ctx context.Context) (*tg.ExportedContactToken, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if userID == 0 {
		return nil, authKeyUnregisteredErr()
	}
	expires := int64(r.clock.Now().Unix()) + contactTokenLifetimeSeconds
	token, err := r.signContactToken(userID, expires)
	if err != nil {
		return nil, internalErr()
	}
	return &tg.ExportedContactToken{URL: r.publicLink("contact/" + token), Expires: int(expires)}, nil
}

func (r *Router) onContactsImportContactToken(ctx context.Context, token string) (tg.UserClass, error) {
	viewerID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	targetID, err := r.verifyContactToken(token, int64(r.clock.Now().Unix()))
	if err != nil {
		return nil, tgerr400("USER_TOKEN_INVALID")
	}
	if r.deps.Users == nil {
		return nil, userIDInvalidErr()
	}
	u, found, err := r.deps.Users.ByID(ctx, viewerID, targetID)
	if err != nil {
		return nil, internalErr()
	}
	if !found || u.ID == 0 {
		return nil, userIDInvalidErr()
	}
	return r.tgUser(u), nil
}

func (r *Router) onContactsBlockFromReplies(ctx context.Context, req *tg.ContactsBlockFromRepliesRequest) (tg.UpdatesClass, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if req == nil || req.MsgID <= 0 || req.MsgID > domain.MaxMessageBoxID {
		return nil, messageIDInvalidErr()
	}
	if r.deps.Messages == nil {
		return tgEmptyUpdates(int(r.clock.Now().Unix())), nil
	}
	list, err := r.deps.Messages.GetMessages(ctx, userID, []int{req.MsgID})
	if err != nil {
		return nil, internalErr()
	}
	var senderID int64
	for _, msg := range list.Messages {
		if msg.ID == req.MsgID && msg.From.Type == domain.PeerTypeUser && msg.From.ID != 0 {
			senderID = msg.From.ID
			break
		}
	}
	// Own/saved messages carry the caller as sender; blocking yourself is
	// invalid and must not leave report-spam side effects behind.
	if senderID == 0 || senderID == userID {
		return tgEmptyUpdates(int(r.clock.Now().Unix())), nil
	}
	target := domain.Peer{Type: domain.PeerTypeUser, ID: senderID}
	if req.ReportSpam && r.deps.Moderation == nil {
		return nil, internalErr()
	}
	// Apply the blocklist mutation before any report-spam side effects so a
	// rejected block request cannot leave the caller with a partial spam mark.
	if _, err := r.mutateContactBlocklist(ctx, store.BlocklistBlock, []tg.InputPeerClass{
		&tg.InputPeerUser{UserID: senderID},
	}, 0); err != nil {
		return nil, err
	}
	if req.ReportSpam {
		if _, _, err := r.deps.Moderation.ReportPeer(
			ctx, userID, domain.ModerationSourceMessagesSpam, target,
			domain.ModerationReasonSpam, "spam", "", r.clock.Now(),
		); err != nil {
			return nil, moderationReportError(err)
		}
		if err := r.setPeerSpam(ctx, userID, target, true); err != nil {
			return nil, err
		}
	}
	if req.DeleteHistory {
		if _, err := r.deps.Messages.DeleteHistory(ctx, userID, domain.DeleteHistoryRequest{
			OwnerUserID: userID,
			Peer:        target,
			Date:        int(r.clock.Now().Unix()),
		}); err != nil {
			return nil, internalErr()
		}
	}
	if req.DeleteMessage {
		if _, err := r.deps.Messages.DeleteMessages(ctx, userID, domain.DeleteMessagesRequest{
			OwnerUserID: userID, IDs: []int{req.MsgID}, Revoke: true, Date: int(r.clock.Now().Unix()),
		}); err != nil {
			return nil, internalErr()
		}
	}
	return tgEmptyUpdates(int(r.clock.Now().Unix())), nil
}

func (r *Router) onMessagesGetEmojiKeywordsLanguages(ctx context.Context, requested []string) ([]tg.EmojiLanguage, error) {
	if _, _, err := r.currentUserID(ctx); err != nil {
		return nil, internalErr()
	}
	seeded := catalog.EmojiKeywordLanguages()
	if len(seeded) == 0 {
		return []tg.EmojiLanguage{}, nil
	}
	if len(requested) == 0 {
		out := make([]tg.EmojiLanguage, 0, len(seeded))
		for _, lang := range seeded {
			out = append(out, tg.EmojiLanguage{LangCode: lang})
		}
		return out, nil
	}
	known := make(map[string]struct{}, len(seeded))
	for _, lang := range seeded {
		known[lang] = struct{}{}
	}
	out := make([]tg.EmojiLanguage, 0, len(requested))
	for _, lang := range requested {
		if err := validateEmojiLangCode(lang); err != nil {
			return nil, err
		}
		if _, ok := known[lang]; ok {
			out = append(out, tg.EmojiLanguage{LangCode: lang})
		}
	}
	return out, nil
}

func (r *Router) onMessagesGetEmojiURL(ctx context.Context, langCode string) (*tg.EmojiURL, error) {
	if _, _, err := r.currentUserID(ctx); err != nil {
		return nil, internalErr()
	}
	if err := validateEmojiLangCode(langCode); err != nil {
		return nil, err
	}
	base := strings.TrimRight(r.cfg.PublicBaseURL, "/")
	if base == "" {
		base = "https://t.me"
	}
	return &tg.EmojiURL{URL: base + "/emoji/" + url.PathEscape(langCode) + ".json"}, nil
}

func (r *Router) onMessagesGetDocumentByHash(ctx context.Context, req *tg.MessagesGetDocumentByHashRequest) (tg.DocumentClass, error) {
	if _, _, err := r.currentUserID(ctx); err != nil {
		return nil, internalErr()
	}
	if req == nil {
		return nil, inputRequestInvalidErr()
	}
	if len(req.SHA256) != 32 {
		return nil, mediaEmptyErr()
	}
	if req.Size <= 0 {
		return nil, mediaEmptyErr()
	}
	if strings.TrimSpace(req.MimeType) == "" || utf8.RuneCountInString(req.MimeType) > 255 {
		return nil, mediaEmptyErr()
	}
	lookup, ok := r.deps.Files.(documentHashLookup)
	if !ok || r.deps.Files == nil {
		return &tg.DocumentEmpty{ID: 0}, nil
	}
	doc, found, err := lookup.GetDocumentByHash(ctx, req.SHA256, req.Size, req.MimeType)
	if err != nil {
		return nil, internalErr()
	}
	if !found {
		return &tg.DocumentEmpty{ID: 0}, nil
	}
	// messages.getDocumentByHash is a public sticker/custom-emoji lookup: do
	// not expose private uploaded documents whose content hash was guessed.
	// FilesService enforces the same restriction, but repeat it here so every
	// FilesService implementation fails closed.
	if !doc.IsStickerLike() {
		return &tg.DocumentEmpty{ID: 0}, nil
	}
	setID, _, ok := doc.StickerSetRef()
	if !ok || setID == 0 {
		return &tg.DocumentEmpty{ID: 0}, nil
	}
	set, _, setFound, err := r.deps.Files.ResolveStickerSet(ctx, domain.StickerSetRef{Kind: domain.StickerSetRefByID, ID: setID})
	if err != nil {
		return nil, internalErr()
	}
	if !setFound || set.Deleted {
		return &tg.DocumentEmpty{ID: 0}, nil
	}
	member := false
	for _, id := range set.DocumentIDs {
		if id == doc.ID {
			member = true
			break
		}
	}
	if !member {
		return &tg.DocumentEmpty{ID: 0}, nil
	}
	return tgDocument(doc), nil
}

func (r *Router) onMessagesSearchCustomEmoji(ctx context.Context, req *tg.MessagesSearchCustomEmojiRequest) (tg.EmojiListClass, error) {
	if _, _, err := r.currentUserID(ctx); err != nil {
		return nil, internalErr()
	}
	if req == nil {
		return nil, inputRequestInvalidErr()
	}
	if utf8.RuneCountInString(req.Emoticon) == 0 || utf8.RuneCountInString(req.Emoticon) > maxStickerSearchQLength {
		return nil, limitInvalidErr()
	}
	sets, err := r.loadStickerCatalogSets(ctx, domain.StickerSetKindEmoji)
	if err != nil {
		return nil, internalErr()
	}
	ids := domain.SearchStickerDocuments(sets, domain.StickerSetKindEmoji, "", req.Emoticon, 0, maxSearchResultsLimit)
	hash := int64(tdesktopCountHash(ids))
	if req.Hash != 0 && req.Hash == hash {
		return &tg.EmojiListNotModified{}, nil
	}
	return &tg.EmojiList{Hash: hash, DocumentID: ids}, nil
}

func (r *Router) onMessagesRateTranscribedAudio(ctx context.Context, req *tg.MessagesRateTranscribedAudioRequest) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if req == nil || req.TranscriptionID <= 0 || req.MsgID <= 0 {
		return false, tgerr400("TRANSCRIPTION_FAILED")
	}
	peer, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer)
	if err != nil {
		return false, err
	}
	document, ok := r.voiceMessageDocument(ctx, userID, peer, req.MsgID)
	if !ok {
		return false, tgerr400("TRANSCRIPTION_FAILED")
	}
	svc, ok := r.deps.Transcriptions.(transcriptionRatingService)
	if !ok || svc == nil {
		return false, tgerr400("TRANSCRIPTION_FAILED")
	}
	if err := svc.RateTranscription(ctx, userID, document.ID, req.TranscriptionID, req.Good); err != nil {
		return false, tgerr400("TRANSCRIPTION_FAILED")
	}
	return true, nil
}

func (r *Router) onMessagesSendScreenshotNotification(ctx context.Context, req *tg.MessagesSendScreenshotNotificationRequest) (tg.UpdatesClass, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if req == nil {
		return nil, inputRequestInvalidErr()
	}
	if req.RandomID == 0 {
		return nil, randomIDEmptyErr()
	}
	peer, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer)
	if err != nil {
		return nil, err
	}
	if peer.Type != domain.PeerTypeUser || peer.ID == userID {
		return nil, peerIDInvalidErr()
	}
	updates, _, err := r.sendOutgoing(ctx, userID, peer, outgoingSend{
		randomID: req.RandomID,
		media: &domain.MessageMedia{
			Kind:          domain.MessageMediaKindService,
			ServiceAction: &domain.MessageServiceAction{Kind: domain.MessageServiceActionScreenshotTaken},
		},
		replyToInput: req.ReplyTo,
	})
	return updates, err
}

func (r *Router) onMessagesReadFeaturedStickers(ctx context.Context, ids []int64) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if len(ids) > 1000 {
		return false, limitInvalidErr()
	}
	for _, id := range ids {
		if id <= 0 {
			return false, inputRequestInvalidErr()
		}
	}
	if err := r.markFeaturedStickersRead(ctx, userID, ids); err != nil {
		return false, internalErr()
	}
	return true, nil
}

func (r *Router) onUsersSuggestBirthday(ctx context.Context, req *tg.UsersSuggestBirthdayRequest) (tg.UpdatesClass, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if req == nil {
		return nil, inputRequestInvalidErr()
	}
	target, found, err := r.userFromInput(ctx, userID, req.ID)
	if err != nil {
		return nil, internalErr()
	}
	if !found || target.ID == 0 || target.ID == userID {
		return nil, userIDInvalidErr()
	}
	birthday := domain.Birthday{Day: req.Birthday.Day, Month: req.Birthday.Month}
	if year, ok := req.Birthday.GetYear(); ok {
		birthday.Year = year
	}
	if !birthday.IsSet() || !domain.ValidBirthday(birthday) {
		return nil, birthdayInvalidErr()
	}
	peer := domain.Peer{Type: domain.PeerTypeUser, ID: target.ID}
	updates, _, err := r.sendOutgoing(ctx, userID, peer, outgoingSend{
		randomID: contactProfilePhotoSuggestRandomID(userID, target.ID, int64(birthday.Month*100+birthday.Day), r.clock.Now().UnixNano()),
		media: &domain.MessageMedia{
			Kind: domain.MessageMediaKindService,
			ServiceAction: &domain.MessageServiceAction{
				Kind:     domain.MessageServiceActionSuggestBirthday,
				Birthday: &birthday,
			},
		},
	})
	return updates, err
}

// resolveAttachedStickers resolves the sticker/custom-emoji set(s)
// attached to a media document. Photos have no attached stickers.
func (r *Router) resolveAttachedStickers(ctx context.Context, media tg.InputStickeredMediaClass) ([]tg.StickerSetCoveredClass, error) {
	if _, _, err := r.currentUserID(ctx); err != nil {
		return nil, internalErr()
	}
	if media == nil {
		return nil, mediaEmptyErr()
	}
	var documentID, inputAccessHash int64
	switch m := media.(type) {
	case *tg.InputStickeredMediaDocument:
		switch doc := m.ID.(type) {
		case *tg.InputDocument:
			if doc == nil {
				return []tg.StickerSetCoveredClass{}, nil
			}
			documentID = doc.ID
			inputAccessHash = doc.AccessHash
		case *tg.InputDocumentEmpty:
			return []tg.StickerSetCoveredClass{}, nil
		default:
			return []tg.StickerSetCoveredClass{}, nil
		}
	case *tg.InputStickeredMediaPhoto:
		return []tg.StickerSetCoveredClass{}, nil
	default:
		return []tg.StickerSetCoveredClass{}, nil
	}
	if documentID <= 0 || r.deps.Files == nil {
		return []tg.StickerSetCoveredClass{}, nil
	}
	docs, err := r.deps.Files.GetDocuments(ctx, []int64{documentID})
	if err != nil {
		return nil, internalErr()
	}
	if len(docs) == 0 || docs[0].ID != documentID || docs[0].AccessHash != inputAccessHash {
		return []tg.StickerSetCoveredClass{}, nil
	}
	setID, accessHash, ok := docs[0].StickerSetRef()
	if !ok {
		return []tg.StickerSetCoveredClass{}, nil
	}
	set, setDocs, found, err := r.deps.Files.ResolveStickerSet(ctx, domain.StickerSetRef{
		Kind:       domain.StickerSetRefByID,
		ID:         setID,
		AccessHash: accessHash,
	})
	if err != nil {
		return nil, internalErr()
	}
	if !found || set.Deleted {
		return []tg.StickerSetCoveredClass{}, nil
	}
	return []tg.StickerSetCoveredClass{featuredCoveredSet(set, documentsByID(setDocs))}, nil
}

// onMessagesExpandSearchResultsCalendar fetches matching messages and buckets
// them into calendar periods (one period per UTC day).
func (r *Router) onMessagesExpandSearchResultsCalendar(ctx context.Context, req *tg.MessagesGetSearchResultsCalendarRequest) (*tg.MessagesSearchResultsCalendar, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	peer, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer)
	if err != nil {
		return nil, err
	}
	data, err := r.searchResultsCalendarData(ctx, userID, peer, req)
	if err != nil {
		return nil, err
	}
	entries := data.entries
	pageStart := calendarOffsetStart(entries, req.OffsetID, req.OffsetDate)
	pageEnd := pageStart + maxSearchResultsLimit
	if pageEnd > len(entries) {
		pageEnd = len(entries)
	}
	pageEntries := entries[pageStart:pageEnd]

	periodByDay := make(map[int]*tg.SearchResultsCalendarPeriod)
	periods := make([]tg.SearchResultsCalendarPeriod, 0)
	for _, msg := range entries {
		if msg.Date == 0 {
			continue
		}
		day := msg.Date - msg.Date%86400
		p, ok := periodByDay[day]
		if !ok {
			p = &tg.SearchResultsCalendarPeriod{Date: day, MinMsgID: msg.ID, MaxMsgID: msg.ID}
			periodByDay[day] = p
		}
		if msg.ID < p.MinMsgID {
			p.MinMsgID = msg.ID
		}
		if msg.ID > p.MaxMsgID {
			p.MaxMsgID = msg.ID
		}
		p.Count++
	}
	days := make([]int, 0, len(periodByDay))
	for day := range periodByDay {
		days = append(days, day)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(days)))
	for _, day := range days {
		periods = append(periods, *periodByDay[day])
	}

	var messages []tg.MessageClass
	var chats []tg.ChatClass
	var users []tg.UserClass
	if len(pageEntries) > 0 {
		switch peer.Type {
		case domain.PeerTypeChannel:
			history := data.channelMeta
			history.Messages = append([]domain.ChannelMessage(nil), data.channel[pageStart:pageEnd]...)
			history.Count = data.total
			history = r.enrichChannelHistory(ctx, userID, history)
			messages, chats, users = calendarResponseParts(r.tgChannelHistoryMessages(ctx, userID, history))
		case domain.PeerTypeUser:
			list := r.enrichMessageList(ctx, userID, domain.MessageList{
				Messages: append([]domain.Message(nil), data.private[pageStart:pageEnd]...),
			})
			messages, chats, users = calendarResponseParts(r.tgMessagesMessages(ctx, userID, list))
		}
	}
	if peer.Type == domain.PeerTypeUser {
		chats = appendUniqueTGChats(chats, r.chatsForInputPeer(ctx, userID, req.Peer)...)
	}

	minDate := req.OffsetDate
	if len(pageEntries) > 0 {
		minDate = pageEntries[len(pageEntries)-1].Date
	}
	if minDate == 0 {
		minDate = int(r.clock.Now().Unix())
	}
	minMsgID := req.OffsetID
	if len(pageEntries) > 0 {
		minMsgID = pageEntries[len(pageEntries)-1].ID
	}
	out := &tg.MessagesSearchResultsCalendar{
		Inexact:  data.inexact,
		Count:    data.total,
		MinDate:  minDate,
		MinMsgID: minMsgID,
		Periods:  periods,
		Messages: messages,
		Chats:    chats,
		Users:    users,
	}
	if pageStart > 0 {
		out.SetOffsetIDOffset(pageStart)
	}
	return out, nil
}

func calendarResponseParts(out tg.MessagesMessagesClass) ([]tg.MessageClass, []tg.ChatClass, []tg.UserClass) {
	switch value := out.(type) {
	case *tg.MessagesMessages:
		return value.Messages, value.Chats, value.Users
	case *tg.MessagesMessagesSlice:
		return value.Messages, value.Chats, value.Users
	case *tg.MessagesChannelMessages:
		return value.Messages, value.Chats, value.Users
	default:
		return nil, nil, nil
	}
}

// onMessagesSearchResultsPositions returns the offset of each matching message.
func (r *Router) onMessagesSearchResultsPositions(ctx context.Context, req *tg.MessagesGetSearchResultsPositionsRequest) (*tg.MessagesSearchResultsPositions, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	peer, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer)
	if err != nil {
		return nil, err
	}
	data, err := r.searchResultsCalendarData(ctx, userID, peer, &tg.MessagesGetSearchResultsCalendarRequest{
		Peer: req.Peer, Filter: req.Filter, OffsetID: req.OffsetID, SavedPeerID: req.SavedPeerID,
	})
	if err != nil {
		return nil, err
	}
	limit := req.Limit
	if limit <= 0 || limit > maxSearchResultsLimit {
		limit = maxSearchResultsLimit
	}
	start := calendarOffsetStart(data.entries, req.OffsetID, 0)
	positions := make([]tg.SearchResultPosition, 0, limit)
	for i := start; i < len(data.entries) && len(positions) < limit; i++ {
		msg := data.entries[i]
		positions = append(positions, tg.SearchResultPosition{MsgID: msg.ID, Date: msg.Date, Offset: i})
	}
	return &tg.MessagesSearchResultsPositions{Count: data.total, Positions: positions}, nil
}

type calendarMessage struct {
	ID   int
	Date int
}

type calendarSearchData struct {
	entries     []calendarMessage
	private     []domain.Message
	channel     []domain.ChannelMessage
	channelMeta domain.ChannelHistory
	total       int
	inexact     bool
}

const calendarCollectLimit = 10000

func calendarOffsetStart(entries []calendarMessage, offsetID, offsetDate int) int {
	for i, entry := range entries {
		if offsetID > 0 && entry.ID >= offsetID {
			continue
		}
		if offsetDate > 0 && entry.Date > offsetDate {
			continue
		}
		return i
	}
	return len(entries)
}

func (r *Router) searchResultsCalendarData(ctx context.Context, userID int64, peer domain.Peer, req *tg.MessagesGetSearchResultsCalendarRequest) (calendarSearchData, error) {
	data := calendarSearchData{}
	var savedPeer domain.Peer
	if input, ok := req.GetSavedPeerID(); ok && input != nil {
		if peer != (domain.Peer{Type: domain.PeerTypeUser, ID: userID}) {
			return calendarSearchData{}, peerIDInvalidErr()
		}
		parsed, err := r.checkedMessageReadPeer(ctx, userID, input, false)
		if err != nil {
			return calendarSearchData{}, err
		}
		savedPeer = parsed
	}
	categories := mediaCategoriesForFilter(req.Filter)
	chatPhotosOnly := messagesSearchFilterChatPhotos(req.Filter)
	pinnedOnly := messagesSearchFilterPinned(req.Filter)
	if !messagesSearchFilterEmpty(req.Filter) && req.Filter != nil &&
		len(categories) == 0 && !chatPhotosOnly && !pinnedOnly {
		return calendarSearchData{}, filterNotSupportedErr()
	}
	switch peer.Type {
	case domain.PeerTypeChannel:
		if r.deps.Channels == nil {
			return data, nil
		}
		if len(categories) > 0 {
			cursor := 0
			for len(data.channel) < calendarCollectLimit {
				mediaReq := domain.MediaSearchRequest{
					Categories: categories,
					OffsetID:   cursor,
					Limit:      maxSearchResultsLimit,
				}
				if data.total > 0 {
					mediaReq.KnownCount = data.total
					mediaReq.HasKnownCount = true
				}
				history, err := r.deps.Channels.SearchChannelMedia(ctx, userID, peer.ID, mediaReq)
				if err != nil {
					return calendarSearchData{}, channelInvalidErr(err)
				}
				if len(data.entries) == 0 {
					data.total = history.Count
					data.channelMeta = history
					data.channelMeta.Messages = nil
				}
				if len(history.Messages) == 0 {
					break
				}
				for _, msg := range history.Messages {
					data.channel = append(data.channel, msg)
					data.entries = append(data.entries, calendarMessage{ID: msg.ID, Date: msg.Date})
				}
				lastID := history.Messages[len(history.Messages)-1].ID
				if len(history.Messages) < maxSearchResultsLimit || lastID <= 0 || lastID == cursor {
					break
				}
				cursor = lastID
			}
			if len(data.entries) >= calendarCollectLimit && len(data.entries) < data.total {
				data.inexact = true
			}
			if data.total < len(data.entries) {
				data.total = len(data.entries)
			}
			return data, nil
		}
		if chatPhotosOnly {
			// handled below by the history filter branch
		}
		cursor := 0
		for len(data.channel) < calendarCollectLimit {
			history, err := r.deps.Channels.GetHistory(ctx, userID, domain.ChannelHistoryFilter{
				ChannelID:      peer.ID,
				OffsetID:       cursor,
				PinnedOnly:     pinnedOnly,
				ChatPhotosOnly: chatPhotosOnly,
				Limit:          maxSearchResultsLimit,
				NeedTotalCount: len(data.entries) == 0,
			})
			if err != nil {
				return calendarSearchData{}, channelInvalidErr(err)
			}
			if len(data.entries) == 0 {
				data.total = history.Count
				data.channelMeta = history
				data.channelMeta.Messages = nil
			}
			if len(history.Messages) == 0 {
				break
			}
			for _, msg := range history.Messages {
				data.channel = append(data.channel, msg)
				data.entries = append(data.entries, calendarMessage{ID: msg.ID, Date: msg.Date})
			}
			lastID := history.Messages[len(history.Messages)-1].ID
			if len(history.Messages) < maxSearchResultsLimit || lastID <= 0 || lastID == cursor {
				break
			}
			cursor = lastID
		}
		if len(data.entries) < data.total {
			data.inexact = true
		}
		if data.total < len(data.entries) {
			data.total = len(data.entries)
		}
	case domain.PeerTypeUser:
		if r.deps.Messages == nil {
			return data, nil
		}
		if messagesSearchFilterChatPhotos(req.Filter) {
			return data, nil
		}
		if len(categories) > 0 {
			cursor := 0
			for len(data.private) < calendarCollectLimit {
				mediaReq := domain.MediaSearchRequest{
					Categories: categories,
					OffsetID:   cursor,
					Limit:      maxSearchResultsLimit,
					SavedPeer:  savedPeer,
				}
				if data.total > 0 {
					mediaReq.KnownCount = data.total
					mediaReq.HasKnownCount = true
				}
				list, err := r.deps.Messages.SearchPrivateMedia(ctx, userID, peer.ID, mediaReq)
				if err != nil {
					return calendarSearchData{}, internalErr()
				}
				if len(data.entries) == 0 {
					data.total = list.Count
				}
				if len(list.Messages) == 0 {
					break
				}
				for _, msg := range list.Messages {
					data.private = append(data.private, msg)
					data.entries = append(data.entries, calendarMessage{ID: msg.ID, Date: msg.Date})
				}
				lastID := list.Messages[len(list.Messages)-1].ID
				if len(list.Messages) < maxSearchResultsLimit || lastID <= 0 || lastID == cursor {
					break
				}
				cursor = lastID
			}
			if len(data.entries) >= calendarCollectLimit && len(data.entries) < data.total {
				data.inexact = true
			}
			if data.total < len(data.entries) {
				data.total = len(data.entries)
			}
			return data, nil
		}
		cursor := 0
		for len(data.private) < calendarCollectLimit {
			filter := domain.MessageFilter{
				HasPeer:        true,
				Peer:           peer,
				SavedPeer:      savedPeer,
				OffsetID:       cursor,
				Limit:          500,
				PinnedOnly:     pinnedOnly,
				NeedTotalCount: len(data.entries) == 0,
			}
			list, err := r.deps.Messages.Search(ctx, userID, filter)
			if err != nil {
				return calendarSearchData{}, internalErr()
			}
			if len(data.entries) == 0 {
				data.total = list.Count
			}
			if len(list.Messages) == 0 {
				break
			}
			for _, msg := range list.Messages {
				data.private = append(data.private, msg)
				data.entries = append(data.entries, calendarMessage{ID: msg.ID, Date: msg.Date})
			}
			lastID := list.Messages[len(list.Messages)-1].ID
			if len(list.Messages) < 500 || lastID <= 0 || lastID == cursor {
				break
			}
			cursor = lastID
		}
		if len(data.entries) < data.total {
			data.inexact = true
		}
		if data.total < len(data.entries) {
			data.total = len(data.entries)
		}
	}
	return data, nil
}
func domainAutoDownloadPreset(in tg.AutoDownloadSettings) domain.AutoDownloadPreset {
	return domain.AutoDownloadPreset{
		Disabled:                      in.Disabled,
		VideoPreloadLarge:             in.VideoPreloadLarge,
		AudioPreloadNext:              in.AudioPreloadNext,
		PhonecallsLessData:            in.PhonecallsLessData,
		StoriesPreload:                in.StoriesPreload,
		PhotoSizeMax:                  in.PhotoSizeMax,
		VideoSizeMax:                  in.VideoSizeMax,
		FileSizeMax:                   in.FileSizeMax,
		VideoUploadMaxbitrate:         in.VideoUploadMaxbitrate,
		SmallQueueActiveOperationsMax: in.SmallQueueActiveOperationsMax,
		LargeQueueActiveOperationsMax: in.LargeQueueActiveOperationsMax,
	}
}

func tgAutoDownloadPreset(in domain.AutoDownloadPreset) tg.AutoDownloadSettings {
	return tg.AutoDownloadSettings{
		Disabled:                      in.Disabled,
		VideoPreloadLarge:             in.VideoPreloadLarge,
		AudioPreloadNext:              in.AudioPreloadNext,
		PhonecallsLessData:            in.PhonecallsLessData,
		StoriesPreload:                in.StoriesPreload,
		PhotoSizeMax:                  in.PhotoSizeMax,
		VideoSizeMax:                  in.VideoSizeMax,
		FileSizeMax:                   in.FileSizeMax,
		VideoUploadMaxbitrate:         in.VideoUploadMaxbitrate,
		SmallQueueActiveOperationsMax: in.SmallQueueActiveOperationsMax,
		LargeQueueActiveOperationsMax: in.LargeQueueActiveOperationsMax,
	}
}

func tgAccountAutoDownloadSettings(in domain.AutoDownloadPresets) *tg.AccountAutoDownloadSettings {
	return &tg.AccountAutoDownloadSettings{
		Low:    tgAutoDownloadPreset(in.Low),
		Medium: tgAutoDownloadPreset(in.Medium),
		High:   tgAutoDownloadPreset(in.High),
	}
}

func (r *Router) onAccountGetAutoDownloadSettings(ctx context.Context) (*tg.AccountAutoDownloadSettings, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	settings, err := r.cachedAccountSettings(ctx, userID)
	if err != nil {
		return nil, internalErr()
	}
	return tgAccountAutoDownloadSettings(settings.AutoDownload), nil
}

func (r *Router) onAccountSaveAutoDownloadSettings(ctx context.Context, req *tg.AccountSaveAutoDownloadSettingsRequest) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if req == nil {
		return false, inputRequestInvalidErr()
	}
	preset := domainAutoDownloadPreset(req.Settings)
	if svc, ok := r.accountSettingsSvc(); ok {
		saved, err := svc.SaveAutoDownloadSettings(ctx, userID, req.Low, req.High, preset)
		if err != nil {
			return false, internalErr()
		}
		r.accountSettings.Store(userID, saved)
	}
	return true, nil
}

func (r *Router) onAccountSetAuthorizationTTL(ctx context.Context, days int) (bool, error) {
	if _, _, err := r.currentUserID(ctx); err != nil {
		return false, internalErr()
	}
	if days < 0 || days > 3650 {
		return false, tgerr400("TTL_DAYS_INVALID")
	}
	if authKeyID, ok := AuthKeyIDFrom(ctx); ok {
		if setting, ok := r.deps.Auth.(authorizationSessionSettingsService); ok {
			updated, found, err := setting.SetAuthorizationTTL(ctx, authKeyID, days)
			if err != nil {
				return false, internalErr()
			}
			if found {
				// account.setAuthorizationTTL applies to the current session only;
				// do not rewrite the account-wide default used by other sessions.
				r.invalidateAuthUserCache(updated.AuthKeyID)
			}
		}
	}
	return true, nil
}

type authorizationSessionSettingsService interface {
	UpdateAuthorizationSettings(ctx context.Context, userID, hash int64, update domain.AuthorizationSettingsUpdate) (domain.Authorization, bool, error)
	SetAuthorizationTTL(ctx context.Context, authKeyID [8]byte, days int) (domain.Authorization, bool, error)
}

func (r *Router) onAccountChangeAuthorizationSettings(ctx context.Context, req *tg.AccountChangeAuthorizationSettingsRequest) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if req == nil {
		return false, inputRequestInvalidErr()
	}
	if r.deps.Auth == nil {
		return true, nil
	}
	var update domain.AuthorizationSettingsUpdate
	if value, ok := req.GetEncryptedRequestsDisabled(); ok {
		update.EncryptedRequestsDisabled = &value
	}
	if value, ok := req.GetCallRequestsDisabled(); ok {
		update.CallRequestsDisabled = &value
	}
	if req.GetConfirmed() {
		confirmed := true
		update.Confirmed = &confirmed
	}
	hash := req.Hash
	if hash == 0 {
		if authKeyID, ok := AuthKeyIDFrom(ctx); ok {
			if current, found, authErr := r.deps.Auth.Authorization(ctx, authKeyID); authErr != nil {
				return false, internalErr()
			} else if found && current.UserID == userID {
				hash = current.Hash
			}
		}
	}
	if setting, ok := r.deps.Auth.(authorizationSessionSettingsService); ok && hash != 0 {
		updated, found, err := setting.UpdateAuthorizationSettings(ctx, userID, hash, update)
		if err != nil {
			return false, internalErr()
		}
		if !found {
			return false, tgerr400("HASH_INVALID")
		}
		r.invalidateAuthUserCache(updated.AuthKeyID)
		return true, nil
	}
	auths, err := r.deps.Auth.ListAuthorizations(ctx, userID)
	if err != nil {
		return false, internalErr()
	}
	found := hash == 0
	for _, a := range auths {
		if a.Hash == hash {
			found = true
			break
		}
	}
	if !found {
		return false, tgerr400("HASH_INVALID")
	}
	return true, nil
}

type groupCallRecordingService interface {
	SetRecording(ctx context.Context, callID int64, recordStartDate int, videoActive bool) (domain.GroupCall, bool, error)
}

func (r *Router) onPhoneSaveDefaultGroupCallJoinAs(ctx context.Context, req *tg.PhoneSaveDefaultGroupCallJoinAsRequest) (bool, error) {
	if req == nil {
		return false, inputRequestInvalidErr()
	}
	userID, err := r.phoneRequireUser(ctx)
	if err != nil {
		return false, err
	}
	peer, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.Peer)
	if err != nil {
		return false, err
	}
	if peer.Type != domain.PeerTypeChannel || peer.ID == 0 {
		return false, peerIDInvalidErr()
	}
	joinAs, err := r.checkedDomainPeerFromInputPeer(ctx, userID, req.JoinAs)
	if err != nil {
		return false, tgerr400("JOIN_AS_PEER_INVALID")
	}
	switch joinAs.Type {
	case domain.PeerTypeUser:
		if joinAs.ID != userID {
			return false, tgerr400("JOIN_AS_PEER_INVALID")
		}
	case domain.PeerTypeChannel:
		if r.deps.Channels == nil {
			return false, tgerr400("JOIN_AS_PEER_INVALID")
		}
		view, err := r.deps.Channels.GetChannel(ctx, userID, peer.ID)
		if err != nil {
			return false, groupCallForbiddenErr()
		}
		if view.Self.Status != domain.ChannelMemberActive || !channelMemberIsAdmin(view.Self) || joinAs.ID != peer.ID {
			return false, tgerr400("JOIN_AS_PEER_INVALID")
		}
	default:
		return false, tgerr400("JOIN_AS_PEER_INVALID")
	}
	if service, ok := r.deps.Channels.(channelDefaultJoinAsService); ok {
		if err := service.SaveDefaultGroupCallJoinAs(ctx, userID, peer.ID, joinAs); err != nil {
			return false, channelInvalidErr(err)
		}
	} else {
		r.callJoinAs.Store(groupCallJoinAsKey{userID: userID, channelID: peer.ID}, joinAs)
	}
	r.channelFullProjectionCache.DeletePair(userID, peer.ID)
	return true, nil
}

type channelDefaultJoinAsService interface {
	SaveDefaultGroupCallJoinAs(ctx context.Context, userID, channelID int64, peer domain.Peer) error
	GetDefaultGroupCallJoinAs(ctx context.Context, userID, channelID int64) (domain.Peer, bool, error)
}

func (r *Router) groupCallDefaultJoinAs(ctx context.Context, userID, channelID int64) (domain.Peer, bool) {
	if userID <= 0 || channelID <= 0 {
		return domain.Peer{}, false
	}
	if service, ok := r.deps.Channels.(channelDefaultJoinAsService); ok {
		if peer, found, err := service.GetDefaultGroupCallJoinAs(ctx, userID, channelID); err == nil && found {
			return peer, true
		}
	}
	if value, ok := r.callJoinAs.Load(groupCallJoinAsKey{userID: userID, channelID: channelID}); ok {
		if peer, ok := value.(domain.Peer); ok && peer.ID != 0 {
			return peer, true
		}
	}
	return domain.Peer{}, false
}

func tgPeerClassFromSavedJoinAs(peer domain.Peer) tg.InputPeerClass {
	switch peer.Type {
	case domain.PeerTypeUser:
		if peer.ID > 0 {
			return &tg.InputPeerUser{UserID: peer.ID}
		}
	case domain.PeerTypeChannel:
		if peer.ID > 0 {
			return &tg.InputPeerChannel{ChannelID: peer.ID}
		}
	}
	return nil
}

func (r *Router) onPhoneToggleGroupCallRecord(ctx context.Context, req *tg.PhoneToggleGroupCallRecordRequest) (tg.UpdatesClass, error) {
	if req == nil {
		return nil, inputRequestInvalidErr()
	}
	scope, err := r.groupCallScopeFrom(ctx, req.Call)
	if err != nil {
		return nil, err
	}
	if !scope.canManage() {
		return nil, tgerr400("CHAT_ADMIN_REQUIRED")
	}
	service, ok := r.deps.GroupCalls.(groupCallRecordingService)
	if !ok || r.deps.GroupCalls == nil {
		return nil, notImplementedErr()
	}
	// Recording title and video_portrait are optional client hints: validate the
	// title bounds, but the canonical groupCall TL object has no recording
	// title/orientation fields to persist or project, so they stay client-side.
	if rawTitle, present := req.GetTitle(); present {
		if _, valid := normalizeGroupCallTitle(rawTitle); !valid {
			return nil, titleInvalidErr()
		}
	}
	startDate := 0
	videoActive := false
	if req.Start {
		startDate = int(r.clock.Now().Unix())
		videoActive = req.Video
	}
	call, changed, err := service.SetRecording(ctx, scope.call.ID, startDate, videoActive)
	if err != nil {
		return nil, groupCallErr(err)
	}
	if changed {
		if call.Conference() {
			r.pushConferenceGroupCallUpdate(ctx, call)
		} else {
			r.pushGroupCallUpdate(ctx, scope.channel, call)
		}
	}
	update := groupCallUpdateFor(scope.channel, call, scope.userID, scope.canManage(), r.cfg.PublicBaseURL)
	return r.groupCallUpdateContainer(ctx, scope.userID, scope.channel, update, []int64{scope.userID}), nil
}

var _ = tdesktop.AutoDownloadSettings
