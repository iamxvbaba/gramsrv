package rpc

import (
	"context"
	"errors"
	"hash/fnv"
	"strconv"
	"strings"

	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap"

	"telesrv/internal/compat/tdesktop"
	"telesrv/internal/domain"
)

// uploadedDocumentDiscarder is an optional FilesService capability used to roll
// back a document materialized just before a later RPC step failed.
type uploadedDocumentDiscarder interface {
	DiscardUploadedDocument(ctx context.Context, file domain.UploadedFileRef, docID int64) error
}

// uploadedDocumentFreshMaterializer is an optional FilesService capability that
// reports whether a document was materialized by this call or replayed from an
// existing upload receipt / concurrent request. Only fresh documents may be
// rolled back by the caller.
type uploadedDocumentFreshMaterializer interface {
	CreateDocumentFromUploadFresh(ctx context.Context, file domain.UploadedFileRef, spec domain.DocumentSpec) (domain.Document, bool, error)
}

func (r *Router) accountAppearanceSvc() (AccountAppearanceService, bool) {
	if r == nil || r.deps.Account == nil {
		return nil, false
	}
	svc, ok := r.deps.Account.(AccountAppearanceService)
	return svc, ok
}

func domainWallPaperSettingsFromTL(in tg.WallPaperSettings) domain.AccountWallPaperSettings {
	out := domain.AccountWallPaperSettings{Blur: in.Blur, Motion: in.Motion}
	if v, ok := in.GetBackgroundColor(); ok {
		out.BackgroundColor = &v
	}
	if v, ok := in.GetSecondBackgroundColor(); ok {
		out.SecondBackgroundColor = &v
	}
	if v, ok := in.GetThirdBackgroundColor(); ok {
		out.ThirdBackgroundColor = &v
	}
	if v, ok := in.GetFourthBackgroundColor(); ok {
		out.FourthBackgroundColor = &v
	}
	if v, ok := in.GetIntensity(); ok {
		out.Intensity = &v
	}
	if v, ok := in.GetRotation(); ok {
		out.Rotation = &v
	}
	if v, ok := in.GetEmoticon(); ok {
		out.Emoticon = v
	}
	return out
}

func tgWallPaperSettingsFromDomain(in domain.AccountWallPaperSettings) tg.WallPaperSettings {
	var out tg.WallPaperSettings
	if in.Blur {
		out.SetBlur(true)
	}
	if in.Motion {
		out.SetMotion(true)
	}
	if in.BackgroundColor != nil {
		out.SetBackgroundColor(*in.BackgroundColor)
	}
	if in.SecondBackgroundColor != nil {
		out.SetSecondBackgroundColor(*in.SecondBackgroundColor)
	}
	if in.ThirdBackgroundColor != nil {
		out.SetThirdBackgroundColor(*in.ThirdBackgroundColor)
	}
	if in.FourthBackgroundColor != nil {
		out.SetFourthBackgroundColor(*in.FourthBackgroundColor)
	}
	if in.Intensity != nil {
		out.SetIntensity(*in.Intensity)
	}
	if in.Rotation != nil {
		out.SetRotation(*in.Rotation)
	}
	if in.Emoticon != "" {
		out.SetEmoticon(in.Emoticon)
	}
	return out
}

func (r *Router) tgCustomWallPaper(ctx context.Context, viewerUserID int64, wallpaper domain.CustomWallPaper) (tg.WallPaperClass, bool, error) {
	if r == nil || r.deps.Files == nil {
		return nil, false, nil
	}
	doc, found, err := r.deps.Files.GetDocument(ctx, wallpaper.DocumentID)
	if err != nil {
		return nil, false, err
	}
	if !found || doc.ID == 0 {
		return nil, false, nil
	}
	out := &tg.WallPaper{
		ID:         wallpaper.ID,
		AccessHash: wallpaper.AccessHash,
		Slug:       wallpaper.Slug,
		Document:   tgDocument(doc),
	}
	out.SetCreator(viewerUserID != 0 && wallpaper.CreatorUserID == viewerUserID)
	if wallpaper.ForChat {
		out.SetPattern(true)
	}
	out.SetSettings(tgWallPaperSettingsFromDomain(wallpaper.Settings))
	return out, true, nil
}

