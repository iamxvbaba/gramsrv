package files

import (
	"context"
	"strings"

	"telesrv/internal/domain"
)

func (s *Service) AddStickerToSet(ctx context.Context, actorUserID int64, ref domain.StickerSetRef, item domain.StickerSetItemInput) (domain.StickerSet, []domain.Document, error) {
	set, docs, err := s.resolveOwnedStickerSet(ctx, actorUserID, ref)
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	if len(set.DocumentIDs) >= domain.MaxStickerSetItems {
		return domain.StickerSet{}, nil, domain.ErrStickerSetTooMuch
	}
	doc, err := s.loadStickerMaterialDocument(ctx, item.DocumentID, item.DocumentAccessHash)
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	sourceDocID := doc.ID
	doc, err = s.materialDocumentForStickerSet(ctx, doc, set.ID)
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	clonedID := int64(0)
	if doc.ID != sourceDocID {
		clonedID = doc.ID
	}
	committed := false
	if clonedID != 0 {
		defer func() {
			if !committed {
				s.rollbackClonedStickerDocument(ctx, clonedID)
			}
		}()
	}
	if containsInt64(set.DocumentIDs, doc.ID) {
		committed = true
		return set, docs, nil
	}
	emoji := strings.TrimSpace(item.Emoji)
	if err := validateStickerEmoji(emoji); err != nil {
		return domain.StickerSet{}, nil, err
	}
	doc, err = s.prepareStickerSetDocument(ctx, doc, set, emoji)
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	doc, err = applyStickerMaskCoords(doc, set, item.MaskCoords)
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	set.DocumentIDs = append(set.DocumentIDs, doc.ID)
	set.Count = len(set.DocumentIDs)
	set.Packs = addDocumentToStickerPacks(set.Packs, emoji, doc.ID)
	set.Keywords = upsertStickerKeywords(set.Keywords, parseStickerKeywords(doc.ID, item.Keywords))
	if set.ThumbDocumentID == 0 {
		setStickerSetThumbFromDocument(&set, doc)
	}
	set.Hash = stickerSetHash(set)
	docs = append(docs, doc)
	updated, ordered, err := s.persistStickerSetMutation(ctx, set, docs, []domain.Document{doc})
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	committed = true
	return updated, ordered, nil
}

func (s *Service) RemoveStickerFromSet(ctx context.Context, actorUserID int64, documentID int64, accessHash int64) (domain.StickerSet, []domain.Document, error) {
	doc, err := s.loadStickerInputDocument(ctx, documentID, accessHash)
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	setID, setAccessHash, ok := doc.StickerSetRef()
	if !ok || setID == 0 {
		return domain.StickerSet{}, nil, domain.ErrStickerSetFileInvalid
	}
	set, docs, err := s.resolveOwnedStickerSet(ctx, actorUserID, domain.StickerSetRef{Kind: domain.StickerSetRefByID, ID: setID, AccessHash: setAccessHash})
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	if len(set.DocumentIDs) <= 1 {
		return domain.StickerSet{}, nil, domain.ErrStickerSetEmpty
	}
	idx := indexInt64(set.DocumentIDs, documentID)
	if idx < 0 {
		return domain.StickerSet{}, nil, domain.ErrStickerSetFileInvalid
	}
	set.DocumentIDs = removeInt64At(set.DocumentIDs, idx)
	set.Count = len(set.DocumentIDs)
	set.Packs = removeDocumentFromStickerPacks(set.Packs, documentID)
	set.Keywords = removeStickerKeywords(set.Keywords, documentID)
	doc = detachStickerSetFromDocument(doc)
	docs = removeDocumentByID(docs, documentID)
	if set.ThumbDocumentID == documentID {
		clearStickerSetThumb(&set)
		if len(docs) > 0 {
			setStickerSetThumbFromDocument(&set, docs[0])
		}
	}
	set.Hash = stickerSetHash(set)
	return s.persistStickerSetMutation(ctx, set, docs, []domain.Document{doc})
}

