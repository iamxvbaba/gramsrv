package files

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	stddraw "image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"slices"
	"strings"
	"time"

	"telesrv/internal/domain"

	"go.uber.org/zap"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // registers the webp Decode, used for composing custom emoji / sticker static thumbnails
)

// Avatars use the real 's'(<=150)/'a'(<=160)/'c'(original) renditions; photo messages use
// the 'm' thumbnail and the 'x' large image. The metadata size of every avatar location_key must
// match the actual blob.

// UploadProfilePhoto assembles the uploaded file into an avatar Photo, writes it to blob/photos/profile_photos, and makes it the current avatar.
func (s *Service) UploadProfilePhoto(ctx context.Context, ownerType domain.PeerType, ownerID int64, file domain.UploadedFileRef, date int) (domain.Photo, error) {
	return s.UploadProfilePhotoKind(ctx, ownerType, ownerID, domain.ProfilePhotoKindProfile, file, date)
}

// UploadProfilePhotoKind stores a profile or fallback photo and makes it current for that kind.
func (s *Service) UploadProfilePhotoKind(ctx context.Context, ownerType domain.PeerType, ownerID int64, kind domain.ProfilePhotoKind, file domain.UploadedFileRef, date int) (domain.Photo, error) {
	if date == 0 {
		date = int(time.Now().Unix())
	}
	photo, err := s.CreateAvatarFromUpload(ctx, file)
	if err != nil {
		return domain.Photo{}, err
	}
	if err := s.media.AddProfilePhotoKind(ctx, ownerType, ownerID, kind, photo.ID, date); err != nil {
		return domain.Photo{}, err
	}
	return photo, nil
}

// CreatePhotoFromUpload assembles the uploaded file into a Photo (without binding to profile_photos), used for channel avatars / photo messages.
func (s *Service) CreatePhotoFromUpload(ctx context.Context, file domain.UploadedFileRef) (domain.Photo, error) {
	intentHash, err := uploadedMediaIntentHash(domain.UploadedMediaPhoto, file, nil)
	if err != nil {
		return domain.Photo{}, err
	}
	if photo, found, err := s.replayUploadedPhoto(ctx, file, intentHash); err != nil || found {
		return photo, err
	}
	data, err := s.readUploadBytesLimit(ctx, file.OwnerUserID, file.FileID, file.Parts, photoMessageMaxBytes)
	if err != nil {
		if errors.Is(err, errUploadTooLarge) {
			return domain.Photo{}, domain.ErrPhotoInvalid
		}
		return domain.Photo{}, err
	}
	if len(data) == 0 {
		return domain.Photo{}, domain.ErrPhotoInvalid
	}
	photo, err := s.createPhoto(ctx, data, photoSizeSpecsForMessage(data))
	if err != nil {
		return domain.Photo{}, err
	}
	receipt, err := s.commitUploadedMediaReceipt(ctx, file, domain.UploadedMediaPhoto, intentHash, photo.ID)
	if err != nil {
		return domain.Photo{}, err
	}
	if receipt.MediaID != photo.ID {
		winner, found, err := s.media.GetPhoto(ctx, receipt.MediaID)
		if err != nil {
			return domain.Photo{}, err
		}
		if !found {
			return domain.Photo{}, fmt.Errorf("concurrent upload receipt references missing photo %d", receipt.MediaID)
		}
		photo = winner
	}
	s.cleanupMaterializedUpload(ctx, file, "photo materialized")
	return photo, nil
}

// CreatePhotoFromBytes stores already-fetched image bytes as a message Photo.
func (s *Service) CreatePhotoFromBytes(ctx context.Context, data []byte) (domain.Photo, error) {
	if len(data) == 0 {
		return domain.Photo{}, domain.ErrPhotoInvalid
	}
	return s.createPhoto(ctx, data, photoSizeSpecsForMessage(data))
}

// GetPhoto returns the stored photo by id.
func (s *Service) GetPhoto(ctx context.Context, id int64) (domain.Photo, bool, error) {
	return s.media.GetPhoto(ctx, id)
}

type photoBatchStore interface {
	GetPhotos(ctx context.Context, ids []int64) ([]domain.Photo, error)
}

// GetPhotos loads immutable photo metadata in caller order without requiring
// one storage round-trip per requested-peer response. PostgreSQL implements the
// optional batch primitive; lightweight stores retain a bounded fallback.
func (s *Service) GetPhotos(ctx context.Context, ids []int64) ([]domain.Photo, error) {
	if s == nil || s.media == nil || len(ids) == 0 {
		return nil, nil
	}
	if batch, ok := s.media.(photoBatchStore); ok {
		return batch.GetPhotos(ctx, ids)
	}
	seen := make(map[int64]struct{}, len(ids))
	out := make([]domain.Photo, 0, len(ids))
	for _, id := range ids {
		if id == 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		photo, found, err := s.media.GetPhoto(ctx, id)
		if err != nil {
			return nil, err
		}
		if found {
			out = append(out, photo)
		}
	}
	return out, nil
}

type documentHashKey struct {
	digest   [sha256.Size]byte
	size     int64
	mimeType string
}

func makeDocumentHashKey(digest []byte, size int64, mimeType string) (documentHashKey, bool) {
	if len(digest) != sha256.Size || size <= 0 || strings.TrimSpace(mimeType) == "" {
		return documentHashKey{}, false
	}
	var key documentHashKey
	copy(key.digest[:], digest)
	key.size = size
	key.mimeType = mimeType
	return key, true
}

const maxDocumentHashFallbackCandidates = 64

func (s *Service) rememberDocumentHash(digest []byte, size int64, mimeType string, docID int64) {
	key, ok := makeDocumentHashKey(digest, size, mimeType)
	if !ok || docID == 0 {
		return
	}
	s.documentHashMu.Lock()
	if s.documentHashIndex == nil {
		s.documentHashIndex = make(map[documentHashKey][]int64)
	}
	ids := s.documentHashIndex[key]
	for _, existing := range ids {
		if existing == docID {
			s.documentHashMu.Unlock()
			return
		}
	}
	ids = append(ids, docID)
	if len(ids) > maxDocumentHashFallbackCandidates {
		ids = append([]int64(nil), ids[len(ids)-maxDocumentHashFallbackCandidates:]...)
	}
	s.documentHashIndex[key] = ids
	s.documentHashMu.Unlock()
}

func (s *Service) forgetDocumentHashDocument(docID int64) {
	if s == nil || docID == 0 {
		return
	}
	s.documentHashMu.Lock()
	defer s.documentHashMu.Unlock()
	for key, ids := range s.documentHashIndex {
		kept := ids[:0]
		for _, id := range ids {
			if id != docID {
				kept = append(kept, id)
			}
		}
		if len(kept) == 0 {
			delete(s.documentHashIndex, key)
		} else {
			s.documentHashIndex[key] = kept
		}
	}
}

func (s *Service) pruneDocumentHashCandidate(key documentHashKey, docID int64) {
	if s == nil {
		return
	}
	s.documentHashMu.Lock()
	defer s.documentHashMu.Unlock()
	ids := s.documentHashIndex[key]
	kept := ids[:0]
	for _, id := range ids {
		if id != docID {
			kept = append(kept, id)
		}
	}
	if len(kept) == 0 {
		delete(s.documentHashIndex, key)
	} else {
		s.documentHashIndex[key] = kept
	}
}

// documentByHashVisibleForStickerLookup limits messages.getDocumentByHash to
// documents publicly exposed through an existing sticker/custom-emoji set.
// Private uploaded media must not become downloadable just because its content
// hash, size and MIME type were guessed.
func (s *Service) documentByHashVisibleForStickerLookup(ctx context.Context, doc domain.Document) (bool, error) {
	if !doc.IsStickerLike() {
		return false, nil
	}
	setID, _, ok := doc.StickerSetRef()
	if !ok || setID == 0 {
		return false, nil
	}
	set, found, err := s.media.GetStickerSetByID(ctx, setID)
	if err != nil || !found || set.Deleted {
		return false, err
	}
	for _, id := range set.DocumentIDs {
		if id == doc.ID {
			return true, nil
		}
	}
	return false, nil
}

