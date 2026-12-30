package bots

import (
	"testing"

	"telesrv/internal/domain"
)

func TestCloneBotProfileDeepCopiesDescriptionDocument(t *testing.T) {
	profile := domain.BotProfile{
		DescriptionPhoto: &domain.Photo{
			ID:            1,
			FileReference: []byte{1, 2},
			Sizes: []domain.PhotoSize{{
				Kind: domain.PhotoSizeKindDefault, Bytes: []byte{3}, Sizes: []int{4}, BackgroundColors: []int{5},
			}},
		},
		DescriptionDocument: &domain.Document{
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
		},
	}
	cloned := cloneBotProfile(profile)
	cloned.DescriptionPhoto.FileReference[0] = 99
	cloned.DescriptionPhoto.Sizes[0].Bytes[0] = 99
	cloned.DescriptionPhoto.Sizes[0].Sizes[0] = 99
	cloned.DescriptionPhoto.Sizes[0].BackgroundColors[0] = 99
	cloned.DescriptionDocument.FileReference[0] = 99
	cloned.DescriptionDocument.Attributes[0].Waveform[0] = 99
	cloned.DescriptionDocument.Attributes[0].MaskCoords.X = 99
	cloned.DescriptionDocument.Attributes[0].DisplayMetadata.Events[0].Pts = 99
	cloned.DescriptionDocument.Thumbs[0].Bytes[0] = 99
	cloned.DescriptionDocument.Thumbs[0].Sizes[0] = 99
	cloned.DescriptionDocument.Thumbs[0].BackgroundColors[0] = 99

	if profile.DescriptionPhoto.FileReference[0] != 1 ||
		profile.DescriptionPhoto.Sizes[0].Bytes[0] != 3 ||
		profile.DescriptionPhoto.Sizes[0].Sizes[0] != 4 ||
		profile.DescriptionPhoto.Sizes[0].BackgroundColors[0] != 5 ||
		profile.DescriptionDocument.FileReference[0] != 6 ||
		profile.DescriptionDocument.Attributes[0].Waveform[0] != 8 ||
		profile.DescriptionDocument.Attributes[0].MaskCoords.X != 2 ||
		profile.DescriptionDocument.Attributes[0].DisplayMetadata.Events[0].Pts != 10 ||
		profile.DescriptionDocument.Thumbs[0].Bytes[0] != 11 ||
		profile.DescriptionDocument.Thumbs[0].Sizes[0] != 12 ||
		profile.DescriptionDocument.Thumbs[0].BackgroundColors[0] != 13 {
		t.Fatalf("clone aliases nested description media: %+v", profile)
	}
}
