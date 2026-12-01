package rpc

import (
	"context"

	"telesrv/internal/domain"
)

// maxUploadFileParts returns the upload part tier advertised to this account in
// help.getAppConfig (upload_max_fileparts_default / upload_max_fileparts_premium).
// Premium is read through the same cheap base-user cache path as the other
// dual-tier limits; when the user service is not wired the non-Premium tier applies.
func (r *Router) maxUploadFileParts(ctx context.Context, userID int64) int {
	return domain.UploadMaxFileParts(r.viewerPremium(ctx, userID))
}

// checkUploadPartsLimit rejects an upload whose declared part count exceeds the
// caller's tier. This is the server-side counterpart of the upload_max_fileparts
// appConfig limit that clients already self-apply.
//
// The declared count is a sound upper bound on the file size: each saved part is at
// most MaxUploadPartBytes, and loadAndValidateUploadParts requires the stored part
// count to equal the declared one, so a client cannot declare fewer parts than it
// stores. The check runs before materialization, so an oversized upload never
// allocates a permanent blob or a documents/photo row.
func (r *Router) checkUploadPartsLimit(ctx context.Context, userID int64, file domain.UploadedFileRef) error {
	if file.Parts > r.maxUploadFileParts(ctx, userID) {
		return filePartsInvalidErr()
	}
	return nil
}