func wallPaperRefFromTG(wallpaper tg.WallPaperClass) (domain.AccountWallPaperRef, bool) {
	switch value := wallpaper.(type) {
	case *tg.WallPaper:
		return domain.AccountWallPaperRef{Kind: domain.WallPaperRefCatalog, ID: value.ID, AccessHash: value.AccessHash, Slug: value.Slug}, true
	case *tg.WallPaperNoFile:
		return domain.AccountWallPaperRef{Kind: domain.WallPaperRefNoFile, ID: value.ID}, true
	default:
		return domain.AccountWallPaperRef{}, false
	}
}

func (r *Router) resolveAccountWallPaper(ctx context.Context, userID int64, input tg.InputWallPaperClass) (tg.WallPaperClass, domain.AccountWallPaperRef, bool, error) {
	if input == nil {
		return nil, domain.AccountWallPaperRef{}, false, nil
	}
	svc, hasSvc := r.accountAppearanceSvc()
	switch value := input.(type) {
	case *tg.InputWallPaper:
		if hasSvc {
			custom, found, err := svc.GetCustomWallPaper(ctx, value.ID, value.AccessHash)
			if err != nil {
				return nil, domain.AccountWallPaperRef{}, false, err
			}
			if found {
				resolved, ok, err := r.tgCustomWallPaper(ctx, userID, custom)
				if err != nil {
					return nil, domain.AccountWallPaperRef{}, false, err
				}
				if ok {
					return resolved, custom.Ref(), true, nil
				}
				return nil, domain.AccountWallPaperRef{}, false, nil
			}
		}
	case *tg.InputWallPaperSlug:
		if hasSvc {
			custom, found, err := svc.GetCustomWallPaperBySlug(ctx, value.Slug)
			if err != nil {
				return nil, domain.AccountWallPaperRef{}, false, err
			}
			if found {
				resolved, ok, err := r.tgCustomWallPaper(ctx, userID, custom)
				if err != nil {
					return nil, domain.AccountWallPaperRef{}, false, err
				}
				if ok {
					return resolved, custom.Ref(), true, nil
				}
				return nil, domain.AccountWallPaperRef{}, false, nil
			}
		}
	}
	found, ok := tdesktop.LookupWallPaper(input)
	if !ok {
		return nil, domain.AccountWallPaperRef{}, false, nil
	}
	ref, ok := wallPaperRefFromTG(found)
	if !ok {
		return nil, domain.AccountWallPaperRef{}, false, nil
	}
	return found, ref, true, nil
}

func (r *Router) resolveSavedWallPaper(ctx context.Context, viewerUserID int64, saved domain.SavedWallPaper) (tg.WallPaperClass, bool) {
	svc, hasSvc := r.accountAppearanceSvc()
	if hasSvc && saved.Ref.Kind == domain.WallPaperRefCustom {
		custom, found, err := svc.GetCustomWallPaper(ctx, saved.Ref.ID, saved.Ref.AccessHash)
		if err != nil || !found {
			return nil, false
		}
		resolved, ok, err := r.tgCustomWallPaper(ctx, viewerUserID, custom)
		if err != nil || !ok {
			return nil, false
		}
		applyWallPaperSettings(resolved, saved.Settings)
		return resolved, true
	}
	var input tg.InputWallPaperClass
	switch {
	case saved.Ref.Kind == domain.WallPaperRefNoFile:
		input = &tg.InputWallPaperNoFile{ID: saved.Ref.ID}
	case saved.Ref.Kind == domain.WallPaperRefCatalog:
		input = &tg.InputWallPaper{ID: saved.Ref.ID, AccessHash: saved.Ref.AccessHash}
	case saved.Ref.Slug != "":
		input = &tg.InputWallPaperSlug{Slug: saved.Ref.Slug}
	default:
		return nil, false
	}
	resolved, ok := tdesktop.LookupWallPaper(input)
	if !ok {
		return nil, false
	}
	applyWallPaperSettings(resolved, saved.Settings)
	return resolved, true
}