// GetDocumentByHash resolves a previously stored document by its content
// SHA-256, size and MIME type (messages.getDocumentByHash). Production
// PostgreSQL answers from its indexed blob table; backends without that
// capability fall back to the documents materialized by this service. Only
// documents belonging to a non-deleted sticker/custom-emoji set are returned.
func (s *Service) GetDocumentByHash(ctx context.Context, digest []byte, size int64, mimeType string) (domain.Document, bool, error) {
	if s == nil || s.media == nil {
		return domain.Document{}, false, nil
	}
	key, valid := makeDocumentHashKey(digest, size, mimeType)
	if !valid {
		return domain.Document{}, false, nil
	}
	if lookup, ok := s.media.(interface {
		GetDocumentByHash(context.Context, []byte, int64, string) (domain.Document, bool, error)
	}); ok {
		doc, found, err := lookup.GetDocumentByHash(ctx, digest, size, mimeType)
		if err != nil || !found {
			return doc, found, err
		}
		visible, err := s.documentByHashVisibleForStickerLookup(ctx, doc)
		if err != nil {
			return domain.Document{}, false, err
		}
		if !visible {
			return domain.Document{}, false, nil
		}
		return doc, true, nil
	}
	s.documentHashMu.RLock()
	candidates := append([]int64(nil), s.documentHashIndex[key]...)
	s.documentHashMu.RUnlock()
	for _, docID := range candidates {
		doc, found, err := s.media.GetDocument(ctx, docID)
		if err != nil {
			return domain.Document{}, false, err
		}
		if !found {
			s.pruneDocumentHashCandidate(key, docID)
			continue
		}
		visible, err := s.documentByHashVisibleForStickerLookup(ctx, doc)
		if err != nil {
			return domain.Document{}, false, err
		}
		if !visible {
			continue
		}
		return doc, true, nil
	}
	return domain.Document{}, false, nil
}

// mediaDocumentDiscarder is the optional MediaStore capability used to remove a
// document whose owning RPC failed after materialization (for example a custom
// wallpaper rejected by a concurrent cap/slug race).
type mediaDocumentDiscarder interface {
	DeleteUploadedDocument(ctx context.Context, ownerUserID, fileID, docID int64) ([]domain.FileBlob, error)
}

// DiscardUploadedDocument best-effort removes a freshly materialized uploaded
// document, its blob index rows, upload receipt, and unreferenced blob objects.
// Backends without the discard capability keep the old behavior (the periodic
// storage orphan report/purge reclaims the leftovers).
func (s *Service) DiscardUploadedDocument(ctx context.Context, file domain.UploadedFileRef, docID int64) error {
	if s == nil || s.media == nil || docID <= 0 {
		return nil
	}
	discarder, ok := s.media.(mediaDocumentDiscarder)
	if !ok {
		return nil
	}
	blobs, err := discarder.DeleteUploadedDocument(ctx, file.OwnerUserID, file.FileID, docID)
	if err != nil {
		return err
	}
	s.forgetDocumentHashDocument(docID)
	maintenance, ok := s.blobs.(BlobMaintenanceBackend)
	if !ok || len(blobs) == 0 {
		return nil
	}
	checker, ok := s.media.(blobReferenceChecker)
	if !ok {
		return nil
	}
	currentBackend := domain.MediaBackend(s.blobs.Name())
	seen := make(map[string]struct{}, len(blobs))
	for _, blob := range blobs {
		if blob.ObjectKey == "" || !validBlobObjectKey(blob.ObjectKey) || blob.Backend != currentBackend {
			continue
		}
		key := string(blob.Backend) + ":" + blob.ObjectKey
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		refs, err := checker.CountFileBlobReferences(ctx, blob.Backend, blob.ObjectKey)
		if err != nil || refs > 0 {
			continue
		}
		// Match the orphan purge freshness floor: blobs.Put writes bytes before
		// PutFileBlob inserts the reference, so an in-flight identical upload can
		// share this content-addressed object and must not have it deleted.
		_, modTime, statErr := maintenance.StatObject(ctx, blob.ObjectKey)
		if statErr != nil {
			continue
		}
		if blobObjectFresh(s.blobs, blob.ObjectKey, modTime) {
			continue
		}
		if err := maintenance.DeleteObject(ctx, blob.ObjectKey); err != nil && s.log != nil {
			s.log.Debug("discard uploaded document blob failed",
				zap.String("object_key", blob.ObjectKey), zap.Error(err))
		}
	}
	return nil
}

// GetDocument returns the stored document by id (sticker / file).
func (s *Service) GetDocument(ctx context.Context, id int64) (domain.Document, bool, error) {
	return s.media.GetDocument(ctx, id)
}

// ValidateAvatarUpload performs a bounded, write-free image header check for
// admin dry-runs. Full decoding and rendition validation still happens in
// CreateAvatarFromBytes before anything is exposed as a current avatar.
func (s *Service) ValidateAvatarUpload(data []byte) bool {
	return avatarSourceDecodable(data)
}

// CreateAvatarFromBytes stores browser-uploaded image bytes through the same
// explicit blob backend and s/a/c rendition pipeline used by Telegram uploads.
func (s *Service) CreateAvatarFromBytes(ctx context.Context, data []byte) (domain.Photo, error) {
	if len(data) == 0 {
		return domain.Photo{}, domain.ErrPhotoInvalid
	}
	return s.createAvatarPhoto(ctx, data)
}

// CreateAvatarVideoFromBytes stores raw animated-profile-video bytes through the
// same upload + s/a/c rendition pipeline used by Telegram video-avatar uploads.
func (s *Service) CreateAvatarVideoFromBytes(ctx context.Context, data []byte, videoStartTs float64) (domain.Photo, error) {
	if len(data) == 0 {
		return domain.Photo{}, domain.ErrPhotoInvalid
	}
	fileID := randomID()
	if _, err := s.SaveFilePart(ctx, 0, fileID, 0, data); err != nil {
		return domain.Photo{}, err
	}
	ref := domain.UploadedFileRef{OwnerUserID: 0, FileID: fileID, Parts: 1, Big: true}
	return s.createAvatarVideoFromUpload(ctx, ref, videoStartTs, nil)
}

// CreateAvatarFromUpload assembles the uploaded file into an avatar Photo ('s'/'a'/'c' sizes, with
// 'a'/'c' matching the InputPeerPhotoFileLocation big/small and channelFull download paths), without
// binding to profile_photos. Used for channel editPhoto.
func (s *Service) CreateAvatarFromUpload(ctx context.Context, file domain.UploadedFileRef) (domain.Photo, error) {
	data, err := s.assembleUploadLimit(ctx, file.OwnerUserID, file.FileID, file.Parts, avatarSourceMaxBytes)
	if err != nil {
		if errors.Is(err, errUploadTooLarge) {
			return domain.Photo{}, domain.ErrPhotoInvalid
		}
		return domain.Photo{}, err
	}
	if len(data) == 0 {
		return domain.Photo{}, domain.ErrPhotoInvalid
	}
	return s.createAvatarPhoto(ctx, data)
}

// CreateAvatarVideoFromUpload stores an animated profile video as photo.video_sizes.
func (s *Service) CreateAvatarVideoFromUpload(ctx context.Context, file domain.UploadedFileRef, videoStartTs float64) (domain.Photo, error) {
	return s.createAvatarVideoFromUpload(ctx, file, videoStartTs, nil)
}

// CreateAvatarVideoMarkupFromUpload stores Android-style generated avatar video plus its emoji/sticker markup.
func (s *Service) CreateAvatarVideoMarkupFromUpload(ctx context.Context, file domain.UploadedFileRef, videoStartTs float64, markup domain.PhotoSize) (domain.Photo, error) {
	if err := validateAvatarMarkupSize(markup); err != nil {
		return domain.Photo{}, err
	}
	return s.createAvatarVideoFromUpload(ctx, file, videoStartTs, []domain.PhotoSize{markup})
}

func (s *Service) createAvatarVideoFromUpload(ctx context.Context, file domain.UploadedFileRef, videoStartTs float64, extraSizes []domain.PhotoSize) (domain.Photo, error) {
	if err := s.enforceUploadPartsPolicy(ctx, file.OwnerUserID, file.FileID, file.Parts, "video/mp4"); err != nil {
		return domain.Photo{}, err
	}
	body, err := s.assembleUploadBlob(ctx, file.OwnerUserID, file.FileID, file.Parts)
	if err != nil {
		return domain.Photo{}, err
	}
	if body.Size == 0 {
		return domain.Photo{}, domain.ErrPhotoInvalid
	}
	photoID := randomID()
	blob := domain.FileBlob{
		LocationKey: fmt.Sprintf("photo:%d:u", photoID),
		Backend:     domain.MediaBackend(s.blobs.Name()),
		ObjectKey:   body.ObjectKey,
		Size:        body.Size,
		SHA256:      body.SHA256,
		MimeType:    "video/mp4",
	}
	if err := s.media.PutFileBlob(ctx, blob); err != nil {
		return domain.Photo{}, err
	}
	s.blobCache.put(blob.LocationKey, blob)
	stillBytes := s.avatarVideoStill(ctx, body, extraSizes)
	sizes, err := s.putAvatarStaticSizes(ctx, photoID, stillBytes, photoSizeSpecsForAvatar(stillBytes))
	if err != nil {
		return domain.Photo{}, err
	}
	sizes = append(sizes, domain.PhotoSize{
		Kind:         domain.PhotoSizeKindVideo,
		Type:         "u",
		W:            640,
		H:            640,
		Size:         int(body.Size),
		VideoStartTs: videoStartTs,
	})
	sizes = append(sizes, extraSizes...)
	photo := domain.Photo{
		ID:            photoID,
		AccessHash:    randomID(),
		FileReference: randomFileReference(),
		Date:          int(time.Now().Unix()),
		DCID:          s.dc,
		Sizes:         sizes,
	}
	if err := s.media.PutPhoto(ctx, photo); err != nil {
		return domain.Photo{}, err
	}
	if err := s.cleanupUploadParts(ctx, file.OwnerUserID, file.FileID); err != nil {
		s.log.Warn("cleanup assembled avatar video upload parts failed",
			zap.Int64("owner_user_id", file.OwnerUserID),
			zap.Int64("file_id", file.FileID),
			zap.Int64("photo_id", photoID),
			zap.Error(err))
	}
	return photo, nil
}

