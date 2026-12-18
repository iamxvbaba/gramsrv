package rpc

import (
	"context"
	"testing"
	"time"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	appstories "telesrv/internal/app/stories"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

func TestPhotosGetUserPhotosPreservesMaxIDRefreshOffset(t *testing.T) {
	ctx := context.Background()
	userStore := memory.NewUserStore()
	user, err := userStore.Create(ctx, domain.User{AccessHash: 21, Phone: "15550002101", FirstName: "Photo"})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	files := &fakeFiles{
		profilePhotos:      []domain.Photo{{ID: 9100000000000000301, AccessHash: 9, DCID: 2}},
		profilePhotosTotal: 1,
	}
	r := New(Config{}, Deps{
		Users: appusers.NewService(userStore),
		Files: files,
	}, zaptest.NewLogger(t), clock.System)

	got, err := r.onPhotosGetUserPhotos(WithUserID(ctx, user.ID), &tg.PhotosGetUserPhotosRequest{
		UserID: &tg.InputUser{UserID: user.ID, AccessHash: user.AccessHash},
		Offset: -1,
		MaxID:  9100000000000000301,
		Limit:  1,
	})
	if err != nil {
		t.Fatalf("get user photos: %v", err)
	}
	if _, ok := got.(*tg.PhotosPhotos); !ok {
		t.Fatalf("get user photos = %T, want *tg.PhotosPhotos", got)
	}
	if files.lastProfileOffset != -1 || files.lastProfileMaxID != 9100000000000000301 || files.lastProfileLimit != 1 {
		t.Fatalf("profile photo args offset=%d max_id=%d limit=%d, want -1/exact/1", files.lastProfileOffset, files.lastProfileMaxID, files.lastProfileLimit)
	}
}

// TestPhotoUserPhotosOfFrozenPeerIsEmptyAlbum locks the two-avatar artifact:
// a frozen (or durably deleted) account is a peer tombstone whose main avatar
// collapses to the "Deleted account" placeholder, so its profile photo album
// must not keep serving the real photo. The album data stays in Files storage —
// unfreezing reverts this to the real photos without any data loss.
func TestPhotosGetUserPhotosOfFrozenPeerIsEmptyAlbum(t *testing.T) {
	ctx := context.Background()
	userStore := memory.NewUserStore()
	target, err := userStore.Create(ctx, domain.User{AccessHash: 24, Phone: "15550002104", FirstName: "FrozenTarget"})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	viewer, err := userStore.Create(ctx, domain.User{AccessHash: 25, Phone: "15550002105", FirstName: "Viewer"})
	if err != nil {
		t.Fatalf("create viewer: %v", err)
	}
	freeze := freezeMarkTestFreezes{items: map[int64]domain.AccountFreeze{
		target.ID: {UserID: target.ID, Frozen: true},
	}}
	files := &fakeFiles{
		profilePhotos:      []domain.Photo{{ID: 9100000000000000310, AccessHash: 9, DCID: 2}},
		profilePhotosTotal: 1,
	}
	r := New(Config{}, Deps{
		Users:   appusers.NewService(userStore, appusers.WithAccountFreezeProvider(freeze)),
		Files:   files,
		Privacy: &fakePhotoPrivacy{allow: true},
	}, zaptest.NewLogger(t), clock.System)

	got, err := r.onPhotosGetUserPhotos(WithUserID(ctx, viewer.ID), &tg.PhotosGetUserPhotosRequest{
		UserID: &tg.InputUser{UserID: target.ID, AccessHash: target.AccessHash},
		Limit:  10,
	})
	if err != nil {
		t.Fatalf("get frozen user photos: %v", err)
	}
	album, ok := got.(*tg.PhotosPhotos)
	if !ok {
		t.Fatalf("get user photos = %T, want *tg.PhotosPhotos", got)
	}
	if len(album.Photos) != 0 {
		t.Fatalf("frozen album photos = %d, want 0 (deleted placeholder only)", len(album.Photos))
	}
	if files.lastProfileCalls != 0 {
		t.Fatalf("frozen album hit Files store %d times, want projected empty", files.lastProfileCalls)
	}
	if len(album.Users) != 1 {
		t.Fatalf("frozen album users = %d, want tombstone user", len(album.Users))
	}
	peer, ok := album.Users[0].(*tg.User)
	if !ok {
		t.Fatalf("frozen album user = %T, want *tg.User", album.Users[0])
	}
	if !peer.Deleted {
		t.Fatalf("frozen album user deleted = false, want tombstone")
	}

	delete(freeze.items, target.ID)
	got, err = r.onPhotosGetUserPhotos(WithUserID(ctx, viewer.ID), &tg.PhotosGetUserPhotosRequest{
		UserID: &tg.InputUser{UserID: target.ID, AccessHash: target.AccessHash},
		Limit:  10,
	})
	if err != nil {
		t.Fatalf("get unfrozen user photos: %v", err)
	}
	album, ok = got.(*tg.PhotosPhotos)
	if !ok {
		t.Fatalf("unfrozen user photos = %T, want *tg.PhotosPhotos", got)
	}
	if len(album.Photos) != 1 {
		t.Fatalf("unfrozen album photos = %d, want restored real photo", len(album.Photos))
	}
	if files.lastProfileCalls == 0 {
		t.Fatalf("unfrozen album did not reach Files store")
	}
}

type fakePhotoPrivacy struct {
	allow bool
	err   error
	calls int
}

func (f *fakePhotoPrivacy) GetRules(context.Context, int64, domain.PrivacyKey) (domain.PrivacyRules, error) {
	return domain.PrivacyRules{}, nil
}
func (f *fakePhotoPrivacy) SetRules(context.Context, int64, domain.PrivacyKey, []domain.PrivacyRule) (domain.PrivacyRules, error) {
	return domain.PrivacyRules{}, nil
}
func (f *fakePhotoPrivacy) AddAllowUser(context.Context, int64, domain.PrivacyKey, int64) (domain.PrivacyRules, bool, error) {
	return domain.PrivacyRules{}, false, nil
}
func (f *fakePhotoPrivacy) CanSee(context.Context, int64, int64, domain.PrivacyKey) (bool, error) {
	f.calls++
	return f.allow, f.err
}

func TestPhotosGetUserPhotosHonorsPrivacyAndAccessHash(t *testing.T) {
	ctx := context.Background()
	userStore := memory.NewUserStore()
	target, err := userStore.Create(ctx, domain.User{AccessHash: 31, Phone: "15550002111", FirstName: "Target"})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	viewer, err := userStore.Create(ctx, domain.User{AccessHash: 32, Phone: "15550002112", FirstName: "Viewer"})
	if err != nil {
		t.Fatalf("create viewer: %v", err)
	}
	files := &fakeFiles{
		profilePhotos:      []domain.Photo{{ID: 9100000000000000401, AccessHash: 91, DCID: 2}},
		profilePhotosTotal: 1,
	}
	privacy := &fakePhotoPrivacy{allow: false}
	r := New(Config{}, Deps{
		Users:   appusers.NewService(userStore),
		Files:   files,
		Privacy: privacy,
	}, zaptest.NewLogger(t), clock.System)
	reqCtx := WithUserID(ctx, viewer.ID)

	// Hidden profile photo returns an empty album without touching Files.
	album, err := r.onPhotosGetUserPhotos(reqCtx, &tg.PhotosGetUserPhotosRequest{
		UserID: &tg.InputUser{UserID: target.ID, AccessHash: target.AccessHash},
		Limit:  10,
	})
	if err != nil {
		t.Fatalf("hidden album: %v", err)
	}
	photos, ok := album.(*tg.PhotosPhotos)
	if !ok || len(photos.Photos) != 0 {
		t.Fatalf("hidden album = %#v, want empty PhotosPhotos", album)
	}
	if privacy.calls != 1 || files.lastProfileCalls != 0 {
		t.Fatalf("hidden album calls privacy=%d files=%d, want 1/0", privacy.calls, files.lastProfileCalls)
	}

	// Zero and wrong access hashes are rejected before any lookup.
	for _, hash := range []int64{0, target.AccessHash + 1} {
		if _, err := r.onPhotosGetUserPhotos(reqCtx, &tg.PhotosGetUserPhotosRequest{
			UserID: &tg.InputUser{UserID: target.ID, AccessHash: hash},
			Limit:  10,
		}); err == nil {
			t.Fatalf("access_hash %d was accepted", hash)
		}
	}
	if files.lastProfileCalls != 0 {
		t.Fatalf("rejected access hashes hit Files store %d times", files.lastProfileCalls)
	}

	// Friendly privacy opens the album.
	privacy.allow = true
	album, err = r.onPhotosGetUserPhotos(reqCtx, &tg.PhotosGetUserPhotosRequest{
		UserID: &tg.InputUser{UserID: target.ID, AccessHash: target.AccessHash},
		Limit:  10,
	})
	if err != nil {
		t.Fatalf("allowed album: %v", err)
	}
	if photos, ok := album.(*tg.PhotosPhotos); !ok || len(photos.Photos) != 1 {
		t.Fatalf("allowed album = %#v, want one photo", album)
	}

	// Self lookup never consults privacy and succeeds even with nil privacy.
	selfFiles := &fakeFiles{
		profilePhotos:      []domain.Photo{{ID: 9100000000000000402, AccessHash: 92, DCID: 2}},
		profilePhotosTotal: 1,
	}
	selfRouter := New(Config{}, Deps{Users: appusers.NewService(userStore), Files: selfFiles}, zaptest.NewLogger(t), clock.System)
	album, err = selfRouter.onPhotosGetUserPhotos(WithUserID(ctx, viewer.ID), &tg.PhotosGetUserPhotosRequest{
		UserID: &tg.InputUser{UserID: viewer.ID, AccessHash: viewer.AccessHash},
		Limit:  10,
	})
	if err != nil {
		t.Fatalf("self album: %v", err)
	}
	if photos, ok := album.(*tg.PhotosPhotos); !ok || len(photos.Photos) != 1 {
		t.Fatalf("self album = %#v, want one photo", album)
	}

	// Missing privacy wiring fails closed for another account's album.
	noPrivacyFiles := &fakeFiles{profilePhotosTotal: 1}
	noPrivacy := New(Config{}, Deps{Users: appusers.NewService(userStore), Files: noPrivacyFiles}, zaptest.NewLogger(t), clock.System)
	album, err = noPrivacy.onPhotosGetUserPhotos(reqCtx, &tg.PhotosGetUserPhotosRequest{
		UserID: &tg.InputUser{UserID: target.ID, AccessHash: target.AccessHash},
		Limit:  10,
	})
	if err != nil {
		t.Fatalf("nil privacy album: %v", err)
	}
	if photos, ok := album.(*tg.PhotosPhotos); !ok || len(photos.Photos) != 0 || noPrivacyFiles.lastProfileCalls != 0 {
		t.Fatalf("nil privacy album = %#v filesCalls=%d, want empty", album, noPrivacyFiles.lastProfileCalls)
	}
}

func TestPhotosGetUserPhotosProjectsStoryPeerFlags(t *testing.T) {
	ctx := context.Background()
	userStore := memory.NewUserStore()
	target, err := userStore.Create(ctx, domain.User{AccessHash: 22, Phone: "15550002102", FirstName: "StoryTarget"})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	viewer, err := userStore.Create(ctx, domain.User{AccessHash: 23, Phone: "15550002103", FirstName: "Viewer"})
	if err != nil {
		t.Fatalf("create viewer: %v", err)
	}
	storyStore := memory.NewStoryStore()
	if _, err := storyStore.UpsertStory(ctx, domain.UpsertStoryRequest{Story: domain.Story{
		Owner:      domain.Peer{Type: domain.PeerTypeUser, ID: target.ID},
		ID:         4,
		Date:       1700000000,
		ExpireDate: 1700003600,
		Public:     true,
	}}); err != nil {
		t.Fatalf("upsert story: %v", err)
	}
	files := &fakeFiles{profilePhotosTotal: 0}
	r := New(Config{}, Deps{
		Users:   appusers.NewService(userStore),
		Stories: appstories.NewService(storyStore),
		Files:   files,
		Privacy: &fakePhotoPrivacy{allow: true},
	}, zaptest.NewLogger(t), fixedClock{now: time.Unix(1700000100, 0)})
	reqCtx := WithUserID(ctx, viewer.ID)
	if ok, err := r.onStoriesTogglePeerStoriesHidden(reqCtx, &tg.StoriesTogglePeerStoriesHiddenRequest{
		Peer:   &tg.InputPeerUser{UserID: target.ID, AccessHash: target.AccessHash},
		Hidden: true,
	}); err != nil || !ok {
		t.Fatalf("hide target stories = %v, %v", ok, err)
	}

	got, err := r.onPhotosGetUserPhotos(reqCtx, &tg.PhotosGetUserPhotosRequest{
		UserID: &tg.InputUser{UserID: target.ID, AccessHash: target.AccessHash},
		Limit:  1,
	})
	if err != nil {
		t.Fatalf("get user photos: %v", err)
	}
	photos, ok := got.(*tg.PhotosPhotos)
	if !ok {
		t.Fatalf("get user photos = %T, want *tg.PhotosPhotos", got)
	}
	if len(photos.Users) != 1 {
		t.Fatalf("photos users = %d, want target user", len(photos.Users))
	}
	user, ok := photos.Users[0].(*tg.User)
	if !ok {
		t.Fatalf("photos user = %T, want *tg.User", photos.Users[0])
	}
	recent, ok := user.GetStoriesMaxID()
	maxID, hasMaxID := recent.GetMaxID()
	if !ok || !hasMaxID || maxID != 4 {
		t.Fatalf("photos user stories_max_id = %+v ok=%v hasMaxID=%v, want max_id 4", recent, ok, hasMaxID)
	}
	if !user.StoriesHidden {
		t.Fatalf("photos user stories_hidden = false, want true")
	}
}