func applyWallPaperSettings(wallpaper tg.WallPaperClass, settings domain.AccountWallPaperSettings) {
	tgSettings := tgWallPaperSettingsFromDomain(settings)
	switch value := wallpaper.(type) {
	case *tg.WallPaper:
		value.SetSettings(tgSettings)
	case *tg.WallPaperNoFile:
		value.SetSettings(tgSettings)
	}
}

func accountWallPapersHash(wallpapers []tg.WallPaperClass) int64 {
	h := fnv.New64a()
	for _, wallpaper := range wallpapers {
		switch value := wallpaper.(type) {
		case *tg.WallPaper:
			_, _ = h.Write([]byte("W:" + strconv.FormatInt(value.ID, 10) + ":" + strconv.FormatInt(value.AccessHash, 10) + ":" + value.Slug))
			if settings, ok := value.GetSettings(); ok {
				_, _ = h.Write([]byte(settings.String()))
			}
		case *tg.WallPaperNoFile:
			_, _ = h.Write([]byte("N:" + strconv.FormatInt(value.ID, 10)))
			if settings, ok := value.GetSettings(); ok {
				_, _ = h.Write([]byte(settings.String()))
			}
		}
	}
	hash := int64(h.Sum64())
	if hash == 0 {
		return 1
	}
	return hash
}

func (r *Router) onAccountGetWallPapers(ctx context.Context, hash int64) (tg.AccountWallPapersClass, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	svc, hasSvc := r.accountAppearanceSvc()
	if !hasSvc {
		return tdesktop.WallPapers(hash), nil
	}
	base := tdesktop.WallPapers(0).(*tg.AccountWallPapers)
	wallpapers := append([]tg.WallPaperClass(nil), base.Wallpapers...)
	identityIndex := make(map[string]int, len(wallpapers))
	idIndex := make(map[int64]int, len(wallpapers))
	indexWallPaper := func(index int) {
		if index < 0 || index >= len(wallpapers) {
			return
		}
		ref, ok := wallPaperRefFromTG(wallpapers[index])
		if !ok {
			return
		}
		identityIndex[wallpaperIdentity(ref)] = index
		if ref.ID != 0 {
			idIndex[ref.ID] = index
		}
	}
	for i := range wallpapers {
		indexWallPaper(i)
	}
	lookupIndex := func(ref domain.AccountWallPaperRef) (int, bool) {
		if index, ok := identityIndex[wallpaperIdentity(ref)]; ok {
			return index, true
		}
		if ref.ID != 0 {
			if index, ok := idIndex[ref.ID]; ok {
				return index, true
			}
		}
		return 0, false
	}
	appendWallPaper := func(wallpaper tg.WallPaperClass) {
		if wallpaper == nil {
			return
		}
		wallpapers = append(wallpapers, wallpaper)
		indexWallPaper(len(wallpapers) - 1)
	}
	upsertWallPaper := func(wallpaper tg.WallPaperClass) {
		if wallpaper == nil {
			return
		}
		ref, ok := wallPaperRefFromTG(wallpaper)
		if !ok {
			appendWallPaper(wallpaper)
			return
		}
		if index, exists := lookupIndex(ref); exists {
			if oldRef, oldOK := wallPaperRefFromTG(wallpapers[index]); oldOK {
				delete(identityIndex, wallpaperIdentity(oldRef))
				if oldRef.ID != 0 {
					delete(idIndex, oldRef.ID)
				}
			}
			wallpapers[index] = wallpaper
			indexWallPaper(index)
			return
		}
		appendWallPaper(wallpaper)
	}
	saved, err := svc.ListSavedWallPapers(ctx, userID)
	if err != nil {
		return nil, internalErr()
	}
	// Saved entries replace the matching built-in/catalog identity so account
	// settings overrides (blur/colors/emoji) and the not-modified hash reflect
	// them instead of being discarded by catalog dedupe.
	for _, item := range saved {
		if wallpaper, ok := r.resolveSavedWallPaper(ctx, userID, item); ok {
			upsertWallPaper(wallpaper)
		}
	}
	custom, err := svc.ListCustomWallPapersByCreator(ctx, userID)
	if err != nil {
		return nil, internalErr()
	}
	for _, item := range custom {
		wallpaper, ok, err := r.tgCustomWallPaper(ctx, userID, item)
		if err != nil {
			return nil, internalErr()
		}
		if ok {
			if ref, ok := wallPaperRefFromTG(wallpaper); ok {
				if _, exists := lookupIndex(ref); exists {
					continue
				}
			}
			appendWallPaper(wallpaper)
		}
	}
	computed := accountWallPapersHash(wallpapers)
	if hash != 0 && hash == computed {
		return &tg.AccountWallPapersNotModified{}, nil
	}
	return &tg.AccountWallPapers{Hash: computed, Wallpapers: wallpapers}, nil
}