// CreateAvatarMarkup stores an emoji/sticker animated profile markup as photo.video_sizes.
func (s *Service) CreateAvatarMarkup(ctx context.Context, size domain.PhotoSize) (domain.Photo, error) {
	if err := validateAvatarMarkupSize(size); err != nil {
		return domain.Photo{}, err
	}
	photoID := randomID()
	stillBytes := s.generatedAvatarStill(ctx, size)
	sizes, err := s.putAvatarStaticSizes(ctx, photoID, stillBytes, photoSizeSpecsForAvatar(stillBytes))
	if err != nil {
		return domain.Photo{}, err
	}
	sizes = append(sizes, size)
	photo := domain.Photo{
		ID:            photoID,
		AccessHash:    randomID(),
		FileReference: randomFileReference(),
		Date:          int(time.Now().Unix()),
		DCID:          s.dc,
		Sizes:         sizes,
	}
	if err := s.media.PutPhoto(ctx, photo); err != nil {
		return domain.Photo{}, err
	}
	return photo, nil
}

func validateAvatarMarkupSize(size domain.PhotoSize) error {
	switch size.Kind {
	case domain.PhotoSizeKindVideoEmojiMarkup:
		if size.EmojiID == 0 || len(size.BackgroundColors) == 0 {
			return domain.ErrPhotoInvalid
		}
	case domain.PhotoSizeKindVideoStickerMarkup:
		if size.StickerID == 0 || len(size.BackgroundColors) == 0 {
			return domain.ErrPhotoInvalid
		}
	default:
		return domain.ErrPhotoInvalid
	}
	return nil
}

// CreateDocumentFromUpload assembles the uploaded file into a Document (file/video/audio/gif/sticker message), writing blob + documents.
func (s *Service) CreateDocumentFromUpload(ctx context.Context, file domain.UploadedFileRef, spec domain.DocumentSpec) (domain.Document, error) {
	doc, _, err := s.CreateDocumentFromUploadFresh(ctx, file, spec)
	return doc, err
}

// CreateDocumentFromUploadFresh is CreateDocumentFromUpload with a freshness
// signal: fresh is true only when this call materialized the returned document.
// A replayed upload receipt or a concurrent receipt winner returns the existing
// document with fresh=false so callers never roll back a shared document.
func (s *Service) CreateDocumentFromUploadFresh(ctx context.Context, file domain.UploadedFileRef, spec domain.DocumentSpec) (domain.Document, bool, error) {
	intentHash, err := uploadedMediaIntentHash(domain.UploadedMediaDocument, file, &spec)
	if err != nil {
		return domain.Document{}, false, err
	}
	if doc, found, err := s.replayUploadedDocument(ctx, file, intentHash); err != nil || found {
		return doc, false, err
	}
	if err := s.enforceUploadPartsPolicy(ctx, file.OwnerUserID, file.FileID, file.Parts, spec.MimeType); err != nil {
		return domain.Document{}, false, err
	}
	body, err := s.assembleUploadBlob(ctx, file.OwnerUserID, file.FileID, file.Parts)
	if err != nil {
		return domain.Document{}, false, err
	}
	if body.Size == 0 {
		return domain.Document{}, false, domain.ErrDocumentInvalid
	}
	body, spec, err = s.normalizeUploadedGIF(ctx, body, spec)
	if err != nil {
		return domain.Document{}, false, err
	}
	// faststart: if an MP4 video has moov at the end, move it to the file head to support streaming
	// playback. Ordinary Telegram clients do this before upload; DrKLO sends story videos without
	// transcoding, leaving moov at the end, and TDesktop's streaming path cannot demux them
	// (av_read_frame Invalid data). No transcoding; the original encoding (including HEVC) is preserved.
	body = s.maybeFaststartVideoBlob(ctx, spec.MimeType, body)
	spec = s.markSilentMP4Animated(ctx, body, spec)
	spec = s.normalizeUploadedTGS(ctx, body, spec)
	docID := randomID()
	if err := s.media.PutFileBlob(ctx, domain.FileBlob{
		LocationKey: fmt.Sprintf("doc:%d", docID),
		Backend:     domain.MediaBackend(s.blobs.Name()),
		ObjectKey:   body.ObjectKey,
		Size:        body.Size,
		SHA256:      body.SHA256,
		MimeType:    spec.MimeType,
	}); err != nil {
		return domain.Document{}, false, err
	}
	doc := domain.Document{
		ID:            docID,
		AccessHash:    randomID(),
		FileReference: randomFileReference(),
		Date:          int(time.Now().Unix()),
		MimeType:      spec.MimeType,
		Size:          body.Size,
		DCID:          s.dc,
		Attributes:    spec.Attributes,
	}
	thumbMaterialized := false
	if spec.Thumb != nil {
		thumbData, err := s.readUploadBytesLimit(ctx, spec.Thumb.OwnerUserID, spec.Thumb.FileID, spec.Thumb.Parts, photoMessageMaxBytes)
		if err == nil && len(thumbData) > 0 {
			if thumb, err := s.putDocumentThumb(ctx, docID, thumbData); err == nil {
				doc.Thumbs = []domain.PhotoSize{thumb}
				thumbMaterialized = true
			}
		}
	}
	if len(doc.Thumbs) == 0 {
		if thumb, ok := s.generateVideoThumbFallbackFromBlob(ctx, docID, body.ObjectKey, body.Size, spec); ok {
			doc.Thumbs = []domain.PhotoSize{thumb}
		}
	}
	if err := s.media.PutDocument(ctx, doc); err != nil {
		return domain.Document{}, false, err
	}
	receipt, err := s.commitUploadedMediaReceipt(ctx, file, domain.UploadedMediaDocument, intentHash, doc.ID)
	if err != nil {
		return domain.Document{}, false, err
	}
	fresh := true
	if receipt.MediaID != doc.ID {
		winner, found, err := s.media.GetDocument(ctx, receipt.MediaID)
		if err != nil {
			return domain.Document{}, false, err
		}
		if !found {
			return domain.Document{}, false, fmt.Errorf("concurrent upload receipt references missing document %d", receipt.MediaID)
		}
		doc = winner
		fresh = false
	}
	if _, nativeLookup := s.media.(interface {
		GetDocumentByHash(context.Context, []byte, int64, string) (domain.Document, bool, error)
	}); !nativeLookup {
		s.rememberDocumentHash(body.SHA256, body.Size, spec.MimeType, doc.ID)
	}
	s.cleanupMaterializedUpload(ctx, file, "document materialized")
	if spec.Thumb != nil && thumbMaterialized {
		s.cleanupMaterializedUpload(ctx, *spec.Thumb, "document thumbnail materialized")
	}
	return doc, fresh, nil
}

func (s *Service) normalizeUploadedGIF(ctx context.Context, body assembledUploadBlob, spec domain.DocumentSpec) (assembledUploadBlob, domain.DocumentSpec, error) {
	if !strings.EqualFold(strings.TrimSpace(spec.MimeType), "image/gif") || spec.ForceFile {
		return body, spec, nil
	}
	if s.gifs == nil || body.Size <= 0 || body.Size > gifTranscodeMaxInputBytes {
		return assembledUploadBlob{}, domain.DocumentSpec{}, domain.ErrDocumentInvalid
	}
	data, total, err := s.blobs.GetRange(ctx, body.ObjectKey, 0, gifTranscodeMaxInputBytes+1)
	if err != nil || total != body.Size || int64(len(data)) != body.Size {
		return assembledUploadBlob{}, domain.DocumentSpec{}, domain.ErrDocumentInvalid
	}
	started := time.Now()
	converted, err := s.gifs.Transcode(ctx, data)
	if err != nil || len(converted.Data) == 0 || converted.Width <= 0 || converted.Height <= 0 || converted.Duration <= 0 {
		s.log.Warn("GIF to MP4 conversion failed", zap.Int64("input_bytes", body.Size), zap.Error(err))
		return assembledUploadBlob{}, domain.DocumentSpec{}, domain.ErrDocumentInvalid
	}
	objectKey, err := s.blobs.Put(ctx, converted.Data)
	if err != nil {
		return assembledUploadBlob{}, domain.DocumentSpec{}, err
	}
	sum := sha256.Sum256(converted.Data)
	body = assembledUploadBlob{ObjectKey: objectKey, Size: int64(len(converted.Data)), SHA256: append([]byte(nil), sum[:]...)}
	spec.MimeType = "video/mp4"
	spec.Attributes = canonicalGIFVideoAttributes(spec.Attributes, converted, spec.NosoundVideo)
	s.log.Info("GIF normalized to MP4",
		zap.Int64("input_bytes", total), zap.Int("output_bytes", len(converted.Data)),
		zap.Int("width", converted.Width), zap.Int("height", converted.Height),
		zap.Float64("duration", converted.Duration), zap.Duration("dur", time.Since(started)))
	return body, spec, nil
}