func (s *Service) ChangeStickerPosition(ctx context.Context, actorUserID int64, documentID int64, accessHash int64, position int) (domain.StickerSet, []domain.Document, error) {
	doc, err := s.loadStickerInputDocument(ctx, documentID, accessHash)
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	setID, setAccessHash, ok := doc.StickerSetRef()
	if !ok || setID == 0 {
		return domain.StickerSet{}, nil, domain.ErrStickerSetFileInvalid
	}
	set, docs, err := s.resolveOwnedStickerSet(ctx, actorUserID, domain.StickerSetRef{Kind: domain.StickerSetRefByID, ID: setID, AccessHash: setAccessHash})
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	if position < 0 || position >= len(set.DocumentIDs) {
		return domain.StickerSet{}, nil, domain.ErrStickerSetPositionInvalid
	}
	from := indexInt64(set.DocumentIDs, documentID)
	if from < 0 {
		return domain.StickerSet{}, nil, domain.ErrStickerSetFileInvalid
	}
	set.DocumentIDs = moveInt64(set.DocumentIDs, from, position)
	docs = orderDocuments(docs, set.DocumentIDs)
	set.Hash = stickerSetHash(set)
	return s.persistStickerSetMutation(ctx, set, docs, nil)
}

func (s *Service) RenameStickerSet(ctx context.Context, actorUserID int64, ref domain.StickerSetRef, title string) (domain.StickerSet, []domain.Document, error) {
	set, docs, err := s.resolveOwnedStickerSet(ctx, actorUserID, ref)
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	title = strings.TrimSpace(title)
	if err := validateStickerSetTitle(title); err != nil {
		return domain.StickerSet{}, nil, err
	}
	set.Title = title
	set.Hash = stickerSetHash(set)
	return s.persistStickerSetMutation(ctx, set, docs, nil)
}

func (s *Service) DeleteStickerSet(ctx context.Context, actorUserID int64, ref domain.StickerSetRef) (domain.StickerSetKind, error) {
	set, _, err := s.resolveOwnedStickerSet(ctx, actorUserID, ref)
	if err != nil {
		return "", err
	}
	if err := s.media.DeleteStickerSet(ctx, set.ID, actorUserID); err != nil {
		return "", err
	}
	s.deleteCachedStickerSet(set)
	return set.Kind, nil
}

// AdminSetStickerSetArchived toggles a set's archived flag with no ownership
// check, so admins can hide or show seed-imported and user-created packs.
func (s *Service) AdminSetStickerSetArchived(ctx context.Context, setID int64, archived bool) (bool, error) {
	set, found, err := s.media.GetStickerSetByID(ctx, setID)
	if err != nil {
		return false, err
	}
	if !found || set.Deleted {
		return false, domain.ErrStickerSetInvalid
	}
	if set.Archived == archived {
		return false, nil
	}
	set.Archived = archived
	if err := s.media.UpdateStickerSet(ctx, set, nil); err != nil {
		return false, err
	}
	s.deleteCachedStickerSet(set)
	return true, nil
}

// AdminSetStickerSetSortOrder updates catalog ordering with no ownership
// check. It only changes sticker_sets metadata and does not affect message
// history, document rows, or PTS state.
func (s *Service) AdminSetStickerSetSortOrder(ctx context.Context, setID int64, order int) (bool, error) {
	set, found, err := s.media.GetStickerSetByID(ctx, setID)
	if err != nil {
		return false, err
	}
	if !found || set.Deleted {
		return false, domain.ErrStickerSetInvalid
	}
	if set.SortOrder == order {
		return false, nil
	}
	set.SortOrder = order
	if err := s.media.UpdateStickerSet(ctx, set, nil); err != nil {
		return false, err
	}
	s.deleteCachedStickerSet(set)
	return true, nil
}

// AdminRenameStickerSet renames a set with no ownership check.
func (s *Service) AdminRenameStickerSet(ctx context.Context, setID int64, title string) (domain.StickerSet, error) {
	title = strings.TrimSpace(title)
	if err := validateStickerSetTitle(title); err != nil {
		return domain.StickerSet{}, err
	}
	set, found, err := s.media.GetStickerSetByID(ctx, setID)
	if err != nil {
		return domain.StickerSet{}, err
	}
	if !found || set.Deleted {
		return domain.StickerSet{}, domain.ErrStickerSetInvalid
	}
	set.Title = title
	set.Hash = stickerSetHash(set)
	if err := s.media.UpdateStickerSet(ctx, set, nil); err != nil {
		return domain.StickerSet{}, err
	}
	s.deleteCachedStickerSet(set)
	return set, nil
}