func wallpaperIdentity(ref domain.AccountWallPaperRef) string {
	return ref.Kind + ":" + strconv.FormatInt(ref.ID, 10) + ":" + ref.Slug
}

func (r *Router) onAccountGetWallPaper(ctx context.Context, req *tg.AccountGetWallPaperRequest) (tg.WallPaperClass, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if req == nil {
		return nil, tgerr400("WALLPAPER_INVALID")
	}
	found, ref, ok, err := r.resolveAccountWallPaper(ctx, userID, req.Wallpaper)
	if err != nil {
		return nil, internalErr()
	}
	if !ok {
		r.log.Info("wallpaper reference rejected", wallpaperReferenceLogFields("account.getWallPaper", req.Wallpaper)...)
		return nil, tgerr400("WALLPAPER_INVALID")
	}
	if svc, hasSvc := r.accountAppearanceSvc(); hasSvc {
		saved, err := svc.ListSavedWallPapers(ctx, userID)
		if err != nil {
			return nil, internalErr()
		}
		for _, item := range saved {
			if domain.SameAccountWallPaper(item.Ref, ref) {
				applyWallPaperSettings(found, item.Settings)
				break
			}
		}
	}
	return found, nil
}

func (r *Router) onAccountGetMultiWallPapers(ctx context.Context, req *tg.AccountGetMultiWallPapersRequest) ([]tg.WallPaperClass, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if req == nil || len(req.Wallpapers) > 100 {
		return nil, tgerr400("WALLPAPER_INVALID")
	}
	var saved []domain.SavedWallPaper
	if svc, hasSvc := r.accountAppearanceSvc(); hasSvc {
		saved, err = svc.ListSavedWallPapers(ctx, userID)
		if err != nil {
			return nil, internalErr()
		}
	}
	found := make([]tg.WallPaperClass, 0, len(req.Wallpapers))
	for _, input := range req.Wallpapers {
		wallpaper, ref, ok, err := r.resolveAccountWallPaper(ctx, userID, input)
		if err != nil {
			return nil, internalErr()
		}
		if !ok {
			r.log.Debug("wallpaper reference skipped", wallpaperReferenceLogFields("account.getMultiWallPapers", input)...)
			continue
		}
		for _, item := range saved {
			if domain.SameAccountWallPaper(item.Ref, ref) {
				applyWallPaperSettings(wallpaper, item.Settings)
				break
			}
		}
		found = append(found, wallpaper)
	}
	return found, nil
}