func canonicalGIFVideoAttributes(attrs []domain.DocumentAttribute, video GIFVideo, nosoundVideo bool) []domain.DocumentAttribute {
	out := make([]domain.DocumentAttribute, 0, 3)
	for _, attr := range attrs {
		if attr.Kind == domain.DocAttrFilename {
			out = append(out, attr)
		}
	}
	if !nosoundVideo {
		out = append(out, domain.DocumentAttribute{Kind: domain.DocAttrAnimated})
	}
	out = append(out, domain.DocumentAttribute{
		Kind: domain.DocAttrVideo, W: video.Width, H: video.Height,
		Duration: video.Duration, SupportsStreaming: true, NoSound: true, VideoCodec: "h264",
	})
	return out
}

// maxSilenceProbeMoovBytes caps the moov size read into memory to determine the audio track; a larger moov is stored according to the client's classification.
const maxSilenceProbeMoovBytes = 8 << 20

// markSilentMP4Animated stores a silent MP4 video that does not declare nosound_video as a GIF
// (animated), consistent with the official server: TDesktop sets nosound_video only when it wants to
// keep a silent video as an ordinary video (api_media.cpp PrepareUploadedDocument:
// silent = !animated && (groupId || isSilentVideo())), so a silent MP4 without that flag is inferred
// to be treated as a GIF by the server; TDLib sends an MP4 animation with only the video attribute
// and no animated (AnimationsManager::get_input_media), and relies on this rule to be recognized as an
// animation by the peer.
func (s *Service) markSilentMP4Animated(ctx context.Context, body assembledUploadBlob, spec domain.DocumentSpec) domain.DocumentSpec {
	if !silentMP4Candidate(spec) || body.Size <= 0 {
		return spec
	}
	readAt := func(off, n int64) ([]byte, error) {
		data, _, err := s.blobs.GetRange(ctx, body.ObjectKey, off, n)
		return data, err
	}
	layout, ok := inspectMP4Layout(body.Size, readAt)
	if !ok {
		return spec
	}
	size := layout.moovEnd - layout.moovStart
	if size <= 0 || size > maxSilenceProbeMoovBytes {
		return spec
	}
	moov, err := readAt(layout.moovStart, size)
	if err != nil || int64(len(moov)) != size {
		return spec
	}
	return silentMP4AnimatedSpec(spec, moov)
}

// silentMP4Candidate accepts only uploads that may be converted to GIF: an ordinary video/mp4 video,
// not requested as a file or as a silent video, and not a round video, sticker, audio, or a document
// that already carries animated.
func silentMP4Candidate(spec domain.DocumentSpec) bool {
	if spec.ForceFile || spec.NosoundVideo || !strings.EqualFold(strings.TrimSpace(spec.MimeType), "video/mp4") {
		return false
	}
	video := false
	for _, attr := range spec.Attributes {
		switch attr.Kind {
		case domain.DocAttrAnimated, domain.DocAttrSticker, domain.DocAttrAudio, domain.DocAttrCustomEmoji:
			return false
		case domain.DocAttrVideo:
			if attr.RoundMessage {
				return false
			}
			video = true
		}
	}
	return video
}

// silentMP4AnimatedSpec, when moov confirms a video track and no audio track, adds animated and marks the video attribute as silent.
func silentMP4AnimatedSpec(spec domain.DocumentSpec, moov []byte) domain.DocumentSpec {
	if !silentMP4Candidate(spec) {
		return spec
	}
	hasVideo, hasAudio, ok := mp4TrackKinds(moov)
	if !ok || !hasVideo || hasAudio {
		return spec
	}
	attrs := make([]domain.DocumentAttribute, 0, len(spec.Attributes)+1)
	for _, attr := range spec.Attributes {
		if attr.Kind == domain.DocAttrVideo {
			attrs = append(attrs, domain.DocumentAttribute{Kind: domain.DocAttrAnimated})
			attr.NoSound = true
		}
		attrs = append(attrs, attr)
	}
	spec.Attributes = attrs
	return spec
}

// maxFaststartBytes caps the video size that faststart loads into memory at once; larger videos are
// skipped (streaming faststart is complex and huge videos are an edge case). Like the thumbnail
// fallback path it reads the whole blob, so the memory profile is unchanged.
const maxFaststartBytes = 200 << 20

// faststartVideoMimes is the set of container mimes that use the moov/mdat structure and are worth a
// faststart attempt. Other video/* (webm, etc.) have a different structure and faststartMP4 would
// self-check and no-op anyway, so they are excluded to avoid reading the blob needlessly.
var faststartVideoMimes = map[string]bool{
	"video/mp4":       true,
	"video/quicktime": true,
	"video/x-m4v":     true,
}

// maybeFaststartVideoBlob attempts faststart for MP4/MOV video uploads. Performance considerations:
//  1. First read only the top-level box headers (a cheap probe) to decide whether it is needed -- the
//     vast majority of client-uploaded videos are already faststart, in which case only a few 16-byte
//     reads happen and the full media is not read.
//  2. Only rewrite when moov is at the end, and prefer the streaming path (only ftyp+moov go into
//     memory, with mdat streamed in large chunks) so the whole video is not resident twice in memory.
//     The rare layout with moov not last falls back to a full reassembly.
//
// Anything inapplicable/failing returns the original body, never failing the upload or corrupting data.
func (s *Service) maybeFaststartVideoBlob(ctx context.Context, mimeType string, body assembledUploadBlob) assembledUploadBlob {
	if !faststartVideoMimes[strings.ToLower(strings.TrimSpace(mimeType))] {
		return body
	}
	if body.Size <= 0 || body.Size > maxFaststartBytes {
		return body
	}
	readAt := func(off, n int64) ([]byte, error) {
		data, _, err := s.blobs.GetRange(ctx, body.ObjectKey, off, n)
		return data, err
	}
	layout, ok := inspectMP4Layout(body.Size, readAt)
	if !ok || !layout.needsFaststart {
		return body // non-MP4 / already faststart -- the full media was not read
	}

	var reader io.Reader
	if layout.moovIsLast {
		// Streaming rewrite: only ftyp + moov are read into memory and their offsets patched; the mdat region is streamed in chunks.
		ftyp, e1 := readAt(layout.ftypStart, layout.ftypEnd-layout.ftypStart)
		moov, e2 := readAt(layout.moovStart, layout.moovEnd-layout.moovStart)
		moovSize := layout.moovEnd - layout.moovStart
		if e1 != nil || e2 != nil ||
			int64(len(ftyp)) != layout.ftypEnd-layout.ftypStart ||
			int64(len(moov)) != moovSize ||
			!patchChunkOffsets(moov, moovSize) {
			return body
		}
		mid := &blobRangeReader{ctx: ctx, blobs: s.blobs, key: body.ObjectKey, pos: layout.ftypEnd, end: layout.moovStart}
		reader = io.MultiReader(bytes.NewReader(ftyp), bytes.NewReader(moov), mid)
	} else {
		// Rare: moov not last. Fall back to a full read + reassembly (the tested function).
		data, total, err := s.blobs.GetRange(ctx, body.ObjectKey, 0, body.Size)
		if err != nil || total != body.Size || int64(len(data)) != body.Size {
			return body
		}
		out, changed := faststartMP4(data)
		if !changed {
			return body
		}
		reader = bytes.NewReader(out)
	}

	key, size, sum, err := s.blobs.PutReader(ctx, reader)
	if err != nil {
		s.log.Warn("faststart re-store failed; keeping original blob",
			zap.String("mime", mimeType), zap.Int64("size", body.Size), zap.Error(err))
		return body
	}
	if size != body.Size {
		// faststart conserves size; a mismatch means the streaming concatenation went wrong, so discard the new blob and fall back to the original.
		s.log.Warn("faststart size mismatch; keeping original blob",
			zap.Int64("orig", body.Size), zap.Int64("got", size))
		return body
	}
	s.log.Info("faststart applied to uploaded video",
		zap.String("mime", mimeType), zap.Int64("size", size))
	return assembledUploadBlob{ObjectKey: key, Size: size, SHA256: sum}
}

// blobRangeReader streams the blob's [pos, end) region in chunks sized by the buffer the io.Reader
// caller provides, used for faststart's streaming concatenation of mdat to avoid keeping the whole
// media in memory.
type blobRangeReader struct {
	ctx   context.Context
	blobs BlobBackend
	key   string
	pos   int64
	end   int64
}