// AdminDeleteStickerSet soft-deletes a set with no ownership check. Seed
// imports can recreate static packs on restart if their source files are still
// present; this method only removes the DB-visible pack row.
func (s *Service) AdminDeleteStickerSet(ctx context.Context, setID int64) (domain.StickerSetKind, error) {
	set, found, err := s.media.GetStickerSetByID(ctx, setID)
	if err != nil {
		return "", err
	}
	if !found || set.Deleted {
		return "", domain.ErrStickerSetInvalid
	}
	if err := s.media.AdminDeleteStickerSet(ctx, setID); err != nil {
		return "", err
	}
	s.deleteCachedStickerSet(set)
	return set.Kind, nil
}

func (s *Service) resolveOwnedStickerSet(ctx context.Context, actorUserID int64, ref domain.StickerSetRef) (domain.StickerSet, []domain.Document, error) {
	if actorUserID <= 0 {
		return domain.StickerSet{}, nil, domain.ErrStickerSetCreatorInvalid
	}
	if ref.Kind != domain.StickerSetRefByID && ref.Kind != domain.StickerSetRefByShortName {
		return domain.StickerSet{}, nil, domain.ErrStickerSetInvalid
	}
	set, docs, found, err := s.ResolveStickerSet(ctx, ref)
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	if !found || set.ID == 0 || set.Deleted {
		return domain.StickerSet{}, nil, domain.ErrStickerSetInvalid
	}
	if ref.Kind == domain.StickerSetRefByID && set.AccessHash != ref.AccessHash {
		return domain.StickerSet{}, nil, domain.ErrStickerSetInvalid
	}
	if set.CreatorUserID != actorUserID {
		return domain.StickerSet{}, nil, domain.ErrStickerSetNotOwned
	}
	return set, docs, nil
}

func (s *Service) loadStickerInputDocument(ctx context.Context, documentID int64, accessHash int64) (domain.Document, error) {
	if documentID == 0 || accessHash == 0 {
		return domain.Document{}, domain.ErrStickerSetFileInvalid
	}
	docs, err := s.media.GetDocuments(ctx, []int64{documentID})
	if err != nil {
		return domain.Document{}, err
	}
	if len(docs) != 1 || docs[0].ID != documentID || docs[0].AccessHash != accessHash || !docs[0].IsStickerLike() {
		return domain.Document{}, domain.ErrStickerSetFileInvalid
	}
	return docs[0], nil
}

func (s *Service) loadStickerMaterialDocument(ctx context.Context, documentID int64, accessHash int64) (domain.Document, error) {
	if documentID == 0 || accessHash == 0 {
		return domain.Document{}, domain.ErrStickerSetFileInvalid
	}
	docs, err := s.media.GetDocuments(ctx, []int64{documentID})
	if err != nil {
		return domain.Document{}, err
	}
	if len(docs) != 1 || docs[0].ID != documentID || docs[0].AccessHash != accessHash || !docs[0].IsStickerSetMaterial() {
		return domain.Document{}, domain.ErrStickerSetFileInvalid
	}
	return docs[0], nil
}

func (s *Service) persistStickerSetMutation(ctx context.Context, set domain.StickerSet, docs []domain.Document, changedDocs []domain.Document) (domain.StickerSet, []domain.Document, error) {
	if err := s.media.UpdateStickerSet(ctx, set, changedDocs); err != nil {
		return domain.StickerSet{}, nil, err
	}
	ordered := orderDocuments(docs, set.DocumentIDs)
	s.cacheStickerSet(set, ordered)
	return set, ordered, nil
}

func (s *Service) deleteCachedStickerSet(set domain.StickerSet) {
	if s.stickerSetNegCache != nil {
		s.stickerSetNegCache.put(domain.StickerSetRef{Kind: domain.StickerSetRefByID, ID: set.ID})
		if set.ShortName != "" {
			s.stickerSetNegCache.put(domain.StickerSetRef{Kind: domain.StickerSetRefByShortName, ShortName: set.ShortName})
		}
	}
	if s.stickerSetCache != nil {
		s.stickerSetCache.delete(set)
	}
}

