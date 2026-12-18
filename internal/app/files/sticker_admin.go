package files

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"telesrv/internal/domain"
)

// ValidateStickerMaterialUpload is a pure check used by the admin console
// before a raw file is materialized into a loose Document.
func (s *Service) ValidateStickerMaterialUpload(fileName string, data []byte) (string, bool) {
	if len(data) == 0 || int64(len(data)) > domain.MaxStickerMaterialDocumentSize {
		return "", false
	}
	return detectStickerMaterialUploadMime(fileName, data)
}

// ValidateAdminCreateStickerSet checks every non-file invariant that can be
// rejected before an upload is materialized as a loose document/blob.
func (s *Service) ValidateAdminCreateStickerSet(ctx context.Context, title, shortName, emoji string, kind domain.StickerSetKind) error {
	title = strings.TrimSpace(title)
	if err := validateStickerSetTitle(title); err != nil {
		return err
	}
	if kind != domain.StickerSetKindStickers && kind != domain.StickerSetKindEmoji {
		return domain.ErrStickerSetTypeInvalid
	}
	shortName = normalizeStickerSetShortName(shortName)
	if err := validateStickerSetShortName(shortName); err != nil {
		return err
	}
	if err := validateStickerEmoji(strings.TrimSpace(emoji)); err != nil {
		return err
	}
	available, err := s.media.StickerSetShortNameAvailable(ctx, shortName)
	if err != nil {
		return err
	}
	if !available {
		return domain.ErrStickerSetShortNameOccupied
	}
	return nil
}

// ValidateAdminAddStickerToSet rejects invalid targets and capacity failures
// before the admin service writes the uploaded material.
func (s *Service) ValidateAdminAddStickerToSet(ctx context.Context, setID int64, emoji string) error {
	if setID <= 0 {
		return domain.ErrStickerSetInvalid
	}
	if err := validateStickerEmoji(strings.TrimSpace(emoji)); err != nil {
		return err
	}
	set, found, err := s.media.GetStickerSetByID(ctx, setID)
	if err != nil {
		return err
	}
	if !found || set.Deleted || set.Kind == domain.StickerSetKindSystem {
		return domain.ErrStickerSetInvalid
	}
	if len(set.DocumentIDs) >= domain.MaxStickerSetItems {
		return domain.ErrStickerSetTooMuch
	}
	return nil
}

// AdminUploadStickerMaterial turns a raw TGS, Lottie JSON, or WebP upload into
// a loose Document that can be attached by AdminCreateStickerSet or
// AdminAddStickerToSet. Bytes go through the configured blob backend directly.
func (s *Service) AdminUploadStickerMaterial(ctx context.Context, fileName string, data []byte) (domain.Document, error) {
	if len(data) == 0 || int64(len(data)) > domain.MaxStickerMaterialDocumentSize {
		return domain.Document{}, domain.ErrStickerSetFileInvalid
	}
	mimeType, ok := detectStickerMaterialUploadMime(fileName, data)
	if !ok {
		return domain.Document{}, domain.ErrStickerSetFileInvalid
	}
	objectKey, err := s.blobs.Put(ctx, data)
	if err != nil {
		return domain.Document{}, err
	}
	sum := sha256.Sum256(data)
	docID := randomID()
	if err := s.media.PutFileBlob(ctx, domain.FileBlob{
		LocationKey: fmt.Sprintf("doc:%d", docID),
		Backend:     domain.MediaBackend(s.blobs.Name()),
		ObjectKey:   objectKey,
		Size:        int64(len(data)),
		SHA256:      append([]byte(nil), sum[:]...),
		MimeType:    mimeType,
	}); err != nil {
		return domain.Document{}, err
	}
	doc := domain.Document{
		ID:            docID,
		AccessHash:    randomID(),
		FileReference: randomFileReference(),
		Date:          int(time.Now().Unix()),
		MimeType:      mimeType,
		Size:          int64(len(data)),
		DCID:          s.dc,
		Attributes: []domain.DocumentAttribute{
			{Kind: domain.DocAttrFilename, FileName: strings.TrimSpace(fileName)},
		},
	}
	if err := s.media.PutDocument(ctx, doc); err != nil {
		return domain.Document{}, err
	}
	return doc, nil
}

func detectStickerMaterialUploadMime(fileName string, data []byte) (string, bool) {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(fileName)))
	webp := isWebPData(data)
	switch {
	case ext == ".tgs" || (len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b):
		return stickerMaterialMimeTGS, validTGSStickerData(data)
	case ext == ".webp" || webp:
		return stickerMaterialMimeWebP, webp
	case ext == ".json":
		_, _, ok := lottieStickerDimensions(normalizeLottieStickerJSON(data))
		return stickerMaterialMimeJSON, ok
	default:
		return "", false
	}
}

func isWebPData(data []byte) bool {
	return len(data) >= 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP"
}

// AdminAddStickerToSet appends an already materialized document to any pack,
// with no ownership check.
func (s *Service) AdminAddStickerToSet(ctx context.Context, setID int64, item domain.StickerSetItemInput) (domain.StickerSet, []domain.Document, error) {
	if err := s.ValidateAdminAddStickerToSet(ctx, setID, item.Emoji); err != nil {
		return domain.StickerSet{}, nil, err
	}
	set, docs, found, err := s.ResolveStickerSet(ctx, domain.StickerSetRef{Kind: domain.StickerSetRefByID, ID: setID})
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	if !found || set.ID == 0 || set.Deleted {
		return domain.StickerSet{}, nil, domain.ErrStickerSetInvalid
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

// AdminRemoveStickerFromSet detaches one document from any pack, with no
// ownership check.
func (s *Service) AdminRemoveStickerFromSet(ctx context.Context, setID int64, documentID int64) (domain.StickerSet, []domain.Document, error) {
	set, docs, found, err := s.ResolveStickerSet(ctx, domain.StickerSetRef{Kind: domain.StickerSetRefByID, ID: setID})
	if err != nil {
		return domain.StickerSet{}, nil, err
	}
	if !found || set.ID == 0 || set.Deleted {
		return domain.StickerSet{}, nil, domain.ErrStickerSetInvalid
	}
	if len(set.DocumentIDs) <= 1 {
		return domain.StickerSet{}, nil, domain.ErrStickerSetEmpty
	}
	idx := indexInt64(set.DocumentIDs, documentID)
	if idx < 0 {
		return domain.StickerSet{}, nil, domain.ErrStickerSetFileInvalid
	}
	var removedDoc domain.Document
	removedFound := false
	for _, d := range docs {
		if d.ID == documentID {
			removedDoc = d
			removedFound = true
			break
		}
	}
	if !removedFound {
		return domain.StickerSet{}, nil, domain.ErrStickerSetFileInvalid
	}
	set.DocumentIDs = removeInt64At(set.DocumentIDs, idx)
	set.Count = len(set.DocumentIDs)
	set.Packs = removeDocumentFromStickerPacks(set.Packs, documentID)
	set.Keywords = removeStickerKeywords(set.Keywords, documentID)
	removedDoc = detachStickerSetFromDocument(removedDoc)
	docs = removeDocumentByID(docs, documentID)
	if set.ThumbDocumentID == documentID {
		clearStickerSetThumb(&set)
		if len(docs) > 0 {
			setStickerSetThumbFromDocument(&set, docs[0])
		}
	}
	set.Hash = stickerSetHash(set)
	return s.persistStickerSetMutation(ctx, set, docs, []domain.Document{removedDoc})
}