func (r *blobRangeReader) Read(p []byte) (int, error) {
	if r.pos >= r.end {
		return 0, io.EOF
	}
	want := r.end - r.pos
	if want > int64(len(p)) {
		want = int64(len(p))
	}
	data, _, err := r.blobs.GetRange(r.ctx, r.key, r.pos, want)
	if err != nil {
		return 0, err
	}
	if len(data) == 0 {
		return 0, io.ErrUnexpectedEOF // must not read empty within the region; avoid silent truncation
	}
	n := copy(p, data)
	r.pos += int64(n)
	return n, nil
}

// CreateDocumentFromBytes stores already-fetched bytes as a message Document.
func (s *Service) CreateDocumentFromBytes(ctx context.Context, data []byte, spec domain.DocumentSpec) (domain.Document, error) {
	if len(data) == 0 {
		return domain.Document{}, domain.ErrDocumentInvalid
	}
	if strings.TrimSpace(spec.MimeType) == "" {
		spec.MimeType = "application/octet-stream"
	}
	if strings.EqualFold(strings.TrimSpace(spec.MimeType), "image/gif") && !spec.ForceFile {
		if s.gifs == nil || len(data) > gifTranscodeMaxInputBytes {
			return domain.Document{}, domain.ErrDocumentInvalid
		}
		converted, err := s.gifs.Transcode(ctx, data)
		if err != nil || len(converted.Data) == 0 || converted.Width <= 0 || converted.Height <= 0 || converted.Duration <= 0 {
			return domain.Document{}, domain.ErrDocumentInvalid
		}
		data = converted.Data
		spec.MimeType = "video/mp4"
		spec.Attributes = canonicalGIFVideoAttributes(spec.Attributes, converted, spec.NosoundVideo)
	} else if boxes, ok := parseTopLevelBoxes(data); ok {
		for _, b := range boxes {
			if b.typ == "moov" {
				spec = silentMP4AnimatedSpec(spec, data[b.start:b.end])
				break
			}
		}
	}
	if err := s.enforceContentBytes(data, spec.MimeType); err != nil {
		return domain.Document{}, err
	}
	objectKey, size, sum, err := s.blobs.PutReader(ctx, bytes.NewReader(data))
	if err != nil {
		return domain.Document{}, err
	}
	if size == 0 {
		return domain.Document{}, domain.ErrDocumentInvalid
	}
	docID := randomID()
	if err := s.media.PutFileBlob(ctx, domain.FileBlob{
		LocationKey: fmt.Sprintf("doc:%d", docID),
		Backend:     domain.MediaBackend(s.blobs.Name()),
		ObjectKey:   objectKey,
		Size:        size,
		SHA256:      sum,
		MimeType:    spec.MimeType,
	}); err != nil {
		return domain.Document{}, err
	}
	doc := domain.Document{
		ID:            docID,
		AccessHash:    randomID(),
		FileReference: randomFileReference(),
		Date:          int(time.Now().Unix()),
		MimeType:      spec.MimeType,
		Size:          size,
		DCID:          s.dc,
		Attributes:    spec.Attributes,
	}
	if thumb, ok := s.generateVideoThumbFallbackFromBlob(ctx, docID, objectKey, size, spec); ok {
		doc.Thumbs = []domain.PhotoSize{thumb}
	}
	if err := s.media.PutDocument(ctx, doc); err != nil {
		return domain.Document{}, err
	}
	return doc, nil
}

// SetCurrentProfilePhoto makes an existing photo the current avatar (updateProfilePhoto selects from the history).
func (s *Service) SetCurrentProfilePhoto(ctx context.Context, ownerType domain.PeerType, ownerID, photoID int64, date int) (domain.Photo, bool, error) {
	return s.SetCurrentProfilePhotoKind(ctx, ownerType, ownerID, domain.ProfilePhotoKindProfile, photoID, date)
}

// SetCurrentProfilePhotoKindOwned selects an existing photo already present in
// the owner's active profile photo history, verifying both the supplied access
// hash and ownership. Used by photos.updateProfilePhoto; unlike the upload path,
// it cannot bind an arbitrary photo id from another account.
func (s *Service) SetCurrentProfilePhotoKindOwned(ctx context.Context, ownerType domain.PeerType, ownerID int64, kind domain.ProfilePhotoKind, photoID, accessHash int64, date int) (domain.Photo, bool, error) {
	if s == nil || s.media == nil || ownerID == 0 || photoID == 0 || accessHash == 0 {
		return domain.Photo{}, false, nil
	}
	photo, found, err := s.media.GetPhoto(ctx, photoID)
	if err != nil || !found || photo.AccessHash == 0 || photo.AccessHash != accessHash {
		return domain.Photo{}, false, err
	}
	owned, err := s.media.ProfilePhotoOwned(ctx, ownerType, ownerID, photoID)
	if err != nil || !owned {
		return domain.Photo{}, false, err
	}
	return s.SetCurrentProfilePhotoKind(ctx, ownerType, ownerID, kind, photoID, date)
}

// SetCurrentProfilePhotoKind sets an existing photo as current for profile or fallback history.
func (s *Service) SetCurrentProfilePhotoKind(ctx context.Context, ownerType domain.PeerType, ownerID int64, kind domain.ProfilePhotoKind, photoID int64, date int) (domain.Photo, bool, error) {
	photo, ok, err := s.media.GetPhoto(ctx, photoID)
	if err != nil || !ok {
		return domain.Photo{}, ok, err
	}
	if date == 0 {
		date = int(time.Now().Unix())
	}
	if err := s.media.AddProfilePhotoKind(ctx, ownerType, ownerID, kind, photoID, date); err != nil {
		return domain.Photo{}, false, err
	}
	return photo, true, nil
}

// CurrentProfilePhoto returns an owner's current avatar Photo.
func (s *Service) CurrentProfilePhoto(ctx context.Context, ownerType domain.PeerType, ownerID int64) (domain.Photo, bool, error) {
	return s.CurrentProfilePhotoKind(ctx, ownerType, ownerID, domain.ProfilePhotoKindProfile)
}

// CurrentProfilePhotoKind returns the current profile/fallback photo.
func (s *Service) CurrentProfilePhotoKind(ctx context.Context, ownerType domain.PeerType, ownerID int64, kind domain.ProfilePhotoKind) (domain.Photo, bool, error) {
	id, ok, err := s.media.CurrentProfilePhotoKind(ctx, ownerType, ownerID, kind)
	if err != nil || !ok {
		return domain.Photo{}, ok, err
	}
	return s.media.GetPhoto(ctx, id)
}

// GetProfilePhotos returns an owner's avatar history (newest first).
func (s *Service) GetProfilePhotos(ctx context.Context, ownerType domain.PeerType, ownerID int64, offset, limit int, maxID int64) ([]domain.Photo, int, error) {
	return s.GetProfilePhotosKind(ctx, ownerType, ownerID, domain.ProfilePhotoKindProfile, offset, limit, maxID)
}

// GetProfilePhotosKind returns profile/fallback photo history.
func (s *Service) GetProfilePhotosKind(ctx context.Context, ownerType domain.PeerType, ownerID int64, kind domain.ProfilePhotoKind, offset, limit int, maxID int64) ([]domain.Photo, int, error) {
	return s.media.ListProfilePhotoDetailsKind(ctx, ownerType, ownerID, kind, offset, limit, maxID)
}

// DeleteProfilePhotos disables the given avatars and returns how many were successfully disabled.
func (s *Service) DeleteProfilePhotos(ctx context.Context, ownerType domain.PeerType, ownerID int64, photoIDs []int64) (int, error) {
	return s.DeleteProfilePhotosKind(ctx, ownerType, ownerID, domain.ProfilePhotoKindProfile, photoIDs)
}

// DeleteProfilePhotosKind disables profile/fallback photos of the selected kind.
func (s *Service) DeleteProfilePhotosKind(ctx context.Context, ownerType domain.PeerType, ownerID int64, kind domain.ProfilePhotoKind, photoIDs []int64) (int, error) {
	deleted, err := s.media.DeleteProfilePhotosKind(ctx, ownerType, ownerID, kind, photoIDs)
	if err != nil {
		return 0, err
	}
	return len(deleted), nil
}

// createPhoto writes the bytes to blob (one location_key per size, all pointing to the same content) and writes the photos table.
func (s *Service) createPhoto(ctx context.Context, data []byte, specs []photoSizeSpec) (domain.Photo, error) {
	if err := s.enforceContentBytes(data, ""); err != nil {
		return domain.Photo{}, err
	}
	photoID := randomID()
	sizes, err := s.putPhotoStaticSizes(ctx, photoID, data, specs)
	if err != nil {
		return domain.Photo{}, err
	}
	photo := domain.Photo{
		ID:            photoID,
		AccessHash:    randomID(),
		FileReference: randomFileReference(),
		Date:          int(time.Now().Unix()),
		DCID:          s.dc,
		Sizes:         sizes,
	}
	if err := s.media.PutPhoto(ctx, photo); err != nil {
		return domain.Photo{}, err
	}
	return photo, nil
}