func addDocumentToStickerPacks(packs []domain.StickerPack, emoji string, documentID int64) []domain.StickerPack {
	out := copyStickerPacks(packs)
	for i := range out {
		if out[i].Emoticon == emoji {
			if !containsInt64(out[i].DocumentIDs, documentID) {
				out[i].DocumentIDs = append(out[i].DocumentIDs, documentID)
			}
			return out
		}
	}
	return append(out, domain.StickerPack{Emoticon: emoji, DocumentIDs: []int64{documentID}})
}

func removeDocumentFromStickerPacks(packs []domain.StickerPack, documentID int64) []domain.StickerPack {
	out := make([]domain.StickerPack, 0, len(packs))
	for _, pack := range packs {
		ids := removeInt64Value(pack.DocumentIDs, documentID)
		if len(ids) == 0 {
			continue
		}
		out = append(out, domain.StickerPack{Emoticon: pack.Emoticon, DocumentIDs: ids})
	}
	return out
}

func upsertStickerKeywords(in []domain.StickerKeyword, kw domain.StickerKeyword) []domain.StickerKeyword {
	out := removeStickerKeywords(in, kw.DocumentID)
	if len(kw.Keywords) == 0 {
		return out
	}
	return append(out, kw)
}

func removeStickerKeywords(in []domain.StickerKeyword, documentID int64) []domain.StickerKeyword {
	out := make([]domain.StickerKeyword, 0, len(in))
	for _, kw := range in {
		if kw.DocumentID == documentID {
			continue
		}
		out = append(out, domain.StickerKeyword{DocumentID: kw.DocumentID, Keywords: append([]string(nil), kw.Keywords...)})
	}
	return out
}

func detachStickerSetFromDocument(doc domain.Document) domain.Document {
	attrs := append([]domain.DocumentAttribute(nil), doc.Attributes...)
	for i := range attrs {
		if attrs[i].Kind != domain.DocAttrSticker && attrs[i].Kind != domain.DocAttrCustomEmoji {
			continue
		}
		attrs[i].StickerSetID = 0
		attrs[i].StickerSetAccessHash = 0
		attrs[i].Mask = false
		attrs[i].MaskCoords = nil
		attrs[i].TextColor = false
		break
	}
	doc.Attributes = attrs
	return doc
}

func setStickerSetThumbFromDocument(set *domain.StickerSet, doc domain.Document) {
	set.ThumbDocumentID = doc.ID
	set.Thumbs = copyPhotoSizes(doc.Thumbs)
	set.ThumbDCID = doc.DCID
	set.ThumbVersion = 0
	if len(set.Thumbs) > 0 {
		set.ThumbVersion = 1
	}
}

func clearStickerSetThumb(set *domain.StickerSet) {
	set.ThumbDocumentID = 0
	set.Thumbs = nil
	set.ThumbDCID = 0
	set.ThumbVersion = 0
}

func copyStickerPacks(packs []domain.StickerPack) []domain.StickerPack {
	out := append([]domain.StickerPack(nil), packs...)
	for i := range out {
		out[i].DocumentIDs = append([]int64(nil), out[i].DocumentIDs...)
	}
	return out
}

func containsInt64(in []int64, value int64) bool {
	return indexInt64(in, value) >= 0
}

func indexInt64(in []int64, value int64) int {
	for i, v := range in {
		if v == value {
			return i
		}
	}
	return -1
}

func removeInt64At(in []int64, idx int) []int64 {
	out := append([]int64(nil), in[:idx]...)
	return append(out, in[idx+1:]...)
}

func removeInt64Value(in []int64, value int64) []int64 {
	out := make([]int64, 0, len(in))
	for _, v := range in {
		if v != value {
			out = append(out, v)
		}
	}
	return out
}

func moveInt64(in []int64, from, to int) []int64 {
	out := append([]int64(nil), in...)
	if from == to {
		return out
	}
	value := out[from]
	out = append(out[:from], out[from+1:]...)
	if to >= len(out) {
		return append(out, value)
	}
	out = append(out[:to], append([]int64{value}, out[to:]...)...)
	return out
}

func removeDocumentByID(docs []domain.Document, documentID int64) []domain.Document {
	out := make([]domain.Document, 0, len(docs))
	for _, doc := range docs {
		if doc.ID != documentID {
			out = append(out, doc)
		}
	}
	return out
}

