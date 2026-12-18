package memory

import (
	"context"
	"errors"
	"testing"

	"telesrv/internal/domain"
)

func TestPasswordStoreMutateAccountSettingsPreservesIndependentFields(t *testing.T) {
	ctx := context.Background()
	store := NewPasswordStore()
	const userID = int64(77)
	out, changed, err := store.MutateAccountSettings(ctx, userID, func(current domain.AccountSettings) (domain.AccountSettings, bool, error) {
		if current.AccountTTLDays != domain.DefaultAccountTTLDays || current.AuthorizationTTLDays != 180 {
			t.Fatalf("initial defaults = %+v", current)
		}
		current.SensitiveContentEnabled = true
		current.AuthorizationTTLDays = 45
		current.AutoDownload.Low = domain.AutoDownloadPreset{PhotoSizeMax: 12345}
		return current, true, nil
	})
	if err != nil || !changed || !out.SensitiveContentEnabled || out.AuthorizationTTLDays != 45 {
		t.Fatalf("first mutation = %+v changed=%v err=%v", out, changed, err)
	}
	out, changed, err = store.MutateAccountSettings(ctx, userID, func(current domain.AccountSettings) (domain.AccountSettings, bool, error) {
		if !current.SensitiveContentEnabled || current.AuthorizationTTLDays != 45 || current.AutoDownload.Low.PhotoSizeMax != 12345 {
			t.Fatalf("second mutation lost fields: %+v", current)
		}
		current.AutoSave.Users = domain.AutoSaveSettings{Photos: true, VideoMaxSize: 2048}
		current.ContactSignUpSilent = true
		return current, true, nil
	})
	if err != nil || !changed || !out.AutoSave.Users.Photos || out.AutoSave.Users.VideoMaxSize != 2048 || !out.ContactSignUpSilent {
		t.Fatalf("second mutation = %+v changed=%v err=%v", out, changed, err)
	}
	if _, changed, err := store.MutateAccountSettings(ctx, userID, func(current domain.AccountSettings) (domain.AccountSettings, bool, error) {
		return current, false, nil
	}); err != nil || changed {
		t.Fatalf("no-op mutation changed=%v err=%v, want false,nil", changed, err)
	}
	got, found, err := store.GetAccountSettings(ctx, userID)
	if err != nil || !found || !got.SensitiveContentEnabled || got.AuthorizationTTLDays != 45 || !got.AutoSave.Users.Photos || !got.ContactSignUpSilent {
		t.Fatalf("stored settings = %+v found=%v err=%v", got, found, err)
	}
}

func TestStoryStoreAlbumMutationsRejectAndHideExpiredStories(t *testing.T) {
	ctx := context.Background()
	store := NewStoryStore()
	owner := domain.Peer{Type: domain.PeerTypeUser, ID: 1001}
	photo1 := &domain.Photo{ID: 901, AccessHash: 9, DCID: 2, Sizes: []domain.PhotoSize{{Kind: domain.PhotoSizeKindDefault, Type: "m", W: 100, H: 100, Size: 10}}}
	photo2 := &domain.Photo{ID: 902, AccessHash: 9, DCID: 2, Sizes: []domain.PhotoSize{{Kind: domain.PhotoSizeKindDefault, Type: "m", W: 100, H: 100, Size: 10}}}
	for _, story := range []domain.Story{
		{Owner: owner, ID: 1, Date: 1_700_000_000, ExpireDate: 1_800_000_000, Public: true, Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto, Photo: photo1}},
		{Owner: owner, ID: 2, Date: 1_700_000_001, ExpireDate: 1_700_000_100, Public: true, Media: &domain.MessageMedia{Kind: domain.MessageMediaKindPhoto, Photo: photo2}},
	} {
		if _, err := store.UpsertStory(ctx, domain.UpsertStoryRequest{Story: story}); err != nil {
			t.Fatalf("upsert story %d: %v", story.ID, err)
		}
	}
	if _, err := store.CreateStoryAlbum(ctx, domain.StoryAlbumCreateRequest{
		Owner: owner, Title: "Expired", Stories: []int{2}, Now: 1_700_000_200,
	}); !errors.Is(err, domain.ErrStoryNotFound) {
		t.Fatalf("create album with expired story err = %v, want ErrStoryNotFound", err)
	}
	album, err := store.CreateStoryAlbum(ctx, domain.StoryAlbumCreateRequest{
		Owner: owner, Title: "Mixed", Stories: []int{1, 2}, Now: 1_700_000_000,
	})
	if err != nil || len(album.StoryIDs) != 2 {
		t.Fatalf("create mixed album = %+v err=%v", album, err)
	}
	updated, err := store.UpdateStoryAlbum(ctx, domain.StoryAlbumUpdateRequest{
		Owner: owner, ID: album.ID, UpdateTitle: true, Title: "Later", Now: 1_700_000_200,
	})
	if err != nil {
		t.Fatalf("update album after expiry: %v", err)
	}
	if len(updated.StoryIDs) != 1 || updated.StoryIDs[0] != 1 || updated.IconPhoto == nil || updated.IconPhoto.ID != photo1.ID {
		t.Fatalf("updated album after expiry = %+v, want only active story 1 and icon %d", updated, photo1.ID)
	}
	if _, err := store.UpdateStoryAlbum(ctx, domain.StoryAlbumUpdateRequest{
		Owner: owner, ID: album.ID, AddStories: []int{2}, Now: 1_700_000_200,
	}); !errors.Is(err, domain.ErrStoryNotFound) {
		t.Fatalf("add expired story err = %v, want ErrStoryNotFound", err)
	}
}
