package rpc

import (
	"context"
	"strings"
	"testing"

	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"go.uber.org/zap/zaptest"

	appaccount "telesrv/internal/app/account"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

func newAccountAppearanceRouter(t *testing.T, files *fakeFiles) (*Router, *memory.PasswordStore, context.Context) {
	t.Helper()
	passwords := memory.NewPasswordStore()
	svc := appaccount.NewService(passwords, appaccount.WithAccountAppearance(passwords))
	r := New(Config{}, Deps{
		Account: svc,
		Files:   files,
	}, zaptest.NewLogger(t), clock.System)
	return r, passwords, WithUserID(context.Background(), 1002001)
}

func TestAccountRingtonesPersist(t *testing.T) {
	files := &fakeFiles{docs: map[int64]domain.Document{
		888: {ID: 888, AccessHash: 8, DCID: 2, MimeType: "audio/mpeg", Size: 10},
	}}
	r, _, ctx := newAccountAppearanceRouter(t, files)
	upReq := &tg.AccountUploadRingtoneRequest{FileName: "bell.mp3", MimeType: "audio/mpeg"}
	upReq.File = &tg.InputFile{ID: 51, Parts: 1, Name: "bell.mp3"}
	uploaded, err := r.onAccountUploadRingtone(ctx, upReq)
	if err != nil {
		t.Fatalf("uploadRingtone: %v", err)
	}
	doc, ok := uploaded.(*tg.Document)
	if !ok || doc.ID != 888 {
		t.Fatalf("uploadRingtone = %#v, want document 888", uploaded)
	}
	saved, err := r.onAccountSaveRingtone(ctx, &tg.AccountSaveRingtoneRequest{ID: &tg.InputDocument{ID: 888, AccessHash: 8}})
	if err != nil {
		t.Fatalf("saveRingtone: %v", err)
	}
	if _, ok := saved.(*tg.AccountSavedRingtone); !ok {
		t.Fatalf("saveRingtone mp3 = %T, want AccountSavedRingtone", saved)
	}
	list, err := r.onAccountGetSavedRingtones(ctx, 0)
	if err != nil {
		t.Fatalf("getSavedRingtones: %v", err)
	}
	got, ok := list.(*tg.AccountSavedRingtones)
	if !ok || len(got.Ringtones) != 1 || got.Hash == 0 {
		t.Fatalf("savedRingtones = %#v", list)
	}
	if listDoc, ok := got.Ringtones[0].(*tg.Document); !ok || listDoc.ID != 888 {
		t.Fatalf("saved ringtone = %#v, want document 888", got.Ringtones[0])
	}
	if cached, err := r.onAccountGetSavedRingtones(ctx, got.Hash); err != nil {
		t.Fatalf("cached getSavedRingtones: %v", err)
	} else if _, ok := cached.(*tg.AccountSavedRingtonesNotModified); !ok {
		t.Fatalf("cached savedRingtones = %T, want not modified", cached)
	}
	if _, err := r.onAccountSaveRingtone(ctx, &tg.AccountSaveRingtoneRequest{ID: &tg.InputDocument{ID: 888, AccessHash: 8}, Unsave: true}); err != nil {
		t.Fatalf("unsaveRingtone: %v", err)
	}
	list, err = r.onAccountGetSavedRingtones(ctx, 0)
	if err != nil {
		t.Fatalf("getSavedRingtones after unsave: %v", err)
	}
	if got, ok := list.(*tg.AccountSavedRingtones); !ok || len(got.Ringtones) != 0 {
		t.Fatalf("savedRingtones after unsave = %#v, want empty", list)
	}
	bad := &tg.AccountUploadRingtoneRequest{FileName: "x.txt", MimeType: "text/plain"}
	bad.File = &tg.InputFile{ID: 52, Parts: 1, Name: "x.txt"}
	if _, err := r.onAccountUploadRingtone(ctx, bad); !tgerr.Is(err, "RINGTONE_MIME_INVALID") {
		t.Fatalf("bad ringtone mime err = %v, want RINGTONE_MIME_INVALID", err)
	}
	if _, err := r.onAccountSaveRingtone(ctx, &tg.AccountSaveRingtoneRequest{ID: &tg.InputDocument{ID: 999, AccessHash: 1}}); err == nil || !strings.Contains(err.Error(), "RINGTONE_INVALID") {
		t.Fatalf("missing ringtone err = %v, want RINGTONE_INVALID", err)
	}
}

func TestAccountCustomWallPaperPersists(t *testing.T) {
	files := &fakeFiles{docs: map[int64]domain.Document{
		888: {ID: 888, AccessHash: 8, DCID: 2, MimeType: "image/jpeg", Size: 10},
	}}
	r, passwords, ctx := newAccountAppearanceRouter(t, files)
	req := &tg.AccountUploadWallPaperRequest{MimeType: "image/jpeg"}
	req.File = &tg.InputFile{ID: 61, Parts: 1, Name: "wall.jpg"}
	req.Settings.SetBackgroundColor(0x112233)
	req.Settings.SetEmoticon("🔥")
	uploaded, err := r.onAccountUploadWallPaper(ctx, req)
	if err != nil {
		t.Fatalf("uploadWallPaper: %v", err)
	}
	wall, ok := uploaded.(*tg.WallPaper)
	if !ok || wall.ID == 0 || wall.AccessHash == 0 || wall.Slug == "" || !wall.Creator {
		t.Fatalf("uploadWallPaper = %#v", uploaded)
	}
	if ok, err := r.onAccountSaveWallPaper(ctx, &tg.AccountSaveWallPaperRequest{Wallpaper: &tg.InputWallPaper{ID: wall.ID, AccessHash: wall.AccessHash}}); err != nil || !ok {
		t.Fatalf("saveWallPaper = %v,%v", ok, err)
	}
	if ok, err := r.onAccountInstallWallPaper(ctx, &tg.AccountInstallWallPaperRequest{Wallpaper: &tg.InputWallPaper{ID: wall.ID, AccessHash: wall.AccessHash}}); err != nil || !ok {
		t.Fatalf("installWallPaper = %v,%v", ok, err)
	}
	saved, err := passwords.ListSavedWallPapers(ctx, 1002001)
	if err != nil || len(saved) != 1 || !saved[0].Installed || saved[0].Ref.Kind != domain.WallPaperRefCustom {
		t.Fatalf("saved wallpapers = %+v err=%v", saved, err)
	}
	resolved, err := r.onAccountGetWallPaper(ctx, &tg.AccountGetWallPaperRequest{Wallpaper: &tg.InputWallPaperSlug{Slug: wall.Slug}})
	if err != nil {
		t.Fatalf("getWallPaper custom slug: %v", err)
	}
	if got, ok := resolved.(*tg.WallPaper); !ok || got.ID != wall.ID || got.Document == nil {
		t.Fatalf("custom getWallPaper = %#v", resolved)
	}
	list, err := r.onAccountGetWallPapers(ctx, 0)
	if err != nil {
		t.Fatalf("getWallPapers: %v", err)
	}
	wallpapers, ok := list.(*tg.AccountWallPapers)
	if !ok || wallpapers.Hash == 0 {
		t.Fatalf("getWallPapers = %#v", list)
	}
	foundCustom := false
	for _, item := range wallpapers.Wallpapers {
		if item, ok := item.(*tg.WallPaper); ok && item.ID == wall.ID {
			foundCustom = true
		}
	}
	if !foundCustom {
		t.Fatalf("custom wallpaper %d missing from getWallPapers", wall.ID)
	}
	if ok, err := r.onAccountResetWallPapers(ctx); err != nil || !ok {
		t.Fatalf("resetWallPapers = %v,%v", ok, err)
	}
	saved, err = passwords.ListSavedWallPapers(ctx, 1002001)
	if err != nil || len(saved) != 0 {
		t.Fatalf("saved wallpapers after reset = %+v err=%v", saved, err)
	}
	bad := &tg.AccountUploadWallPaperRequest{MimeType: "application/pdf"}
	bad.File = &tg.InputFile{ID: 62, Parts: 1, Name: "x.pdf"}
	if _, err := r.onAccountUploadWallPaper(ctx, bad); !tgerr.Is(err, "WALLPAPER_MIME_INVALID") {
		t.Fatalf("bad wallpaper mime err = %v, want WALLPAPER_MIME_INVALID", err)
	}
	if _, err := r.onAccountGetWallPaper(ctx, &tg.AccountGetWallPaperRequest{Wallpaper: &tg.InputWallPaperSlug{Slug: "missing"}}); !tgerr.Is(err, "WALLPAPER_INVALID") {
		t.Fatalf("missing wallpaper err = %v, want WALLPAPER_INVALID", err)
	}
}
