package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"go.uber.org/zap/zaptest"

	appaccount "telesrv/internal/app/account"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

func stickerCreatorRouter(t *testing.T) (*Router, *fakeFiles, *memory.PasswordStore, *captureSessions) {
	t.Helper()
	files := &fakeFiles{
		docs: map[int64]domain.Document{
			101: {ID: 101, AccessHash: 11, Attributes: []domain.DocumentAttribute{{Kind: domain.DocAttrSticker}}},
			102: {ID: 102, AccessHash: 12, Attributes: []domain.DocumentAttribute{{Kind: domain.DocAttrSticker}}},
			103: {ID: 103, AccessHash: 13, Attributes: []domain.DocumentAttribute{{Kind: domain.DocAttrSticker}}},
		},
		sets: map[domain.StickerSetKind][]domain.StickerSet{},
	}
	passwordStore := memory.NewPasswordStore()
	sessions := &captureSessions{}
	router := New(Config{}, Deps{
		Account:  appaccount.NewService(passwordStore, appaccount.WithUserStickerSets(passwordStore)),
		Files:    files,
		Sessions: sessions,
	}, zaptest.NewLogger(t), clock.System)
	return router, files, passwordStore, sessions
}

func TestStickersCreateStickerSetInstallsAndInvalidatesCatalog(t *testing.T) {
	r, _, store, sessions := stickerCreatorRouter(t)
	ctx := WithUserID(context.Background(), 1000000001)

	before, err := r.onMessagesGetAllStickers(ctx, 0)
	if err != nil {
		t.Fatalf("get all before create: %v", err)
	}
	if full, ok := before.(*tg.MessagesAllStickers); ok && len(full.Sets) != 0 {
		t.Fatalf("all stickers before create = %+v, want empty", full.Sets)
	}

	out, err := r.onStickersCreateStickerSet(ctx, &tg.StickersCreateStickerSetRequest{
		UserID:    &tg.InputUserSelf{},
		Title:     "Fresh Pack",
		ShortName: "fresh_pack",
		Stickers: []tg.InputStickerSetItem{{
			Document: &tg.InputDocument{ID: 101, AccessHash: 11},
			Emoji:    "🙂",
			Keywords: "fresh,happy",
		}},
	})
	if err != nil {
		t.Fatalf("create sticker set: %v", err)
	}
	full, ok := out.(*tg.MessagesStickerSet)
	if !ok {
		t.Fatalf("create result = %T, want *tg.MessagesStickerSet", out)
	}
	if full.Set.ShortName != "fresh_pack" || !full.Set.Creator || full.Set.InstalledDate == 0 {
		t.Fatalf("created set = %+v, want creator installed fresh_pack", full.Set)
	}
	if len(full.Packs) != 1 || len(full.Keywords) != 1 || len(full.Documents) != 1 {
		t.Fatalf("created payload packs=%d keywords=%d docs=%d, want 1/1/1", len(full.Packs), len(full.Keywords), len(full.Documents))
	}
	if got := installedStickerSetIDs(t, store, ctx, 1000000001, domain.StickerSetKindStickers, nil); len(got) != 1 || got[0] != full.Set.ID {
		t.Fatalf("installed created set ids = %v, want [%d]", got, full.Set.ID)
	}
	assertStickerSetsUpdate(t, sessions.lastUserPush(), domain.StickerSetKindStickers, nil)

	owned, err := r.onMessagesGetMyStickers(ctx, &tg.MessagesGetMyStickersRequest{Limit: 10})
	if err != nil {
		t.Fatalf("get my stickers: %v", err)
	}
	if owned.Count != 1 || len(owned.Sets) != 1 {
		t.Fatalf("my stickers = count %d sets %d, want one created set", owned.Count, len(owned.Sets))
	}

	after, err := r.onMessagesGetAllStickers(ctx, 0)
	if err != nil {
		t.Fatalf("get all after create: %v", err)
	}
	all, ok := after.(*tg.MessagesAllStickers)
	if !ok {
		t.Fatalf("all after create = %T, want *tg.MessagesAllStickers", after)
	}
	if len(all.Sets) != 1 || all.Sets[0].ID != full.Set.ID {
		t.Fatalf("all after create = %+v, want created set", all.Sets)
	}

	available, err := r.onStickersCheckShortName(ctx, "fresh_pack")
	if err != nil {
		t.Fatalf("check short name: %v", err)
	}
	if available {
		t.Fatalf("fresh_pack available = true, want false after create")
	}
}