func (r *Router) onAccountSaveWallPaper(ctx context.Context, req *tg.AccountSaveWallPaperRequest) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if req == nil {
		return false, tgerr400("WALLPAPER_INVALID")
	}
	_, ref, ok, err := r.resolveAccountWallPaper(ctx, userID, req.Wallpaper)
	if err != nil {
		return false, internalErr()
	}
	if !ok {
		r.log.Info("wallpaper reference rejected", wallpaperReferenceLogFields("account.saveWallPaper", req.Wallpaper)...)
		return false, tgerr400("WALLPAPER_INVALID")
	}
	if svc, hasSvc := r.accountAppearanceSvc(); hasSvc {
		if req.Unsave {
			if err := svc.SaveWallPaper(ctx, userID, ref, domain.AccountWallPaperSettings{}, true); err != nil {
				if errors.Is(err, domain.ErrWallPaperInvalid) {
					return false, tgerr400("WALLPAPER_INVALID")
				}
				return false, internalErr()
			}
		} else if err := svc.SaveWallPaper(ctx, userID, ref, domainWallPaperSettingsFromTL(req.Settings), false); err != nil {
			if errors.Is(err, domain.ErrWallPaperInvalid) {
				return false, tgerr400("WALLPAPER_INVALID")
			}
			return false, internalErr()
		}
		r.invalidateRPCProjectionForUser(userID)
	}
	return true, nil
}

func (r *Router) onAccountInstallWallPaper(ctx context.Context, req *tg.AccountInstallWallPaperRequest) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if req == nil {
		return false, tgerr400("WALLPAPER_INVALID")
	}
	_, ref, ok, err := r.resolveAccountWallPaper(ctx, userID, req.Wallpaper)
	if err != nil {
		return false, internalErr()
	}
	if !ok {
		return false, tgerr400("WALLPAPER_INVALID")
	}
	if svc, hasSvc := r.accountAppearanceSvc(); hasSvc {
		if err := svc.InstallWallPaper(ctx, userID, ref, domainWallPaperSettingsFromTL(req.Settings)); err != nil {
			if errors.Is(err, domain.ErrWallPaperInvalid) {
				return false, tgerr400("WALLPAPER_INVALID")
			}
			return false, internalErr()
		}
		r.invalidateRPCProjectionForUser(userID)
	}
	return true, nil
}

func (r *Router) onAccountResetWallPapers(ctx context.Context) (bool, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if svc, hasSvc := r.accountAppearanceSvc(); hasSvc {
		if err := svc.ResetWallPapers(ctx, userID); err != nil {
			return false, internalErr()
		}
		r.invalidateRPCProjectionForUser(userID)
	}
	return true, nil
}

