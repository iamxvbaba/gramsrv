package domain

import "errors"

// ErrWallPaperInvalid is returned when a wallpaper reference/settings payload
// cannot be stored.
var ErrWallPaperInvalid = errors.New("wallpaper invalid")

// MaxSavedRingtones bounds the per-account saved notification sound list.
const MaxSavedRingtones = 100

// MaxSavedWallPapers bounds the per-account saved/installed wallpaper list.
const MaxSavedWallPapers = 100

// MaxCustomWallPapersPerCreator bounds uploaded wallpapers per account.
const MaxCustomWallPapersPerCreator = 100

// AccountWallPaperRef identifies a wallpaper saved or installed on an account.
// Kind is one of custom (uploaded by a user), catalog (built-in catalog entry),
// or nofile (a gradient/pattern wallpaper without a document).
type AccountWallPaperRef struct {
	Kind       string `json:"kind"`
	ID         int64  `json:"id,omitempty"`
	AccessHash int64  `json:"access_hash,omitempty"`
	Slug       string `json:"slug,omitempty"`
}

const (
	WallPaperRefCustom  = "custom"
	WallPaperRefCatalog = "catalog"
	WallPaperRefNoFile  = "nofile"
)

// AccountWallPaperSettings is the protocol-neutral wallPaperSettings value.
// Pointer fields preserve TL optional-field presence (zero is a valid color).
type AccountWallPaperSettings struct {
	Blur                  bool   `json:"blur,omitempty"`
	Motion                bool   `json:"motion,omitempty"`
	BackgroundColor       *int   `json:"background_color,omitempty"`
	SecondBackgroundColor *int   `json:"second_background_color,omitempty"`
	ThirdBackgroundColor  *int   `json:"third_background_color,omitempty"`
	FourthBackgroundColor *int   `json:"fourth_background_color,omitempty"`
	Intensity             *int   `json:"intensity,omitempty"`
	Rotation              *int   `json:"rotation,omitempty"`
	Emoticon              string `json:"emoticon,omitempty"`
}

// SavedWallPaper is one account wallpaper entry with its current settings and
// whether it is the installed cloud wallpaper.
type SavedWallPaper struct {
	Ref       AccountWallPaperRef      `json:"ref"`
	Settings  AccountWallPaperSettings `json:"settings"`
	Installed bool                     `json:"installed,omitempty"`
	Order     int                      `json:"order,omitempty"`
}

// CustomWallPaper is a wallpaper uploaded by a user (account.uploadWallPaper).
type CustomWallPaper struct {
	ID            int64                    `json:"id"`
	AccessHash    int64                    `json:"access_hash"`
	Slug          string                   `json:"slug"`
	CreatorUserID int64                    `json:"creator_user_id"`
	DocumentID    int64                    `json:"document_id"`
	ForChat       bool                     `json:"for_chat,omitempty"`
	Settings      AccountWallPaperSettings `json:"settings"`
	CreatedAt     int                      `json:"created_at,omitempty"`
}

// Ref returns the descriptor used to reference this custom wallpaper.
func (w CustomWallPaper) Ref() AccountWallPaperRef {
	return AccountWallPaperRef{Kind: WallPaperRefCustom, ID: w.ID, AccessHash: w.AccessHash, Slug: w.Slug}
}

// SameAccountWallPaper reports whether two refs identify the same wallpaper.
// A nofile/ID-only match is allowed for unsave requests that omit access hashes.
func SameAccountWallPaper(a, b AccountWallPaperRef) bool {
	if a.Kind == b.Kind && a.ID != 0 && a.ID == b.ID {
		if a.Kind == WallPaperRefCustom && a.AccessHash != 0 && b.AccessHash != 0 && a.AccessHash != b.AccessHash {
			return false
		}
		return true
	}
	if a.Slug != "" && b.Slug != "" && a.Slug == b.Slug {
		return true
	}
	// inputWallPaperNoFile carries only an ID and may unsave a catalog or
	// custom wallpaper previously stored with a richer descriptor.
	if (a.Kind == WallPaperRefNoFile || b.Kind == WallPaperRefNoFile) && a.ID != 0 && a.ID == b.ID {
		return true
	}
	return false
}
