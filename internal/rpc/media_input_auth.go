package rpc

import (
	"context"

	"github.com/iamxvbaba/td/tg"

	"telesrv/internal/domain"
)

// inputPhotoWithAccess resolves an InputPhoto only when the caller supplied the
// photo's real access_hash. Photo ids are sequential and global; the access hash
// is the capability that proves the caller was allowed to see the photo. Several
// RPCs accept an InputPhoto outside resolveInputMedia, and resolving a bare id
// there would leak the stored Photo (including its access hash and download
// reference) to any authenticated user who guesses the id.
func (r *Router) inputPhotoWithAccess(ctx context.Context, input tg.InputPhotoClass) (domain.Photo, bool, error) {
	photoInput, ok := input.(*tg.InputPhoto)
	if !ok || photoInput == nil || photoInput.ID == 0 || photoInput.AccessHash == 0 || r.deps.Files == nil {
		return domain.Photo{}, false, nil
	}
	photo, found, err := r.deps.Files.GetPhoto(ctx, photoInput.ID)
	if err != nil {
		return domain.Photo{}, false, err
	}
	if !found || photo.AccessHash == 0 || photo.AccessHash != photoInput.AccessHash {
		return domain.Photo{}, false, nil
	}
	return photo, true, nil
}

// inputDocumentWithAccess is the document counterpart of inputPhotoWithAccess.
func (r *Router) inputDocumentWithAccess(ctx context.Context, input tg.InputDocumentClass) (domain.Document, bool, error) {
	documentInput, ok := input.(*tg.InputDocument)
	if !ok || documentInput == nil || documentInput.ID == 0 || documentInput.AccessHash == 0 || r.deps.Files == nil {
		return domain.Document{}, false, nil
	}
	document, found, err := r.deps.Files.GetDocument(ctx, documentInput.ID)
	if err != nil {
		return domain.Document{}, false, err
	}
	if !found || document.ID == 0 || document.AccessHash == 0 || document.AccessHash != documentInput.AccessHash {
		return domain.Document{}, false, nil
	}
	return document, true, nil
}