func (r *Router) onAccountUploadWallPaper(ctx context.Context, req *tg.AccountUploadWallPaperRequest) (tg.WallPaperClass, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if req == nil || r.deps.Files == nil {
		return nil, tgerr400("WALLPAPER_INVALID")
	}
	mimeType := strings.ToLower(strings.TrimSpace(req.MimeType))
	if mimeType != "image/jpeg" && mimeType != "image/png" {
		return nil, tgerr400("WALLPAPER_MIME_INVALID")
	}
	ref, ok := uploadedFileRef(userID, req.File)
	if !ok {
		return nil, tgerr400("WALLPAPER_INVALID")
	}
	if err := r.checkUploadPartsLimit(ctx, userID, ref); err != nil {
		return nil, err
	}
	svc, hasSvc := r.accountAppearanceSvc()
	nextWallPaperID := func() (int64, string) {
		id := randomNonZeroInt64()
		if id < 0 {
			id = -id
		}
		if id == 0 {
			id = 1
		}
		return id, "telesrv" + strconv.FormatInt(id, 10)
	}
	var id int64
	slug := ""
	if hasSvc {
		owned, err := svc.ListCustomWallPapersByCreator(ctx, userID)
		if err != nil {
			return nil, internalErr()
		}
		if len(owned) >= domain.MaxCustomWallPapersPerCreator {
			return nil, tgerr400("WALLPAPER_INVALID")
		}
		for attempt := 0; attempt < 4; attempt++ {
			id, slug = nextWallPaperID()
			if _, found, err := svc.GetCustomWallPaperBySlug(ctx, slug); err != nil {
				return nil, internalErr()
			} else if !found {
				break
			}
			id = 0
		}
		if id == 0 {
			return nil, internalErr()
		}
	} else {
		id, slug = nextWallPaperID()
	}
	fileName := strings.TrimSpace(ref.Name)
	if fileName == "" {
		if mimeType == "image/png" {
			fileName = "wallpaper.png"
		} else {
			fileName = "wallpaper.jpg"
		}
	}
	spec := domain.DocumentSpec{
		MimeType:   mimeType,
		Attributes: []domain.DocumentAttribute{{Kind: domain.DocAttrFilename, FileName: fileName}},
	}
	doc, fresh := domain.Document{}, true
	if materializer, ok := r.deps.Files.(uploadedDocumentFreshMaterializer); ok {
		doc, fresh, err = materializer.CreateDocumentFromUploadFresh(ctx, ref, spec)
	} else {
		doc, err = r.deps.Files.CreateDocumentFromUpload(ctx, ref, spec)
	}
	if err != nil {
		return nil, mediaUploadErr(err)
	}
	accessHash := randomNonZeroInt64()
	settings := domainWallPaperSettingsFromTL(req.Settings)
	wallpaper := domain.CustomWallPaper{
		ID:            id,
		AccessHash:    accessHash,
		Slug:          slug,
		CreatorUserID: userID,
		DocumentID:    doc.ID,
		ForChat:       req.ForChat,
		Settings:      settings,
		CreatedAt:     int(r.clock.Now().Unix()),
	}
	if hasSvc {
		if err := svc.CreateCustomWallPaper(ctx, wallpaper); err != nil {
			// Never discard a replayed or concurrently shared document: a retried
			// upload can resolve to the document backing an already-created
			// wallpaper, and deleting it would cascade that wallpaper row away.
			if fresh && !r.customWallPaperDocumentReferenced(ctx, svc, userID, doc.ID) {
				if cleaner, ok := r.deps.Files.(uploadedDocumentDiscarder); ok {
					if cleanupErr := cleaner.DiscardUploadedDocument(ctx, ref, doc.ID); cleanupErr != nil {
						r.log.Warn("discard failed wallpaper document",
							zap.Int64("user_id", userID), zap.Int64("document_id", doc.ID), zap.Error(cleanupErr))
					}
				}
			}
			if errors.Is(err, domain.ErrWallPaperInvalid) {
				return nil, tgerr400("WALLPAPER_INVALID")
			}
			return nil, internalErr()
		}
		r.invalidateRPCProjectionForUser(userID)
	}
	out := &tg.WallPaper{
		ID:         wallpaper.ID,
		AccessHash: wallpaper.AccessHash,
		Slug:       wallpaper.Slug,
		Document:   tgDocument(doc),
	}
	out.SetCreator(true)
	if req.ForChat {
		out.SetPattern(true)
	}
	out.SetSettings(req.Settings)
	return out, nil
}

// customWallPaperDocumentReferenced reports whether docID is already backing a
// custom wallpaper. On lookup failure it errs on the side of keeping the
// document: orphan maintenance can reclaim an unreferenced upload, while a
// wrong delete cascades the wallpaper row away.
func (r *Router) customWallPaperDocumentReferenced(ctx context.Context, svc AccountAppearanceService, userID, docID int64) bool {
	if svc == nil || docID == 0 {
		return false
	}
	owned, err := svc.ListCustomWallPapersByCreator(ctx, userID)
	if err != nil {
		if r.log != nil {
			r.log.Warn("check wallpaper document reference failed",
				zap.Int64("user_id", userID), zap.Int64("document_id", docID), zap.Error(err))
		}
		return true
	}
	for _, wallpaper := range owned {
		if wallpaper.DocumentID == docID {
			return true
		}
	}
	return false
}

func accountRingtonesHash(ids []int64) int64 {
	h := fnv.New64a()
	for _, id := range ids {
		_, _ = h.Write([]byte(strconv.FormatInt(id, 10) + ","))
	}
	hash := int64(h.Sum64())
	if hash == 0 {
		return 1
	}
	return hash
}