// ChangeSticker applies stickers.changeSticker to one document owned by a
// sticker set creator: emoji list, keywords, and mask coordinates. The set
// hash changes even for metadata that is not part of the structural set hash
// (keywords and mask coordinates) so clients discard cached set payloads.
func (s *Service) ChangeSticker(ctx context.Context, actorUserID int64, documentID int64, accessHash int64, change domain.StickerChange) (domain.StickerSet, []domain.Document, error) {
	doc, err := s.loadStickerInputDocument(ctx, documentID, accessHash)
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	setID, setAccessHash, ok := doc.StickerSetRef()
	if !ok || setID == 0 {
		return domain.StickerSet{}, nil, domain.ErrStickerSetFileInvalid
	}
	set, docs, err := s.resolveOwnedStickerSet(ctx, actorUserID, domain.StickerSetRef{Kind: domain.StickerSetRefByID, ID: setID, AccessHash: setAccessHash})
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	docIdx := documentIndexByID(docs, documentID)
	if docIdx < 0 || indexInt64(set.DocumentIDs, documentID) < 0 {
		return domain.StickerSet{}, nil, domain.ErrStickerSetFileInvalid
	}
	oldHash := set.Hash
	isMaskSet := set.Kind == domain.StickerSetKindMasks || set.Masks
	if change.MaskCoords != nil {
		if !isMaskSet || !change.MaskCoords.Valid() {
			return domain.StickerSet{}, nil, domain.ErrStickerSetMaskCoordsInvalid
		}
		if change.Keywords != nil && strings.TrimSpace(*change.Keywords) != "" {
			return domain.StickerSet{}, nil, domain.ErrStickerSetMaskCoordsInvalid
		}
	}
	if change.Keywords != nil && isMaskSet && strings.TrimSpace(*change.Keywords) != "" {
		return domain.StickerSet{}, nil, domain.ErrStickerSetMaskCoordsInvalid
	}
	changed := false
	if change.Emoji != nil {
		emoji := strings.TrimSpace(*change.Emoji)
		if err := validateStickerEmoji(emoji); err != nil {
			return domain.StickerSet{}, nil, err
		}
		set.Packs = removeDocumentFromStickerPacks(set.Packs, documentID)
		set.Packs = addDocumentToStickerPacks(set.Packs, emoji, documentID)
		doc = setStickerEmojiAlt(doc, emoji)
		changed = true
	}
	if change.Keywords != nil {
		set.Keywords = upsertStickerKeywords(set.Keywords, parseStickerKeywords(documentID, *change.Keywords))
		changed = true
	}
	if change.MaskCoords != nil {
		doc = setStickerMaskCoords(doc, change.MaskCoords)
		changed = true
	}
	if !changed {
		return set, docs, nil
	}
	docs[docIdx] = doc
	set.Hash = stickerSetHash(set)
	if set.Hash == oldHash {
		set.Hash = oldHash + 1
	}
	return s.persistStickerSetMutation(ctx, set, docs, []domain.Document{doc})
}

