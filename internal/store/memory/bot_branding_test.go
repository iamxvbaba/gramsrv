package memory

import (
	"context"
	"testing"

	"telesrv/internal/branding"
	"telesrv/internal/domain"
)

func TestMemoryBotProfileDeepCopiesDescriptionDocument(t *testing.T) {
	ctx := context.Background()
	users := NewUserStore()
	bots := NewBotStore(users)
	bot, _, err := bots.CreateBotAccount(ctx, domain.User{
		AccessHash: 91, FirstName: "Doc Bot", Username: "doc_bot",
	}, domain.BotProfile{OwnerUserID: 1})
	if err != nil {
		t.Fatalf("create bot: %v", err)
	}
	document := &domain.Document{
		ID:            2,
		FileReference: []byte{6, 7},
		Attributes: []domain.DocumentAttribute{{
			Kind:       domain.DocAttrAudio,
			Waveform:   []byte{8, 9},
			MaskCoords: &domain.StickerMaskCoords{N: 1, X: 2, Y: 3, Zoom: 4},
			DisplayMetadata: &domain.VideoMessageDisplayMetadata{
				Events: []domain.VideoMessageTrackEvent{{Pts: 10}},
			},
		}},
		Thumbs: []domain.PhotoSize{{
			Kind: domain.PhotoSizeKindDefault, Bytes: []byte{11}, Sizes: []int{12}, BackgroundColors: []int{13},
		}},
	}
	if _, err := bots.UpdateBotInfo(ctx, bot.ID, domain.BotInfoUpdate{
		SetDescriptionDocument: true,
		DescriptionDocument:    document,
	}); err != nil {
		t.Fatalf("update bot info: %v", err)
	}
	document.FileReference[0] = 99
	document.Attributes[0].Waveform[0] = 99
	document.Attributes[0].MaskCoords.X = 99
	document.Attributes[0].DisplayMetadata.Events[0].Pts = 99
	document.Thumbs[0].Bytes[0] = 99
	document.Thumbs[0].Sizes[0] = 99
	document.Thumbs[0].BackgroundColors[0] = 99
	stored, found, err := bots.GetBot(ctx, bot.ID)
	if err != nil || !found || stored.DescriptionDocument == nil {
		t.Fatalf("get bot = %+v found=%v err=%v", stored, found, err)
	}
	got := stored.DescriptionDocument
	if got.FileReference[0] != 6 || got.Attributes[0].Waveform[0] != 8 ||
		got.Attributes[0].MaskCoords.X != 2 || got.Attributes[0].DisplayMetadata.Events[0].Pts != 10 ||
		got.Thumbs[0].Bytes[0] != 11 || got.Thumbs[0].Sizes[0] != 12 || got.Thumbs[0].BackgroundColors[0] != 13 {
		t.Fatalf("stored description document aliases caller memory: %+v", got)
	}
	// Mutating a returned profile must not change the stored profile either.
	got.FileReference[0] = 99
	again, found, err := bots.GetBot(ctx, bot.ID)
	if err != nil || !found || again.DescriptionDocument.FileReference[0] != 6 {
		t.Fatalf("second get bot = %+v found=%v err=%v", again, found, err)
	}
}

func TestBuiltInBotSeedsUseConfiguredProductName(t *testing.T) {
	previous := branding.Current()
	t.Cleanup(func() {
		if err := branding.Configure(previous); err != nil {
			t.Fatalf("restore branding: %v", err)
		}
	})
	cfg := previous
	cfg.ProductName = "Example Chat"
	if err := branding.Configure(cfg); err != nil {
		t.Fatalf("configure branding: %v", err)
	}

	ctx := context.Background()
	users := NewUserStore()
	bots := NewBotStore(users)
	for _, test := range []struct {
		id   int64
		want string
	}{
		{id: domain.ChatBotUserID, want: domain.ChatBotDescription()},
		{id: domain.StickersBotUserID, want: domain.StickersBotDescription()},
	} {
		user, found, err := users.ByID(ctx, test.id)
		if err != nil || !found || user.About != test.want {
			t.Fatalf("bot user %d = %+v found=%v err=%v, want about %q", test.id, user, found, err, test.want)
		}
		profile, found, err := bots.GetBot(ctx, test.id)
		if err != nil || !found || profile.Description != test.want {
			t.Fatalf("bot profile %d = %+v found=%v err=%v, want description %q", test.id, profile, found, err, test.want)
		}
	}
}
