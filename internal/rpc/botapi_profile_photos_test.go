package rpc

import (
	"context"
	"strings"
	"testing"

	"go.uber.org/zap/zaptest"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

func TestBotAPIGetUserProfilePhotosUsesProfileAlbum(t *testing.T) {
	ctx := context.Background()
	userStore := memory.NewUserStore()
	target, err := userStore.Create(ctx, domain.User{AccessHash: 31, Phone: "15550003101", FirstName: "Target"})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	files := &fakeFiles{
		profilePhotos:      []domain.Photo{{ID: 9100000000000000401, AccessHash: 9, DCID: 2, Sizes: []domain.PhotoSize{{Kind: domain.PhotoSizeKindDefault, Type: "m", W: 100, H: 100, Size: 10}}}},
		profilePhotosTotal: 1,
	}
	r := New(Config{}, Deps{
		Users:   appusers.NewService(userStore),
		Files:   files,
		Privacy: &fakePhotoPrivacy{allow: true},
	}, zaptest.NewLogger(t), fixedClock{})

	photos, total, err := r.BotAPIGetUserProfilePhotos(ctx, 1001, target.ID, 2, 5)
	if err != nil {
		t.Fatalf("get bot profile photos: %v", err)
	}
	if total != 1 || len(photos) != 1 || photos[0].ID != 9100000000000000401 {
		t.Fatalf("photos=%+v total=%d, want one target photo", photos, total)
	}
	if files.lastProfileCalls != 1 || files.lastProfileOffset != 2 || files.lastProfileLimit != 5 || files.lastProfileMaxID != 0 {
		t.Fatalf("profile args calls=%d offset=%d limit=%d max=%d, want 1/2/5/0", files.lastProfileCalls, files.lastProfileOffset, files.lastProfileLimit, files.lastProfileMaxID)
	}

	if _, _, err := r.BotAPIGetUserProfilePhotos(ctx, 1001, 999999, 0, 10); err == nil || !strings.Contains(err.Error(), "USER_ID_INVALID") {
		t.Fatalf("missing user err = %v, want USER_ID_INVALID", err)
	}
	if _, _, err := r.BotAPIGetUserProfilePhotos(ctx, 1001, target.ID, -1, 10); err == nil || !strings.Contains(err.Error(), "OFFSET_INVALID") {
		t.Fatalf("negative offset err = %v, want OFFSET_INVALID", err)
	}
}

func TestBotAPIGetUserProfilePhotosEnforcesProfilePhotoPrivacy(t *testing.T) {
	ctx := context.Background()
	userStore := memory.NewUserStore()
	target, err := userStore.Create(ctx, domain.User{AccessHash: 33, Phone: "15550003103", FirstName: "Private"})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	files := &fakeFiles{
		profilePhotos:      []domain.Photo{{ID: 9100000000000000402, AccessHash: 10, DCID: 2}},
		profilePhotosTotal: 1,
	}
	privacy := &fakePhotoPrivacy{allow: false}
	r := New(Config{}, Deps{
		Users:   appusers.NewService(userStore),
		Files:   files,
		Privacy: privacy,
	}, zaptest.NewLogger(t), fixedClock{})
	photos, total, err := r.BotAPIGetUserProfilePhotos(ctx, 1001, target.ID, 0, 10)
	if err != nil || len(photos) != 0 || total != 0 {
		t.Fatalf("hidden profile photos=%+v total=%d err=%v, want empty", photos, total, err)
	}
	if privacy.calls != 1 {
		t.Fatalf("privacy checks = %d, want 1", privacy.calls)
	}
	if files.lastProfileCalls != 0 {
		t.Fatalf("hidden profile hit files %d times, want 0", files.lastProfileCalls)
	}

	// Missing privacy wiring must fail closed rather than expose the album.
	rNoPrivacy := New(Config{}, Deps{
		Users: appusers.NewService(userStore),
		Files: files,
	}, zaptest.NewLogger(t), fixedClock{})
	photos, total, err = rNoPrivacy.BotAPIGetUserProfilePhotos(ctx, 1001, target.ID, 0, 10)
	if err != nil || len(photos) != 0 || total != 0 {
		t.Fatalf("missing privacy photos=%+v total=%d err=%v, want empty", photos, total, err)
	}
	if files.lastProfileCalls != 0 {
		t.Fatalf("missing privacy hit files %d times, want 0", files.lastProfileCalls)
	}
}

func TestBotAPIGetUserProfilePhotosDeletedUserIsEmpty(t *testing.T) {
	ctx := context.Background()
	userStore := memory.NewUserStore()
	target, err := userStore.Create(ctx, domain.User{AccessHash: 32, Phone: "15550003102", FirstName: "Deleted", Deleted: true})
	if err != nil {
		t.Fatalf("create deleted target: %v", err)
	}
	files := &fakeFiles{profilePhotos: []domain.Photo{{ID: 1}}, profilePhotosTotal: 1}
	r := New(Config{}, Deps{
		Users: appusers.NewService(userStore),
		Files: files,
	}, zaptest.NewLogger(t), fixedClock{})
	photos, total, err := r.BotAPIGetUserProfilePhotos(ctx, 1001, target.ID, 0, 10)
	if err != nil || len(photos) != 0 || total != 0 {
		t.Fatalf("deleted target photos=%+v total=%d err=%v, want empty", photos, total, err)
	}
	if files.lastProfileCalls != 0 {
		t.Fatalf("deleted target hit files %d times, want 0", files.lastProfileCalls)
	}
}
