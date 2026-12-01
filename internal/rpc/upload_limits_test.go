package rpc

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"go.uber.org/zap/zaptest"

	appfiles "telesrv/internal/app/files"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

// newUploadLimitRouter wires the real users service over an in-memory store, so the
// dual-tier Premium decision goes through the same base-user cache path as production.
func newUploadLimitRouter(t *testing.T) (*Router, *memory.UserStore, *fakeFiles) {
	t.Helper()
	users := memory.NewUserStore()
	files := &fakeFiles{}
	r := New(Config{}, Deps{Users: appusers.NewService(users), Files: files}, zaptest.NewLogger(t), clock.System)
	return r, users, files
}

func uploadLimitUser(t *testing.T, ctx context.Context, users *memory.UserStore, premium bool, phone string) int64 {
	t.Helper()
	user, err := users.Create(ctx, domain.User{AccessHash: 101, Phone: phone, FirstName: "Tier"})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	if premium {
		if _, err := users.SetPremiumUntil(ctx, user.ID, int(time.Now().Add(time.Hour).Unix())); err != nil {
			t.Fatalf("set premium: %v", err)
		}
	}
	return user.ID
}

// The tiers are part counts, exactly as advertised to clients: 4000 × 512 KiB is the
// familiar "2 GB" cap and 8000 × 512 KiB the "4 GB" one. Neither is an exact power of
// two, so pin the byte totals rather than comparing against 2<<30 / 4<<30.
func TestUploadPartTiersMatchAdvertisedGigabytes(t *testing.T) {
	partBytes := int64(appfiles.MaxUploadPartBytes)
	for _, tc := range []struct {
		name  string
		parts int
		want  int64
	}{
		{"default_2gb", domain.UploadMaxFilePartsDefault, 2_097_152_000},
		{"premium_4gb", domain.UploadMaxFilePartsPremium, 4_194_304_000},
	} {
		if got := int64(tc.parts) * partBytes; got != tc.want {
			t.Fatalf("%s = %d parts × %d B = %d B, want %d B", tc.name, tc.parts, partBytes, got, tc.want)
		}
	}
	if domain.UploadMaxFilePartsDefault >= domain.UploadMaxFilePartsPremium {
		t.Fatalf("default tier %d must stay below premium tier %d", domain.UploadMaxFilePartsDefault, domain.UploadMaxFilePartsPremium)
	}
	// The staging cap must accept the largest advertised tier, otherwise Premium
	// uploads would fail on the part-count boundary.
	if appfiles.MaxUploadParts != domain.UploadMaxFilePartsPremium {
		t.Fatalf("MaxUploadParts = %d, want premium tier %d", appfiles.MaxUploadParts, domain.UploadMaxFilePartsPremium)
	}
}

func TestCheckUploadPartsLimitTiers(t *testing.T) {
	r, users, _ := newUploadLimitRouter(t)
	ctx := context.Background()
	for i, tc := range []struct {
		name    string
		premium bool
		parts   int
		wantErr bool
	}{
		{"non_premium_at_limit", false, domain.UploadMaxFilePartsDefault, false},
		{"non_premium_over_limit", false, domain.UploadMaxFilePartsDefault + 1, true},
		{"premium_below_limit", true, domain.UploadMaxFilePartsDefault + 1, false},
		{"premium_at_limit", true, domain.UploadMaxFilePartsPremium, false},
		{"premium_over_limit", true, domain.UploadMaxFilePartsPremium + 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userID := uploadLimitUser(t, ctx, users, tc.premium, fmt.Sprintf("+7900000%04d", i))
			err := r.checkUploadPartsLimit(ctx, userID, domain.UploadedFileRef{OwnerUserID: userID, FileID: 41, Parts: tc.parts})
			if got := tgerr.Is(err, "FILE_PARTS_INVALID"); got != tc.wantErr {
				t.Fatalf("parts=%d premium=%v err=%v, want FILE_PARTS_INVALID=%v", tc.parts, tc.premium, err, tc.wantErr)
			}
		})
	}
}

