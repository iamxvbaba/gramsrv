package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"go.uber.org/zap/zaptest"

	appchannels "telesrv/internal/app/channels"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

func TestUploadGetFileAccessValidation(t *testing.T) {
	ctx := context.Background()
	userStore := memory.NewUserStore()
	owner, err := userStore.Create(ctx, domain.User{AccessHash: 501, Phone: "15550002201", FirstName: "Owner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	viewer, err := userStore.Create(ctx, domain.User{AccessHash: 502, Phone: "15550002202", FirstName: "Viewer"})
	if err != nil {
		t.Fatalf("create viewer: %v", err)
	}
	files := &fakeFiles{
		docs: map[int64]domain.Document{42: {
			ID: 42, AccessHash: 420, FileReference: []byte("doc-ref"), DCID: 2, MimeType: "application/octet-stream",
		}},
		photos: map[int64]domain.Photo{91: {
			ID: 91, AccessHash: 910, FileReference: []byte("photo-ref"), DCID: 2,
		}},
		getFileFound: true,
		getFileChunk: domain.FileChunk{Bytes: []byte("media"), MimeType: "application/octet-stream"},
	}
	privacy := &fakePhotoPrivacy{allow: true}
	r := New(Config{DC: 2}, Deps{
		Users:   appusers.NewService(userStore),
		Files:   files,
		Privacy: privacy,
	}, zaptest.NewLogger(t), clock.System)
	reqCtx := WithUserID(ctx, viewer.ID)

	valid := []struct {
		name     string
		location tg.InputFileLocationClass
		wantKey  string
	}{
		{"document", &tg.InputDocumentFileLocation{ID: 42, AccessHash: 420, FileReference: []byte("doc-ref")}, "doc:42"},
		{"document without file reference (legacy clients)", &tg.InputDocumentFileLocation{ID: 42, AccessHash: 420}, "doc:42"},
		{"photo", &tg.InputPhotoFileLocation{ID: 91, ThumbSize: "m", AccessHash: 910, FileReference: []byte("photo-ref")}, "photo:91:m"},
		{"photo legacy with id", &tg.InputPhotoLegacyFileLocation{ID: 91, AccessHash: 910, LocalID: int('a'), FileReference: []byte("photo-ref")}, "photo:91:a"},
		{"legacy location with reference", &tg.InputFileLocation{VolumeID: -91, LocalID: int('a'), FileReference: []byte("photo-ref")}, "photo:91:a"},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			files.getFileRequest = domain.FileDownloadRequest{}
			res, err := r.onUploadGetFile(reqCtx, &tg.UploadGetFileRequest{Location: tc.location, Limit: 16})
			if err != nil {
				t.Fatalf("valid location rejected: %v", err)
			}
			if _, ok := res.(*tg.UploadFile); !ok || files.getFileRequest.LocationKey != tc.wantKey {
				t.Fatalf("res=%T key=%q want %q", res, files.getFileRequest.LocationKey, tc.wantKey)
			}
		})
	}

	denied := []struct {
		name     string
		location tg.InputFileLocationClass
	}{
		{"doc wrong access hash", &tg.InputDocumentFileLocation{ID: 42, AccessHash: 421, FileReference: []byte("doc-ref")}},
		{"doc zero access hash", &tg.InputDocumentFileLocation{ID: 42, AccessHash: 0}},
		{"doc wrong file reference", &tg.InputDocumentFileLocation{ID: 42, AccessHash: 420, FileReference: []byte("wrong")}},
		{"photo wrong access hash", &tg.InputPhotoFileLocation{ID: 91, ThumbSize: "m", AccessHash: 911, FileReference: []byte("photo-ref")}},
		{"photo zero access hash", &tg.InputPhotoFileLocation{ID: 91, ThumbSize: "m"}},
		{"photo wrong file reference", &tg.InputPhotoFileLocation{ID: 91, ThumbSize: "m", AccessHash: 910, FileReference: []byte("wrong")}},
		{"legacy location missing reference", &tg.InputFileLocation{VolumeID: -91, LocalID: int('a')}},
		{"legacy location wrong reference", &tg.InputFileLocation{VolumeID: -91, LocalID: int('a'), FileReference: []byte("wrong")}},
	}
	for _, tc := range denied {
		t.Run(tc.name, func(t *testing.T) {
			files.getFileRequest = domain.FileDownloadRequest{}
			if _, err := r.onUploadGetFile(reqCtx, &tg.UploadGetFileRequest{Location: tc.location, Limit: 16}); err == nil {
				t.Fatalf("denied location accepted")
			}
			if files.getFileRequest.LocationKey != "" {
				t.Fatalf("denied location reached Files store: %q", files.getFileRequest.LocationKey)
			}
		})
	}

	// InputPeerPhotoFileLocation for another user requires a valid peer access
	// hash, visible profile photo privacy, and membership in that album.
	peerPhoto := domain.Photo{ID: 95, AccessHash: 950, DCID: 2}
	files.putPhoto(peerPhoto)
	if _, _, err := files.SetCurrentProfilePhotoKind(ctx, domain.PeerTypeUser, owner.ID, domain.ProfilePhotoKindProfile, peerPhoto.ID, 1); err != nil {
		t.Fatalf("set owner photo: %v", err)
	}
	ownerPeer := &tg.InputPeerUser{UserID: owner.ID, AccessHash: owner.AccessHash}
	if _, err := r.onUploadGetFile(reqCtx, &tg.UploadGetFileRequest{
		Location: &tg.InputPeerPhotoFileLocation{Peer: ownerPeer, PhotoID: peerPhoto.ID}, Limit: 16,
	}); err != nil {
		t.Fatalf("allowed peer photo: %v", err)
	}
	badHashPeer := &tg.InputPeerUser{UserID: owner.ID, AccessHash: owner.AccessHash + 1}
	if _, err := r.onUploadGetFile(reqCtx, &tg.UploadGetFileRequest{
		Location: &tg.InputPeerPhotoFileLocation{Peer: badHashPeer, PhotoID: peerPhoto.ID}, Limit: 16,
	}); err == nil {
		t.Fatal("peer photo with wrong access hash accepted")
	}
	privacy.allow = false
	files.getFileRequest = domain.FileDownloadRequest{}
	if _, err := r.onUploadGetFile(reqCtx, &tg.UploadGetFileRequest{
		Location: &tg.InputPeerPhotoFileLocation{Peer: ownerPeer, PhotoID: peerPhoto.ID}, Limit: 16,
	}); err == nil || files.getFileRequest.LocationKey != "" {
		t.Fatalf("private peer photo accepted: key=%q err=%v", files.getFileRequest.LocationKey, err)
	}
	privacy.allow = true

	// Private channel avatars enforce membership and the channel access hash.
	channels := appchannels.NewService(memory.NewChannelStore())
	created, err := channels.CreateMegagroupFromCreateChat(ctx, owner.ID, domain.CreateChannelRequest{
		Title: "Private media", MemberUserIDs: []int64{viewer.ID}, Date: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := channels.SetPhoto(ctx, owner.ID, created.Channel.ID, &domain.Photo{ID: peerPhoto.ID, DCID: 2}, 11); err != nil {
		t.Fatal(err)
	}
	channelRouter := New(Config{DC: 2}, Deps{Channels: channels, Files: files, Users: appusers.NewService(userStore), Privacy: privacy}, zaptest.NewLogger(t), clock.System)
	memberPeer := &tg.InputPeerChannel{ChannelID: created.Channel.ID, AccessHash: created.Channel.AccessHash}
	if _, err := channelRouter.onUploadGetFile(reqCtx, &tg.UploadGetFileRequest{
		Location: &tg.InputPeerPhotoFileLocation{Peer: memberPeer, PhotoID: peerPhoto.ID}, Limit: 16,
	}); err != nil {
		t.Fatalf("member channel photo: %v", err)
	}
	stranger, err := userStore.Create(ctx, domain.User{AccessHash: 503, Phone: "15550002203", FirstName: "Stranger"})
	if err != nil {
		t.Fatal(err)
	}
	files.getFileRequest = domain.FileDownloadRequest{}
	if _, err := channelRouter.onUploadGetFile(WithUserID(ctx, stranger.ID), &tg.UploadGetFileRequest{
		Location: &tg.InputPeerPhotoFileLocation{Peer: memberPeer, PhotoID: peerPhoto.ID}, Limit: 16,
	}); err == nil || files.getFileRequest.LocationKey != "" {
		t.Fatalf("non-member private channel photo accepted: key=%q err=%v", files.getFileRequest.LocationKey, err)
	}
}

func TestUpdateProfilePhotoRequiresOwnershipAndAccessHash(t *testing.T) {
	ctx := context.Background()
	userStore := memory.NewUserStore()
	owner, err := userStore.Create(ctx, domain.User{AccessHash: 601, Phone: "15550002301", FirstName: "Owner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	other, err := userStore.Create(ctx, domain.User{AccessHash: 602, Phone: "15550002302", FirstName: "Other"})
	if err != nil {
		t.Fatalf("create other: %v", err)
	}
	files := &fakeFiles{photos: map[int64]domain.Photo{}}
	ownPhoto := files.putPhoto(domain.Photo{ID: 100, AccessHash: 1000, DCID: 2, Sizes: fakeAvatarStaticSizes()})
	otherPhoto := files.putPhoto(domain.Photo{ID: 200, AccessHash: 2000, DCID: 2, Sizes: fakeAvatarStaticSizes()})
	if _, _, err := files.SetCurrentProfilePhotoKind(ctx, domain.PeerTypeUser, owner.ID, domain.ProfilePhotoKindProfile, ownPhoto.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := files.SetCurrentProfilePhotoKind(ctx, domain.PeerTypeUser, other.ID, domain.ProfilePhotoKindProfile, otherPhoto.ID, 1); err != nil {
		t.Fatal(err)
	}
	r := New(Config{DC: 2}, Deps{
		Users: appusers.NewService(userStore),
		Files: files,
	}, zaptest.NewLogger(t), clock.System)
	reqCtx := WithUserID(ctx, owner.ID)

	// Selecting one's own existing history photo with the right access hash works.
	if _, err := r.onPhotosUpdateProfilePhoto(reqCtx, &tg.PhotosUpdateProfilePhotoRequest{
		ID: &tg.InputPhoto{ID: ownPhoto.ID, AccessHash: ownPhoto.AccessHash, FileReference: ownPhoto.FileReference},
	}); err != nil {
		t.Fatalf("own photo update: %v", err)
	}
	// Wrong access hash is rejected.
	if _, err := r.onPhotosUpdateProfilePhoto(reqCtx, &tg.PhotosUpdateProfilePhotoRequest{
		ID: &tg.InputPhoto{ID: ownPhoto.ID, AccessHash: ownPhoto.AccessHash + 1},
	}); err == nil {
		t.Fatal("wrong access hash accepted")
	}
	// Another account's photo id cannot be bound, even with its real access hash.
	if _, err := r.onPhotosUpdateProfilePhoto(reqCtx, &tg.PhotosUpdateProfilePhotoRequest{
		ID: &tg.InputPhoto{ID: otherPhoto.ID, AccessHash: otherPhoto.AccessHash},
	}); err == nil {
		t.Fatal("another user's photo was bound as own avatar")
	}
	// A zero access hash is rejected.
	if _, err := r.onPhotosUpdateProfilePhoto(reqCtx, &tg.PhotosUpdateProfilePhotoRequest{
		ID: &tg.InputPhoto{ID: ownPhoto.ID},
	}); err == nil {
		t.Fatal("zero access hash accepted")
	}
	// The owner's current photo was not replaced by any rejected attempt.
	cur, found, err := files.CurrentProfilePhotoKind(ctx, domain.PeerTypeUser, owner.ID, domain.ProfilePhotoKindProfile)
	if err != nil || !found || cur.ID != ownPhoto.ID {
		t.Fatalf("current photo = %+v found=%v err=%v, want own photo", cur, found, err)
	}
}