func TestStickersCreateStickerSetRejectsBadDocumentAccessHash(t *testing.T) {
	r, _, _, _ := stickerCreatorRouter(t)
	ctx := WithUserID(context.Background(), 1000000001)

	out, err := r.onStickersCreateStickerSet(ctx, &tg.StickersCreateStickerSetRequest{
		UserID:    &tg.InputUserSelf{},
		Title:     "Fresh Pack",
		ShortName: "fresh_pack",
		Stickers: []tg.InputStickerSetItem{{
			Document: &tg.InputDocument{ID: 101, AccessHash: 999},
			Emoji:    "🙂",
		}},
	})
	if out != nil || !tgerr.Is(err, "STICKER_FILE_INVALID") {
		t.Fatalf("create with bad document hash = %T %v, want STICKER_FILE_INVALID", out, err)
	}
}

func TestStickersSuggestAndCheckShortNameValidation(t *testing.T) {
	r, _, _, _ := stickerCreatorRouter(t)
	ctx := WithUserID(context.Background(), 1000000001)

	suggested, err := r.onStickersSuggestShortName(ctx, "Fresh Pack")
	if err != nil {
		t.Fatalf("suggest short name: %v", err)
	}
	if suggested.ShortName == "" {
		t.Fatalf("suggested short name empty")
	}
	if ok, err := r.onStickersCheckShortName(ctx, "bad!"); ok || !tgerr.Is(err, "SHORT_NAME_INVALID") {
		t.Fatalf("check invalid short name = %v %v, want SHORT_NAME_INVALID", ok, err)
	}
}

func TestStickersManageCreatedStickerSetRPCs(t *testing.T) {
	r, files, _, sessions := stickerCreatorRouter(t)
	ctx := WithUserID(context.Background(), 1000000001)

	created, err := r.onStickersCreateStickerSet(ctx, &tg.StickersCreateStickerSetRequest{
		UserID:    &tg.InputUserSelf{},
		Title:     "Fresh Pack",
		ShortName: "fresh_pack",
		Stickers: []tg.InputStickerSetItem{{
			Document: &tg.InputDocument{ID: 101, AccessHash: 11},
			Emoji:    "🙂",
		}},
	})
	if err != nil {
		t.Fatalf("create sticker set: %v", err)
	}
	full := created.(*tg.MessagesStickerSet)
	setInput := &tg.InputStickerSetID{ID: full.Set.ID, AccessHash: full.Set.AccessHash}

	added, err := r.onStickersAddStickerToSet(ctx, &tg.StickersAddStickerToSetRequest{
		Stickerset: setInput,
		Sticker: tg.InputStickerSetItem{
			Document: &tg.InputDocument{ID: 102, AccessHash: 12},
			Emoji:    "😄",
			Keywords: "smile",
		},
	})
	if err != nil {
		t.Fatalf("add sticker: %v", err)
	}
	addedFull := added.(*tg.MessagesStickerSet)
	if addedFull.Set.Count != 2 || len(addedFull.Documents) != 2 || len(addedFull.Keywords) != 1 {
		t.Fatalf("after add count=%d docs=%d keywords=%d, want 2/2/1", addedFull.Set.Count, len(addedFull.Documents), len(addedFull.Keywords))
	}
	assertStickerSetsUpdate(t, sessions.lastUserPush(), domain.StickerSetKindStickers, nil)

	moved, err := r.onStickersChangeStickerPosition(ctx, &tg.StickersChangeStickerPositionRequest{
		Sticker:  &tg.InputDocument{ID: 102, AccessHash: 12},
		Position: 0,
	})
	if err != nil {
		t.Fatalf("change sticker position: %v", err)
	}
	movedFull := moved.(*tg.MessagesStickerSet)
	if len(movedFull.Documents) != 2 || tgDocumentID(movedFull.Documents[0]) != 102 {
		t.Fatalf("documents after move = %+v, want doc 102 first", movedFull.Documents)
	}

	renamed, err := r.onStickersRenameStickerSet(ctx, &tg.StickersRenameStickerSetRequest{
		Stickerset: &tg.InputStickerSetShortName{ShortName: "fresh_pack"},
		Title:      "Renamed Pack",
	})
	if err != nil {
		t.Fatalf("rename sticker set: %v", err)
	}
	renamedFull := renamed.(*tg.MessagesStickerSet)
	if renamedFull.Set.Title != "Renamed Pack" {
		t.Fatalf("renamed title = %q, want Renamed Pack", renamedFull.Set.Title)
	}

	removed, err := r.onStickersRemoveStickerFromSet(ctx, &tg.InputDocument{ID: 102, AccessHash: 12})
	if err != nil {
		t.Fatalf("remove sticker: %v", err)
	}
	removedFull := removed.(*tg.MessagesStickerSet)
	if removedFull.Set.Count != 1 || len(removedFull.Documents) != 1 || tgDocumentID(removedFull.Documents[0]) != 101 {
		t.Fatalf("after remove count=%d docs=%+v, want only doc 101", removedFull.Set.Count, removedFull.Documents)
	}

	ok, err := r.onStickersDeleteStickerSet(ctx, setInput)
	if err != nil || !ok {
		t.Fatalf("delete sticker set = %v %v, want true nil", ok, err)
	}
	if _, _, found, err := files.ResolveStickerSet(ctx, domain.StickerSetRef{Kind: domain.StickerSetRefByShortName, ShortName: "fresh_pack"}); err != nil || found {
		t.Fatalf("resolve deleted set = found %v err %v, want miss", found, err)
	}
}