func (s *Service) createAvatarPhoto(ctx context.Context, data []byte) (domain.Photo, error) {
	if err := s.enforceContentBytes(data, ""); err != nil {
		return domain.Photo{}, err
	}
	photoID := randomID()
	sizes, err := s.putAvatarStaticSizes(ctx, photoID, data, photoSizeSpecsForAvatar(data))
	if err != nil {
		return domain.Photo{}, err
	}
	photo := domain.Photo{
		ID:            photoID,
		AccessHash:    randomID(),
		FileReference: randomFileReference(),
		Date:          int(time.Now().Unix()),
		DCID:          s.dc,
		Sizes:         sizes,
	}
	if err := s.media.PutPhoto(ctx, photo); err != nil {
		return domain.Photo{}, err
	}
	return photo, nil
}

// EnsureAvatarPhoto returns a photo that can be set as a chat or channel avatar. A photo that
// already has the avatar sizes ('a' and 'c'), such as a previous avatar, is returned unchanged.
// Any other photo, such as a message photo with only 'm'/'x', gets a separate avatar photo
// rendered from its largest stored size. The original row is never rewritten: photo rows are
// immutable and messages keep their own copy of the sizes.
func (s *Service) EnsureAvatarPhoto(ctx context.Context, photo domain.Photo) (domain.Photo, error) {
	if hasAvatarSizes(photo) {
		return photo, nil
	}
	data, err := s.avatarSourceBytes(ctx, photo)
	if err != nil {
		return domain.Photo{}, err
	}
	return s.createAvatarPhoto(ctx, data)
}

func hasAvatarSizes(photo domain.Photo) bool {
	hasA, hasC := false, false
	for _, size := range photo.Sizes {
		switch size.Type {
		case "a":
			hasA = true
		case "c":
			hasC = true
		}
	}
	return hasA && hasC
}

// avatarSourceBytes reads the largest stored image size of a photo, falling back to inline
// cached bytes. Stripped and path sizes are not decodable images and are skipped. Message photo
// bytes are stored without decoding, and this runs on every chat photo update, so a blob over
// avatarSourceMaxBytes is skipped before it is read and an image over avatarSourceMaxPixels
// before it is decoded; the next smaller size is tried instead.
func (s *Service) avatarSourceBytes(ctx context.Context, photo domain.Photo) ([]byte, error) {
	sizes := make([]domain.PhotoSize, 0, len(photo.Sizes))
	for _, size := range photo.Sizes {
		if size.Kind == domain.PhotoSizeKindDefault || size.Kind == domain.PhotoSizeKindProgressive {
			sizes = append(sizes, size)
		}
	}
	slices.SortStableFunc(sizes, func(a, b domain.PhotoSize) int {
		return b.W*b.H - a.W*a.H
	})
	for _, size := range sizes {
		blob, found, err := s.media.GetFileBlob(ctx, fmt.Sprintf("photo:%d:%s", photo.ID, size.Type))
		if err != nil {
			return nil, err
		}
		if !found || blob.ObjectKey == "" || blob.Size <= 0 || blob.Size > avatarSourceMaxBytes {
			continue
		}
		data, total, err := s.blobs.GetRange(ctx, blob.ObjectKey, 0, blob.Size)
		if err != nil {
			return nil, err
		}
		if int64(len(data)) == blob.Size && total == blob.Size && avatarSourceDecodable(data) {
			return data, nil
		}
	}
	for _, size := range photo.Sizes {
		if size.Kind == domain.PhotoSizeKindCached && avatarSourceDecodable(size.Bytes) {
			return size.Bytes, nil
		}
	}
	return nil, domain.ErrPhotoInvalid
}

func avatarSourceDecodable(data []byte) bool {
	if len(data) == 0 || int64(len(data)) > avatarSourceMaxBytes {
		return false
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	return err == nil && cfg.Width > 0 && cfg.Height > 0 &&
		int64(cfg.Width)*int64(cfg.Height) <= avatarSourceMaxPixels
}

func (s *Service) putPhotoStaticSizes(ctx context.Context, photoID int64, data []byte, specs []photoSizeSpec) ([]domain.PhotoSize, error) {
	objectKey, err := s.blobs.Put(ctx, data)
	if err != nil {
		return nil, err
	}
	mimeType := imageMimeType(data)
	sizes := make([]domain.PhotoSize, 0, len(specs))
	for _, spec := range specs {
		blob := domain.FileBlob{
			LocationKey: fmt.Sprintf("photo:%d:%s", photoID, spec.Type),
			Backend:     domain.MediaBackend(s.blobs.Name()),
			ObjectKey:   objectKey,
			Size:        int64(len(data)),
			MimeType:    mimeType,
		}
		if err := s.media.PutFileBlob(ctx, blob); err != nil {
			return nil, err
		}
		s.blobCache.put(blob.LocationKey, blob)
		sizes = append(sizes, domain.PhotoSize{Kind: domain.PhotoSizeKindDefault, Type: spec.Type, W: spec.W, H: spec.H, Size: len(data)})
	}
	s.prewarmSmallBlob(objectKey, data)
	return sizes, nil
}

// putAvatarStaticSizes stores independently rendered avatar sizes. DrKLO uses the
// photos.uploadProfilePhoto response's closest 150px size as an immediate local
// location, while UserProfilePhoto updates synthesize the canonical 'a' location.
// Keeping a real 's' rendition therefore gives those two states distinct keys and,
// more importantly, keeps every advertised size backed by matching image bytes.
func (s *Service) putAvatarStaticSizes(ctx context.Context, photoID int64, data []byte, specs []photoSizeSpec) ([]domain.PhotoSize, error) {
	if !avatarSourceDecodable(data) {
		return nil, domain.ErrPhotoInvalid
	}
	src, format, err := image.Decode(bytes.NewReader(data))
	if err != nil || src.Bounds().Dx() <= 0 || src.Bounds().Dy() <= 0 {
		return nil, domain.ErrPhotoInvalid
	}
	sizes := make([]domain.PhotoSize, 0, len(specs))
	for _, spec := range specs {
		rendition, err := avatarRendition(data, src, format, spec)
		if err != nil {
			return nil, err
		}
		objectKey, err := s.blobs.Put(ctx, rendition)
		if err != nil {
			return nil, err
		}
		blob := domain.FileBlob{
			LocationKey: fmt.Sprintf("photo:%d:%s", photoID, spec.Type),
			Backend:     domain.MediaBackend(s.blobs.Name()),
			ObjectKey:   objectKey,
			Size:        int64(len(rendition)),
			MimeType:    imageMimeType(rendition),
		}
		if err := s.media.PutFileBlob(ctx, blob); err != nil {
			return nil, err
		}
		s.blobCache.put(blob.LocationKey, blob)
		s.prewarmSmallBlob(objectKey, rendition)
		sizes = append(sizes, domain.PhotoSize{
			Kind: domain.PhotoSizeKindDefault,
			Type: spec.Type,
			W:    spec.W,
			H:    spec.H,
			Size: len(rendition),
		})
	}
	return sizes, nil
}

func avatarRendition(original []byte, src image.Image, format string, spec photoSizeSpec) ([]byte, error) {
	bounds := src.Bounds()
	if bounds.Dx() == spec.W && bounds.Dy() == spec.H {
		return append([]byte(nil), original...), nil
	}
	if spec.W <= 0 || spec.H <= 0 {
		return nil, domain.ErrPhotoInvalid
	}
	dst := image.NewRGBA(image.Rect(0, 0, spec.W, spec.H))
	srcRect := centerCropRect(bounds, spec.W, spec.H)
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, srcRect, xdraw.Src, nil)

	var buf bytes.Buffer
	if format == "jpeg" {
		if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 90}); err != nil {
			return nil, err
		}
	} else if err := png.Encode(&buf, dst); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func centerCropRect(bounds image.Rectangle, targetW, targetH int) image.Rectangle {
	sourceW, sourceH := bounds.Dx(), bounds.Dy()
	if int64(sourceW)*int64(targetH) > int64(sourceH)*int64(targetW) {
		cropW := maxInt(1, sourceH*targetW/targetH)
		x := bounds.Min.X + (sourceW-cropW)/2
		return image.Rect(x, bounds.Min.Y, x+cropW, bounds.Max.Y)
	}
	if int64(sourceW)*int64(targetH) < int64(sourceH)*int64(targetW) {
		cropH := maxInt(1, sourceW*targetH/targetW)
		y := bounds.Min.Y + (sourceH-cropH)/2
		return image.Rect(bounds.Min.X, y, bounds.Max.X, y+cropH)
	}
	return bounds
}