// ReplaceSticker swaps one sticker document in place with a new material
// document while preserving its position in the set. The old document is
// detached and persisted, and a thumbnail that pointed at the old document
// follows the replacement.
func (s *Service) ReplaceSticker(ctx context.Context, actorUserID int64, documentID int64, accessHash int64, item domain.StickerSetItemInput) (domain.StickerSet, []domain.Document, error) {
	oldDoc, err := s.loadStickerInputDocument(ctx, documentID, accessHash)
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	setID, setAccessHash, ok := oldDoc.StickerSetRef()
	if !ok || setID == 0 {
		return domain.StickerSet{}, nil, domain.ErrStickerSetFileInvalid
	}
	set, docs, err := s.resolveOwnedStickerSet(ctx, actorUserID, domain.StickerSetRef{Kind: domain.StickerSetRefByID, ID: setID, AccessHash: setAccessHash})
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	idx := indexInt64(set.DocumentIDs, documentID)
	if idx < 0 || documentIndexByID(docs, documentID) < 0 {
		return domain.StickerSet{}, nil, domain.ErrStickerSetFileInvalid
	}
	emoji := strings.TrimSpace(item.Emoji)
	if err := validateStickerEmoji(emoji); err != nil {
		return domain.StickerSet{}, nil, err
	}
	newDoc, err := s.loadStickerMaterialDocument(ctx, item.DocumentID, item.DocumentAccessHash)
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	if newDoc.ID == documentID || containsInt64(set.DocumentIDs, newDoc.ID) {
		return domain.StickerSet{}, nil, domain.ErrStickerSetFileInvalid
	}
	sourceDocID := newDoc.ID
	newDoc, err = s.materialDocumentForStickerSet(ctx, newDoc, set.ID)
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	clonedID := int64(0)
	if newDoc.ID != sourceDocID {
		clonedID = newDoc.ID
	}
	committed := false
	if clonedID != 0 {
		defer func() {
			if !committed {
				s.rollbackClonedStickerDocument(ctx, clonedID)
			}
		}()
	}
	if containsInt64(set.DocumentIDs, newDoc.ID) {
		return domain.StickerSet{}, nil, domain.ErrStickerSetFileInvalid
	}
	newDoc, err = s.prepareStickerSetDocument(ctx, newDoc, set, emoji)
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	newDoc, err = applyStickerMaskCoords(newDoc, set, item.MaskCoords)
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	oldHash := set.Hash
	oldDoc = detachStickerSetFromDocument(oldDoc)
	docs = replaceDocumentByID(docs, documentID, newDoc)
	set.DocumentIDs[idx] = newDoc.ID
	set.Count = len(set.DocumentIDs)
	set.Packs = removeDocumentFromStickerPacks(set.Packs, documentID)
	set.Packs = addDocumentToStickerPacks(set.Packs, emoji, newDoc.ID)
	set.Keywords = removeStickerKeywords(set.Keywords, documentID)
	set.Keywords = upsertStickerKeywords(set.Keywords, parseStickerKeywords(newDoc.ID, item.Keywords))
	if set.ThumbDocumentID == documentID {
		clearStickerSetThumb(&set)
		setStickerSetThumbFromDocument(&set, newDoc)
	}
	set.Hash = stickerSetHash(set)
	if set.Hash == oldHash {
		set.Hash = oldHash + 1
	}
	updated, ordered, err := s.persistStickerSetMutation(ctx, set, docs, []domain.Document{oldDoc, newDoc})
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	committed = true
	return updated, ordered, nil
}

// SetStickerSetThumb updates or clears the thumbnail of an owned sticker set.
// Normal sets accept an explicit document thumbnail (or clear it when absent);
// custom emoji sets select one of their own emoji documents, with 0/absent
// falling back to the first emoji.
func (s *Service) SetStickerSetThumb(ctx context.Context, actorUserID int64, ref domain.StickerSetRef, update domain.StickerSetThumbUpdate) (domain.StickerSet, []domain.Document, error) {
	set, docs, err := s.resolveOwnedStickerSet(ctx, actorUserID, ref)
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	isEmoji := set.Kind == domain.StickerSetKindEmoji || set.Emojis
	oldThumbID := set.ThumbDocumentID
	oldThumbDC := set.ThumbDCID
	oldThumbVersion := set.ThumbVersion
	oldThumbCount := len(set.Thumbs)
	oldHash := set.Hash
	if isEmoji {
		if update.HasThumb {
			return domain.StickerSet{}, nil, domain.ErrStickerSetTypeInvalid
		}
		var thumb domain.Document
		found := false
		if update.HasCustomEmojiDocumentID && update.CustomEmojiDocumentID != 0 {
			for _, doc := range docs {
				if doc.ID == update.CustomEmojiDocumentID {
					thumb, found = doc, true
					break
				}
			}
			if !found {
				return domain.StickerSet{}, nil, domain.ErrStickerSetFileInvalid
			}
		} else if len(docs) > 0 {
			thumb, found = docs[0], true
		}
		if found {
			setStickerSetThumbFromDocument(&set, thumb)
		} else {
			clearStickerSetThumb(&set)
		}
	} else {
		if update.HasCustomEmojiDocumentID {
			return domain.StickerSet{}, nil, domain.ErrStickerSetTypeInvalid
		}
		if update.HasThumb {
			thumb, err := s.loadStickerDocumentByRef(ctx, update.ThumbDocumentID, update.ThumbAccessHash)
			if err != nil {
				return domain.StickerSet{}, nil, err
			}
			setStickerSetThumbFromDocument(&set, thumb)
		} else {
			clearStickerSetThumb(&set)
		}
	}
	if oldThumbID == set.ThumbDocumentID && oldThumbDC == set.ThumbDCID && oldThumbVersion == set.ThumbVersion && oldThumbCount == len(set.Thumbs) {
		return set, docs, nil
	}
	set.Hash = stickerSetHash(set)
	if set.Hash == oldHash {
		set.Hash = oldHash + 1
	}
	return s.persistStickerSetMutation(ctx, set, docs, nil)
}