func TestStickersManageCreatedStickerSetRejectsNonCreator(t *testing.T) {
	r, _, _, _ := stickerCreatorRouter(t)
	ownerCtx := WithUserID(context.Background(), 1000000001)

	created, err := r.onStickersCreateStickerSet(ownerCtx, &tg.StickersCreateStickerSetRequest{
		UserID:    &tg.InputUserSelf{},
		Title:     "Fresh Pack",
		ShortName: "fresh_pack",
		Stickers: []tg.InputStickerSetItem{{
			Document: &tg.InputDocument{ID: 101, AccessHash: 11},
			Emoji:    "🙂",
		}},
	})
	if err != nil {
		t.Fatalf("create sticker set: %v", err)
	}
	full := created.(*tg.MessagesStickerSet)
	otherCtx := WithUserID(context.Background(), 1000000002)
	out, err := r.onStickersAddStickerToSet(otherCtx, &tg.StickersAddStickerToSetRequest{
		Stickerset: &tg.InputStickerSetID{ID: full.Set.ID, AccessHash: full.Set.AccessHash},
		Sticker: tg.InputStickerSetItem{
			Document: &tg.InputDocument{ID: 102, AccessHash: 12},
			Emoji:    "😄",
		},
	})
	if out != nil || !tgerr.Is(err, "STICKERSET_INVALID") {
		t.Fatalf("non-creator add = %T %v, want STICKERSET_INVALID", out, err)
	}
}