func (s *Service) putDocumentThumb(ctx context.Context, docID int64, thumbData []byte) (domain.PhotoSize, error) {
	if len(thumbData) == 0 {
		return domain.PhotoSize{}, fmt.Errorf("empty document thumbnail")
	}
	thumbData = stripImageTrailer(thumbData)
	if _, _, err := image.DecodeConfig(bytes.NewReader(thumbData)); err != nil {
		// Go's standard library has no WebP decoder, so a WebP thumbnail is
		// accepted only when the container itself validates. A body that merely
		// starts with the RIFF/WEBP magic -- but is opaque or not actually a
		// WebP -- is still refused, so a thumbnail cannot smuggle ciphertext.
		inspection := InspectBlobPrefix(thumbData, false, "image/webp", "")
		if inspection.Verdict != ContentOK || inspection.Kind != "webp" {
			return domain.PhotoSize{}, fmt.Errorf("document thumbnail is not a decodable image: %w", err)
		}
	}
	thumbKey, err := s.blobs.Put(ctx, thumbData)
	if err != nil {
		return domain.PhotoSize{}, err
	}
	w, h := imageDimensions(thumbData, 0, 0)
	blob := domain.FileBlob{
		LocationKey: fmt.Sprintf("doc:%d:m", docID),
		Backend:     domain.MediaBackend(s.blobs.Name()),
		ObjectKey:   thumbKey,
		Size:        int64(len(thumbData)),
		MimeType:    "image/jpeg",
	}
	if err := s.media.PutFileBlob(ctx, blob); err != nil {
		return domain.PhotoSize{}, err
	}
	s.blobCache.put(blob.LocationKey, blob)
	s.prewarmSmallBlob(thumbKey, thumbData)
	return domain.PhotoSize{Kind: domain.PhotoSizeKindDefault, Type: "m", W: w, H: h, Size: len(thumbData)}, nil
}

func (s *Service) generateVideoThumbFallback(ctx context.Context, docID int64, data []byte, spec domain.DocumentSpec) (domain.PhotoSize, bool) {
	if s.thumbs == nil || !documentSpecIsVideo(spec) || len(data) > videoThumbnailMaxInputBytes {
		return domain.PhotoSize{}, false
	}
	thumbData, err := s.thumbs.Extract(ctx, data, spec.MimeType)
	if err != nil {
		s.log.Warn("server-side video thumbnail fallback failed",
			zap.Int64("document_id", docID),
			zap.String("mime_type", spec.MimeType),
			zap.Int64("bytes", int64(len(data))),
			zap.Error(err))
		return domain.PhotoSize{}, false
	}
	thumb, err := s.putDocumentThumb(ctx, docID, thumbData)
	if err != nil {
		s.log.Warn("store server-side video thumbnail failed",
			zap.Int64("document_id", docID),
			zap.String("mime_type", spec.MimeType),
			zap.Int64("thumb_bytes", int64(len(thumbData))),
			zap.Error(err))
		return domain.PhotoSize{}, false
	}
	return thumb, true
}

func (s *Service) generateVideoThumbFallbackFromBlob(ctx context.Context, docID int64, objectKey string, size int64, spec domain.DocumentSpec) (domain.PhotoSize, bool) {
	if s.thumbs == nil || !documentSpecIsVideo(spec) || size <= 0 || size > videoThumbnailMaxInputBytes {
		return domain.PhotoSize{}, false
	}
	release, err := s.acquireThumbReadSlot(ctx)
	if err != nil {
		return domain.PhotoSize{}, false
	}
	defer release()
	data, total, err := s.blobs.GetRange(ctx, objectKey, 0, size)
	if err != nil {
		s.log.Warn("read video blob for thumbnail fallback failed",
			zap.Int64("document_id", docID),
			zap.String("mime_type", spec.MimeType),
			zap.Int64("bytes", size),
			zap.Error(err))
		return domain.PhotoSize{}, false
	}
	if int64(len(data)) != total || total != size {
		s.log.Warn("video blob size mismatch for thumbnail fallback",
			zap.Int64("document_id", docID),
			zap.Int64("expected_size", size),
			zap.Int64("total_size", total),
			zap.Int("read_bytes", len(data)))
		return domain.PhotoSize{}, false
	}
	return s.generateVideoThumbFallback(ctx, docID, data, spec)
}

func documentSpecIsVideo(spec domain.DocumentSpec) bool {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(spec.MimeType)), "video/") {
		return true
	}
	for _, attr := range spec.Attributes {
		if attr.Kind == domain.DocAttrVideo {
			return true
		}
	}
	return false
}

type photoSizeSpec struct {
	Type string
	W    int
	H    int
}

func photoSizeSpecsForAvatar(data []byte) []photoSizeSpec {
	w, h := imageDimensions(data, 640, 640)
	shortSide := w
	if h < shortSide {
		shortSide = h
	}
	sSize := minInt(shortSide, 150)
	aSize := minInt(shortSide, 160)
	return []photoSizeSpec{
		{Type: "s", W: sSize, H: sSize},
		{Type: "a", W: aSize, H: aSize},
		{Type: "c", W: w, H: h},
	}
}

// photoSizeSpecsForMessage generates the download sizes for a photo message ('m' thumbnail + 'x'/'y' large image).
func photoSizeSpecsForMessage(data []byte) []photoSizeSpec {
	w, h := imageDimensions(data, 1280, 1280)
	thumbW, thumbH := scaleDown(w, h, 320)
	return []photoSizeSpec{
		{Type: "m", W: thumbW, H: thumbH},
		{Type: "x", W: w, H: h},
	}
}

func imageDimensions(data []byte, defW, defH int) (int, int) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return defW, defH
	}
	return cfg.Width, cfg.Height
}

func scaleDown(w, h, max int) (int, int) {
	if w <= max && h <= max {
		return w, h
	}
	if w >= h {
		return max, max * h / w
	}
	return max * w / h, max
}

const (
	avatarStillSize            = 640
	avatarMarkupScale          = 0.70
	avatarMarkupMaxSourceBytes = 2 << 20 // guard threshold for small emoji/sticker thumb objects.
	// avatarSourceMaxBytes and avatarSourceMaxPixels bound the stored photo that EnsureAvatarPhoto
	// reads and decodes (Telegram caps photos at 10 MB; the pixel cap matches maxWebpageImagePixels).
	avatarSourceMaxBytes  = int64(10 << 20)
	avatarSourceMaxPixels = int64(25_000_000)
	photoMessageMaxBytes  = int64(10 << 20)
)

// avatarVideoStill generates the static size bytes for an animated avatar. When the emoji/sticker
// markup resolves to a server thumbnail it is composed preferentially: the first frame of a DrKLO-
// generated MP4 may contain only a background gradient, and extracting it directly would permanently
// strip the emoji from the static avatar. It falls back to the ffmpeg first frame only for ordinary
// videos or when markup resources are unavailable.
func (s *Service) avatarVideoStill(ctx context.Context, body assembledUploadBlob, extraSizes []domain.PhotoSize) []byte {
	markup := avatarStillMarkup(extraSizes)
	if still, ok := s.generatedAvatarMarkupStill(ctx, markup); ok {
		return still
	}
	if s.thumbs != nil && body.Size > 0 && body.Size <= videoThumbnailMaxInputBytes {
		release, err := s.acquireThumbReadSlot(ctx)
		if err != nil {
			return s.generatedAvatarStill(ctx, markup)
		}
		defer release()
		data, total, readErr := s.blobs.GetRange(ctx, body.ObjectKey, 0, body.Size)
		if readErr == nil && int64(len(data)) == total && total == body.Size {
			if thumb, extractErr := s.thumbs.Extract(ctx, data, "video/mp4"); extractErr == nil && len(thumb) > 0 {
				return thumb
			} else if extractErr != nil {
				s.log.Debug("extract avatar video first frame failed, falling back to composed still",
					zap.String("object_key", body.ObjectKey),
					zap.Int64("bytes", body.Size),
					zap.Error(extractErr))
			}
		} else if readErr != nil {
			s.log.Warn("read avatar video blob for still failed",
				zap.String("object_key", body.ObjectKey),
				zap.Int64("bytes", body.Size),
				zap.Error(readErr))
		}
	}
	return s.generatedAvatarStill(ctx, markup)
}

func (s *Service) generatedAvatarStill(ctx context.Context, markup domain.PhotoSize) []byte {
	img := generatedAvatarBackground(markup.BackgroundColors)
	if still, ok := s.generatedAvatarMarkupStillOnBackground(ctx, markup, img); ok {
		return still
	}
	return encodeAvatarPNG(img)
}

func (s *Service) generatedAvatarMarkupStill(ctx context.Context, markup domain.PhotoSize) ([]byte, bool) {
	return s.generatedAvatarMarkupStillOnBackground(ctx, markup, generatedAvatarBackground(markup.BackgroundColors))
}

func (s *Service) generatedAvatarMarkupStillOnBackground(ctx context.Context, markup domain.PhotoSize, img *image.RGBA) ([]byte, bool) {
	overlay, tintWhite, ok := s.avatarMarkupOverlay(ctx, markup)
	if !ok {
		return nil, false
	}
	drawAvatarMarkup(img, overlay, tintWhite)
	return encodeAvatarPNG(img), true
}