func (r *Router) onAccountGetSavedRingtones(ctx context.Context, hash int64) (tg.AccountSavedRingtonesClass, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	svc, hasSvc := r.accountAppearanceSvc()
	if !hasSvc {
		return &tg.AccountSavedRingtones{Hash: 0, Ringtones: []tg.DocumentClass{}}, nil
	}
	ids, err := svc.ListRingtoneIDs(ctx, userID, domain.MaxSavedRingtones)
	if err != nil {
		return nil, internalErr()
	}
	computed := accountRingtonesHash(ids)
	if hash != 0 && hash == computed {
		return &tg.AccountSavedRingtonesNotModified{}, nil
	}
	docs := make([]tg.DocumentClass, 0, len(ids))
	if r.deps.Files != nil {
		for _, id := range ids {
			doc, found, err := r.deps.Files.GetDocument(ctx, id)
			if err != nil {
				return nil, internalErr()
			}
			if found {
				docs = append(docs, tgDocument(doc))
			}
		}
	}
	return &tg.AccountSavedRingtones{Hash: computed, Ringtones: docs}, nil
}

func (r *Router) onAccountUploadRingtone(ctx context.Context, req *tg.AccountUploadRingtoneRequest) (tg.DocumentClass, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if req == nil || r.deps.Files == nil {
		return nil, tgerr400("RINGTONE_INVALID")
	}
	mimeType := strings.ToLower(strings.TrimSpace(req.MimeType))
	if !strings.HasPrefix(mimeType, "audio/") {
		return nil, tgerr400("RINGTONE_MIME_INVALID")
	}
	ref, ok := uploadedFileRef(userID, req.File)
	if !ok {
		return nil, tgerr400("RINGTONE_INVALID")
	}
	if err := r.checkUploadPartsLimit(ctx, userID, ref); err != nil {
		return nil, err
	}
	fileName := strings.TrimSpace(req.FileName)
	if fileName == "" {
		fileName = strings.TrimSpace(ref.Name)
	}
	if fileName == "" {
		fileName = "ringtone"
	}
	spec := domain.DocumentSpec{MimeType: mimeType}
	if fileName != "" {
		spec.Attributes = []domain.DocumentAttribute{{Kind: domain.DocAttrFilename, FileName: fileName}}
	}
	doc, err := r.deps.Files.CreateDocumentFromUpload(ctx, ref, spec)
	if err != nil {
		return nil, mediaUploadErr(err)
	}
	return tgDocument(doc), nil
}

func (r *Router) ringtoneDocumentFromInput(ctx context.Context, input tg.InputDocumentClass) (domain.Document, error) {
	in, ok := input.(*tg.InputDocument)
	if !ok || in == nil || in.ID == 0 || r.deps.Files == nil {
		return domain.Document{}, tgerr400("RINGTONE_INVALID")
	}
	doc, found, err := r.deps.Files.GetDocument(ctx, in.ID)
	if err != nil {
		return domain.Document{}, internalErr()
	}
	if !found || doc.AccessHash != in.AccessHash || (!strings.HasPrefix(strings.ToLower(doc.MimeType), "audio/") && !doc.IsMusic()) {
		return domain.Document{}, tgerr400("RINGTONE_INVALID")
	}
	return doc, nil
}

func (r *Router) onAccountSaveRingtone(ctx context.Context, req *tg.AccountSaveRingtoneRequest) (tg.AccountSavedRingtoneClass, error) {
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	if req == nil {
		return nil, tgerr400("RINGTONE_INVALID")
	}
	doc, err := r.ringtoneDocumentFromInput(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if svc, hasSvc := r.accountAppearanceSvc(); hasSvc {
		if err := svc.SaveRingtone(ctx, userID, doc.ID, req.Unsave); err != nil {
			return nil, internalErr()
		}
		r.invalidateRPCProjectionForUser(userID)
	}
	if req.Unsave || strings.EqualFold(doc.MimeType, "audio/mpeg") || strings.EqualFold(doc.MimeType, "audio/mp3") {
		return &tg.AccountSavedRingtone{}, nil
	}
	return &tg.AccountSavedRingtoneConverted{Document: tgDocument(doc)}, nil
}