// Every uploaded photo/document materializes through resolveInputMedia, so one check
// there covers messages, albums, messages.uploadMedia, stories and the other media
// senders. Rejected uploads must not reach the files service at all.
func TestResolveInputMediaEnforcesUploadPartTier(t *testing.T) {
	r, users, files := newUploadLimitRouter(t)
	ctx := context.Background()
	nonPremium := uploadLimitUser(t, ctx, users, false, "+79000001001")
	premium := uploadLimitUser(t, ctx, users, true, "+79000001002")

	uploadedDocument := func(parts int) tg.InputMediaClass {
		return &tg.InputMediaUploadedDocument{File: &tg.InputFileBig{ID: 77, Parts: parts}, MimeType: "application/octet-stream"}
	}
	uploadedPhoto := func(parts int) tg.InputMediaClass {
		return &tg.InputMediaUploadedPhoto{File: &tg.InputFile{ID: 78, Parts: parts}}
	}

	for _, tc := range []struct {
		name    string
		userID  int64
		input   tg.InputMediaClass
		wantErr bool
	}{
		{"non_premium_document_over", nonPremium, uploadedDocument(domain.UploadMaxFilePartsDefault + 1), true},
		{"non_premium_photo_over", nonPremium, uploadedPhoto(domain.UploadMaxFilePartsDefault + 1), true},
		{"premium_document_over", premium, uploadedDocument(domain.UploadMaxFilePartsPremium + 1), true},
		{"non_premium_document_at", nonPremium, uploadedDocument(domain.UploadMaxFilePartsDefault), false},
		{"premium_document_at", premium, uploadedDocument(domain.UploadMaxFilePartsPremium), false},
		{"premium_photo_at", premium, uploadedPhoto(domain.UploadMaxFilePartsPremium), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := files.createUploadCalls
			media, err := r.resolveInputMedia(ctx, tc.userID, tc.input)
			if tc.wantErr {
				if !tgerr.Is(err, "FILE_PARTS_INVALID") {
					t.Fatalf("resolveInputMedia err = %v, want FILE_PARTS_INVALID", err)
				}
				if media != nil {
					t.Fatalf("rejected upload returned %#v", media)
				}
				if files.createUploadCalls != before {
					t.Fatal("an upload above the account tier was materialized")
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveInputMedia: %v", err)
			}
			if media == nil {
				t.Fatal("resolveInputMedia returned nil media")
			}
		})
	}
}

// account.uploadTheme and photos.uploadProfilePhoto materialize uploads without going
// through resolveInputMedia, so each needs its own tier check. Without it a non-Premium
// account could still create an above-cap theme document or avatar.
func TestAccountUploadThemeEnforcesUploadPartTier(t *testing.T) {
	r, users, files := newUploadLimitRouter(t)
	ctx := context.Background()
	nonPremium := uploadLimitUser(t, ctx, users, false, "+79000002001")
	premium := uploadLimitUser(t, ctx, users, true, "+79000002002")

	theme := func(parts int) *tg.AccountUploadThemeRequest {
		req := &tg.AccountUploadThemeRequest{FileName: "theme.attheme", MimeType: "application/x-tgtheme-android"}
		req.File = &tg.InputFileBig{ID: 55, Parts: parts}
		return req
	}
	for _, tc := range []struct {
		name    string
		userID  int64
		parts   int
		wantErr bool
	}{
		{"non_premium_at_limit", nonPremium, domain.UploadMaxFilePartsDefault, false},
		{"non_premium_over_limit", nonPremium, domain.UploadMaxFilePartsDefault + 1, true},
		{"premium_over_limit", premium, domain.UploadMaxFilePartsPremium + 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := files.createUploadCalls
			_, err := r.onAccountUploadTheme(WithUserID(ctx, tc.userID), theme(tc.parts))
			if tc.wantErr {
				if !tgerr.Is(err, "FILE_PARTS_INVALID") {
					t.Fatalf("uploadTheme err = %v, want FILE_PARTS_INVALID", err)
				}
				if files.createUploadCalls != before {
					t.Fatal("a theme above the account tier was materialized")
				}
				return
			}
			if err != nil {
				t.Fatalf("uploadTheme: %v", err)
			}
			if files.createUploadCalls != before+1 {
				t.Fatal("an upload within the account tier was not materialized")
			}
		})
	}
}

func TestProfilePhotoUploadEnforcesUploadPartTier(t *testing.T) {
	r, users, _ := newUploadLimitRouter(t)
	ctx := context.Background()
	nonPremium := uploadLimitUser(t, ctx, users, false, "+79000003001")
	premium := uploadLimitUser(t, ctx, users, true, "+79000003002")

	for _, tc := range []struct {
		name    string
		userID  int64
		upload  profilePhotoUpload
		wantErr bool
	}{
		{"non_premium_static_over", nonPremium,
			profilePhotoUpload{file: &tg.InputFileBig{ID: 61, Parts: domain.UploadMaxFilePartsDefault + 1}, hasFile: true}, true},
		{"non_premium_static_at", nonPremium,
			profilePhotoUpload{file: &tg.InputFileBig{ID: 62, Parts: domain.UploadMaxFilePartsDefault}, hasFile: true}, false},
		{"premium_video_at", premium,
			profilePhotoUpload{video: &tg.InputFileBig{ID: 63, Parts: domain.UploadMaxFilePartsPremium}, hasVideo: true}, false},
		{"premium_video_over", premium,
			profilePhotoUpload{video: &tg.InputFileBig{ID: 64, Parts: domain.UploadMaxFilePartsPremium + 1}, hasVideo: true}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			photo, err := r.createProfilePhoto(ctx, tc.userID, tc.upload)
			if tc.wantErr {
				if !tgerr.Is(err, "FILE_PARTS_INVALID") {
					t.Fatalf("createProfilePhoto err = %v, want FILE_PARTS_INVALID", err)
				}
				if photo.ID != 0 {
					t.Fatalf("rejected avatar returned photo %+v", photo)
				}
				return
			}
			if err != nil {
				t.Fatalf("createProfilePhoto: %v", err)
			}
			if photo.ID == 0 {
				t.Fatal("createProfilePhoto returned no photo")
			}
		})
	}
}