func generatedAvatarBackground(colors []int) *image.RGBA {
	if len(colors) == 0 {
		colors = []int{0x5b8def, 0x53c6a4}
	}
	first := rgbColor(colors[0])
	last := first
	if len(colors) > 1 {
		last = rgbColor(colors[len(colors)-1])
	}
	img := image.NewRGBA(image.Rect(0, 0, avatarStillSize, avatarStillSize))
	for y := 0; y < avatarStillSize; y++ {
		t := float64(y) / float64(avatarStillSize-1)
		row := lerpColor(first, last, t)
		for x := 0; x < avatarStillSize; x++ {
			img.SetRGBA(x, y, row)
		}
	}
	return img
}

func encodeAvatarPNG(img image.Image) []byte {
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// avatarMarkupOverlay loads the static thumbnail of the document referenced by the markup as the
// composition overlay. The second return value reports whether it must be tinted white: only a
// text_color custom emoji (monochrome, rendered by the client adapted to the text color, whose agreed
// presentation on an avatar background is a white silhouette) needs tinting, while an ordinary colored
// emoji / sticker keeps its original color.
func (s *Service) avatarMarkupOverlay(ctx context.Context, markup domain.PhotoSize) (image.Image, bool, bool) {
	if s == nil || s.media == nil {
		return nil, false, false
	}
	docID := int64(0)
	switch markup.Kind {
	case domain.PhotoSizeKindVideoEmojiMarkup:
		docID = markup.EmojiID
	case domain.PhotoSizeKindVideoStickerMarkup:
		docID = markup.StickerID
	default:
		return nil, false, false
	}
	if docID == 0 {
		return nil, false, false
	}
	doc, found, err := s.media.GetDocument(ctx, docID)
	if err != nil {
		s.log.Warn("load avatar markup document failed", zap.Int64("document_id", docID), zap.Error(err))
		return nil, false, false
	}
	if !found {
		return nil, false, false
	}
	data, ok := s.avatarMarkupBytes(ctx, doc)
	if !ok || !avatarSourceDecodable(data) {
		return nil, false, false
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		s.log.Debug("decode avatar markup thumbnail failed",
			zap.Int64("document_id", doc.ID),
			zap.String("mime_type", doc.MimeType),
			zap.Error(err))
		return nil, false, false
	}
	// The Seed 1x1 transparent image is only an explicit placeholder meaning "no usable static
	// resource", not composable content. Treat it as unavailable and let the caller fall back to the
	// ffmpeg first video frame.
	if img.Bounds().Dx() <= 1 || img.Bounds().Dy() <= 1 {
		return nil, false, false
	}
	return img, documentIsTextColorEmoji(doc), true
}

// documentIsTextColorEmoji reports whether the document is a custom emoji that declares text_color.
func documentIsTextColorEmoji(doc domain.Document) bool {
	for _, attr := range doc.Attributes {
		if attr.Kind == domain.DocAttrCustomEmoji {
			return attr.TextColor
		}
	}
	return false
}

func (s *Service) avatarMarkupBytes(ctx context.Context, doc domain.Document) ([]byte, bool) {
	var best []byte
	bestScore := -1
	for _, thumb := range doc.Thumbs {
		score := avatarThumbScore(thumb)
		if score <= bestScore {
			continue
		}
		switch thumb.Kind {
		case domain.PhotoSizeKindCached:
			if len(thumb.Bytes) == 0 || len(thumb.Bytes) > avatarMarkupMaxSourceBytes {
				continue
			}
			best = append([]byte(nil), thumb.Bytes...)
			bestScore = score
		case domain.PhotoSizeKindDefault, domain.PhotoSizeKindProgressive:
			if thumb.Type == "" || thumb.Size <= 0 || thumb.Size > avatarMarkupMaxSourceBytes {
				continue
			}
			data, ok := s.readSmallBlob(ctx, fmt.Sprintf("doc:%d:%s", doc.ID, thumb.Type), int64(thumb.Size))
			if !ok {
				continue
			}
			best = data
			bestScore = score
		}
	}
	if len(best) > 0 {
		return best, true
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(doc.MimeType)), "image/") &&
		doc.Size > 0 && doc.Size <= avatarMarkupMaxSourceBytes {
		return s.readSmallBlob(ctx, fmt.Sprintf("doc:%d", doc.ID), doc.Size)
	}
	return nil, false
}

func (s *Service) readSmallBlob(ctx context.Context, locationKey string, expectedSize int64) ([]byte, bool) {
	if expectedSize <= 0 || expectedSize > avatarMarkupMaxSourceBytes {
		return nil, false
	}
	blob, found, err := s.media.GetFileBlob(ctx, locationKey)
	if err != nil {
		s.log.Warn("load avatar markup blob metadata failed",
			zap.String("location_key", locationKey),
			zap.Error(err))
		return nil, false
	}
	if !found || blob.Size <= 0 || blob.Size > avatarMarkupMaxSourceBytes {
		return nil, false
	}
	data, total, err := s.blobs.GetRange(ctx, blob.ObjectKey, 0, blob.Size)
	if err != nil {
		s.log.Warn("read avatar markup blob failed",
			zap.String("location_key", locationKey),
			zap.String("object_key", blob.ObjectKey),
			zap.Error(err))
		return nil, false
	}
	if int64(len(data)) != total || total != blob.Size {
		return nil, false
	}
	return data, true
}

func avatarThumbScore(size domain.PhotoSize) int {
	if size.W > 0 && size.H > 0 {
		return size.W * size.H
	}
	if size.Size > 0 {
		return size.Size
	}
	return len(size.Bytes)
}

// drawAvatarMarkup scales the overlay and draws it centered on the background. By default it keeps the
// overlay's original color (colored emoji / sticker avatars) and only tints it to a white silhouette
// when tintWhite is set.
func drawAvatarMarkup(dst *image.RGBA, src image.Image, tintWhite bool) {
	srcBounds := src.Bounds()
	sw, sh := srcBounds.Dx(), srcBounds.Dy()
	if sw <= 0 || sh <= 0 {
		return
	}
	max := int(math.Round(float64(dst.Bounds().Dx()) * avatarMarkupScale))
	if max <= 0 {
		return
	}
	scale := math.Min(float64(max)/float64(sw), float64(max)/float64(sh))
	w := maxInt(1, int(math.Round(float64(sw)*scale)))
	h := maxInt(1, int(math.Round(float64(sh)*scale)))
	rect := image.Rect(
		(dst.Bounds().Dx()-w)/2,
		(dst.Bounds().Dy()-h)/2,
		(dst.Bounds().Dx()+w)/2,
		(dst.Bounds().Dy()+h)/2,
	)
	scaled := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	xdraw.CatmullRom.Scale(scaled, scaled.Bounds(), src, srcBounds, xdraw.Src, nil)
	if tintWhite {
		tintWhitePremultiplied(scaled)
	}
	stddraw.Draw(dst, rect, scaled, image.Point{}, stddraw.Over)
}

// tintWhitePremultiplied tints the overlay in place to a white silhouette (preserving the alpha
// shape). image.RGBA stores premultiplied alpha, so the components must satisfy R,G,B <= A: writing
// the invalid value R=G=B=255 with A<255 makes the draw.Over composition wrap around on arithmetic
// overflow, turning every pixel whose alpha is not exactly 255 nearly black.
func tintWhitePremultiplied(img *image.RGBA) {
	for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
		for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
			_, _, _, a := img.At(x, y).RGBA()
			v := uint8(a >> 8)
			img.SetRGBA(x, y, color.RGBA{R: v, G: v, B: v, A: v})
		}
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func rgbColor(v int) color.RGBA {
	u := uint32(v)
	return color.RGBA{R: uint8(u >> 16), G: uint8(u >> 8), B: uint8(u), A: 255}
}

func lerpColor(a, b color.RGBA, t float64) color.RGBA {
	lerp := func(x, y uint8) uint8 {
		return uint8(float64(x)*(1-t) + float64(y)*t)
	}
	return color.RGBA{R: lerp(a.R, b.R), G: lerp(a.G, b.G), B: lerp(a.B, b.B), A: 255}
}

func imageMimeType(data []byte) string {
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return "image/png"
	}
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return "image/jpeg"
	}
	return "application/octet-stream"
}

func avatarStillMarkup(sizes []domain.PhotoSize) domain.PhotoSize {
	for _, size := range sizes {
		if size.Kind == domain.PhotoSizeKindVideoEmojiMarkup || size.Kind == domain.PhotoSizeKindVideoStickerMarkup {
			return size
		}
		if len(size.BackgroundColors) > 0 {
			return domain.PhotoSize{BackgroundColors: append([]int(nil), size.BackgroundColors...)}
		}
	}
	return domain.PhotoSize{}
}

func randomID() int64 {
	var b [8]byte
	_, _ = rand.Read(b[:])
	v := int64(binary.BigEndian.Uint64(b[:]) >> 1)
	if v == 0 {
		v = 1
	}
	return v
}

func randomFileReference() []byte {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return b
}