func (s *Service) loadStickerDocumentByRef(ctx context.Context, documentID int64, accessHash int64) (domain.Document, error) {
	if documentID == 0 || accessHash == 0 {
		return domain.Document{}, domain.ErrStickerSetFileInvalid
	}
	docs, err := s.media.GetDocuments(ctx, []int64{documentID})
	if err != nil {
		return domain.Document{}, err
	}
	if len(docs) != 1 || docs[0].ID != documentID || docs[0].AccessHash != accessHash {
		return domain.Document{}, domain.ErrStickerSetFileInvalid
	}
	return docs[0], nil
}

func documentIndexByID(docs []domain.Document, documentID int64) int {
	for i, doc := range docs {
		if doc.ID == documentID {
			return i
		}
	}
	return -1
}

func replaceDocumentByID(docs []domain.Document, oldID int64, newDoc domain.Document) []domain.Document {
	out := make([]domain.Document, 0, len(docs)+1)
	replaced := false
	for _, doc := range docs {
		if doc.ID == oldID {
			out = append(out, newDoc)
			replaced = true
			continue
		}
		out = append(out, doc)
	}
	if !replaced {
		out = append(out, newDoc)
	}
	return out
}

func applyStickerMaskCoords(doc domain.Document, set domain.StickerSet, coords *domain.StickerMaskCoords) (domain.Document, error) {
	if set.Kind != domain.StickerSetKindMasks && !set.Masks {
		if coords != nil {
			return domain.Document{}, domain.ErrStickerSetMaskCoordsInvalid
		}
		return clearStickerMaskCoords(doc), nil
	}
	if coords == nil {
		return doc, nil
	}
	if !coords.Valid() {
		return domain.Document{}, domain.ErrStickerSetMaskCoordsInvalid
	}
	return setStickerMaskCoords(doc, coords), nil
}

func clearStickerMaskCoords(doc domain.Document) domain.Document {
	attrs := append([]domain.DocumentAttribute(nil), doc.Attributes...)
	changed := false
	for i := range attrs {
		if attrs[i].Kind != domain.DocAttrSticker && attrs[i].Kind != domain.DocAttrCustomEmoji {
			continue
		}
		if attrs[i].Mask || attrs[i].MaskCoords != nil {
			attrs[i].Mask = false
			attrs[i].MaskCoords = nil
			changed = true
		}
	}
	if changed {
		doc.Attributes = attrs
	}
	return doc
}

func setStickerMaskCoords(doc domain.Document, coords *domain.StickerMaskCoords) domain.Document {
	if coords == nil {
		return doc
	}
	attrs := append([]domain.DocumentAttribute(nil), doc.Attributes...)
	copied := *coords
	for i := range attrs {
		if attrs[i].Kind != domain.DocAttrSticker && attrs[i].Kind != domain.DocAttrCustomEmoji {
			continue
		}
		attrs[i].Mask = true
		attrs[i].MaskCoords = &copied
		doc.Attributes = attrs
		return doc
	}
	doc.Attributes = attrs
	return doc
}

func setStickerEmojiAlt(doc domain.Document, emoji string) domain.Document {
	attrs := append([]domain.DocumentAttribute(nil), doc.Attributes...)
	for i := range attrs {
		if attrs[i].Kind != domain.DocAttrSticker && attrs[i].Kind != domain.DocAttrCustomEmoji {
			continue
		}
		attrs[i].Alt = emoji
		doc.Attributes = attrs
		return doc
	}
	doc.Attributes = attrs
	return doc
}