func TestStickersChangeReplaceAndThumbRPCs(t *testing.T) {
	r, files, _, sessions := stickerCreatorRouter(t)
	files.docs[103] = domain.Document{ID: 103, AccessHash: 13, Attributes: []domain.DocumentAttribute{{Kind: domain.DocAttrSticker}}}
	files.docs[301] = domain.Document{
		ID: 301, AccessHash: 301, DCID: 2,
		Thumbs: []domain.PhotoSize{{Kind: domain.PhotoSizeKindPath, Type: "j", Bytes: []byte{1}}},
	}
	files.docs[501] = domain.Document{ID: 501, AccessHash: 51, Attributes: []domain.DocumentAttribute{{Kind: domain.DocAttrCustomEmoji}}}
	files.docs[502] = domain.Document{ID: 502, AccessHash: 52, Attributes: []domain.DocumentAttribute{{Kind: domain.DocAttrCustomEmoji}}}
	ctx := WithUserID(context.Background(), 1000000001)

	created, err := r.onStickersCreateStickerSet(ctx, &tg.StickersCreateStickerSetRequest{
		UserID:    &tg.InputUserSelf{},
		Title:     "Fresh Pack",
		ShortName: "fresh_pack",
		Stickers: []tg.InputStickerSetItem{
			{Document: &tg.InputDocument{ID: 101, AccessHash: 11}, Emoji: "a"},
			{Document: &tg.InputDocument{ID: 102, AccessHash: 12}, Emoji: "b"},
		},
	})
	if err != nil {
		t.Fatalf("create sticker set: %v", err)
	}
	createdFull := created.(*tg.MessagesStickerSet)
	oldHash := createdFull.Set.Hash
	setInput := &tg.InputStickerSetID{ID: createdFull.Set.ID, AccessHash: createdFull.Set.AccessHash}

	change := &tg.StickersChangeStickerRequest{Sticker: &tg.InputDocument{ID: 101, AccessHash: 11}}
	change.SetEmoji("c")
	change.SetKeywords("one, two")
	changed, err := r.onStickersChangeSticker(ctx, change)
	if err != nil {
		t.Fatalf("change sticker: %v", err)
	}
	changedFull := changed.(*tg.MessagesStickerSet)
	if changedFull.Set.Hash == oldHash {
		t.Fatalf("change sticker hash unchanged")
	}
	if len(changedFull.Packs) != 2 || changedFull.Packs[0].Emoticon != "b" || changedFull.Packs[1].Emoticon != "c" {
		t.Fatalf("packs after change = %+v", changedFull.Packs)
	}
	if len(changedFull.Keywords) != 1 || len(changedFull.Keywords[0].Keyword) != 2 {
		t.Fatalf("keywords after change = %+v", changedFull.Keywords)
	}
	firstDoc := changedFull.Documents[0].(*tg.Document)
	stickerAttr, ok := firstDoc.Attributes[0].(*tg.DocumentAttributeSticker)
	if !ok || stickerAttr.Alt != "c" {
		t.Fatalf("document attribute after change = %+v", firstDoc.Attributes)
	}
	assertStickerSetsUpdate(t, sessions.lastUserPush(), domain.StickerSetKindStickers, nil)

	badMask := &tg.StickersChangeStickerRequest{Sticker: &tg.InputDocument{ID: 101, AccessHash: 11}}
	badMask.SetMaskCoords(tg.MaskCoords{N: 1, Zoom: 1})
	if out, err := r.onStickersChangeSticker(ctx, badMask); out != nil || !tgerr.Is(err, "STICKER_MASK_COORDS_INVALID") {
		t.Fatalf("mask coords on normal set = %T %v, want STICKER_MASK_COORDS_INVALID", out, err)
	}

	replaced, err := r.onStickersReplaceSticker(ctx, &tg.StickersReplaceStickerRequest{
		Sticker: &tg.InputDocument{ID: 101, AccessHash: 11},
		NewSticker: tg.InputStickerSetItem{
			Document: &tg.InputDocument{ID: 103, AccessHash: 13},
			Emoji:    "d",
			Keywords: "fresh",
		},
	})
	if err != nil {
		t.Fatalf("replace sticker: %v", err)
	}
	replacedFull := replaced.(*tg.MessagesStickerSet)
	if len(replacedFull.Documents) != 2 || tgDocumentID(replacedFull.Documents[0]) != 103 || tgDocumentID(replacedFull.Documents[1]) != 102 {
		t.Fatalf("documents after replace = %+v", replacedFull.Documents)
	}
	if len(replacedFull.Packs) != 2 || replacedFull.Packs[1].Emoticon != "d" {
		t.Fatalf("packs after replace = %+v", replacedFull.Packs)
	}
	if len(replacedFull.Keywords) != 1 || replacedFull.Keywords[0].DocumentID != 103 {
		t.Fatalf("keywords after replace = %+v", replacedFull.Keywords)
	}

	thumbReq := &tg.StickersSetStickerSetThumbRequest{Stickerset: setInput}
	thumbReq.SetThumb(&tg.InputDocument{ID: 301, AccessHash: 301})
	thumbed, err := r.onStickersSetStickerSetThumb(ctx, thumbReq)
	if err != nil {
		t.Fatalf("set sticker set thumb: %v", err)
	}
	thumbedFull := thumbed.(*tg.MessagesStickerSet)
	if id, ok := thumbedFull.Set.GetThumbDocumentID(); !ok || id != 301 {
		t.Fatalf("thumb document id = %d/%v, want 301", id, ok)
	}
	if len(thumbedFull.Set.Thumbs) != 1 {
		t.Fatalf("thumb payload = %+v, want one path size", thumbedFull.Set.Thumbs)
	}
	cleared, err := r.onStickersSetStickerSetThumb(ctx, &tg.StickersSetStickerSetThumbRequest{Stickerset: setInput})
	if err != nil {
		t.Fatalf("clear sticker set thumb: %v", err)
	}
	if id, ok := cleared.(*tg.MessagesStickerSet).Set.GetThumbDocumentID(); ok || id != 0 {
		t.Fatalf("cleared thumb document id = %d/%v, want absent", id, ok)
	}

	emojiCreated, err := r.onStickersCreateStickerSet(ctx, &tg.StickersCreateStickerSetRequest{
		UserID:    &tg.InputUserSelf{},
		Title:     "Emoji Pack",
		ShortName: "emoji_pack",
		Emojis:    true,
		Stickers: []tg.InputStickerSetItem{
			{Document: &tg.InputDocument{ID: 501, AccessHash: 51}, Emoji: "x"},
			{Document: &tg.InputDocument{ID: 502, AccessHash: 52}, Emoji: "y"},
		},
	})
	if err != nil {
		t.Fatalf("create emoji sticker set: %v", err)
	}
	emojiSetInput := &tg.InputStickerSetID{ID: emojiCreated.(*tg.MessagesStickerSet).Set.ID, AccessHash: emojiCreated.(*tg.MessagesStickerSet).Set.AccessHash}
	emojiReq := &tg.StickersSetStickerSetThumbRequest{Stickerset: emojiSetInput}
	emojiReq.SetThumbDocumentID(502)
	emojiThumb, err := r.onStickersSetStickerSetThumb(ctx, emojiReq)
	if err != nil {
		t.Fatalf("select custom emoji thumb: %v (set=%+v flags=%v)", err, emojiCreated, emojiReq.Flags)
	}
	if id, ok := emojiThumb.(*tg.MessagesStickerSet).Set.GetThumbDocumentID(); !ok || id != 502 {
		t.Fatalf("custom emoji thumb id = %d/%v, want 502", id, ok)
	}
	fallbackReq := &tg.StickersSetStickerSetThumbRequest{Stickerset: emojiSetInput}
	fallbackReq.SetThumbDocumentID(0)
	fallback, err := r.onStickersSetStickerSetThumb(ctx, fallbackReq)
	if err != nil {
		t.Fatalf("fallback custom emoji thumb: %v", err)
	}
	if id, ok := fallback.(*tg.MessagesStickerSet).Set.GetThumbDocumentID(); !ok || id != 501 {
		t.Fatalf("fallback custom emoji thumb id = %d/%v, want 501", id, ok)
	}
	badEmojiReq := &tg.StickersSetStickerSetThumbRequest{Stickerset: emojiSetInput}
	badEmojiReq.SetThumb(&tg.InputDocument{ID: 301, AccessHash: 301})
	if out, err := r.onStickersSetStickerSetThumb(ctx, badEmojiReq); out != nil || !tgerr.Is(err, "PACK_TYPE_INVALID") {
		t.Fatalf("normal thumb on emoji set = %T %v, want PACK_TYPE_INVALID", out, err)
	}
}

func tgDocumentID(doc tg.DocumentClass) int64 {
	if d, ok := doc.(*tg.Document); ok && d != nil {
		return d.ID
	}
	return 0
}
