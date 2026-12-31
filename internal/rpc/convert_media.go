package rpc

import (
	"strings"

	"github.com/iamxvbaba/td/tg"

	"telesrv/internal/domain"
)

const mimeApplicationXTGSticker = "application/x-tgsticker"

// tgAnimatedStickerTGSFileName is the canonical Telegram filename carried by every
// TGS animated-sticker document on the wire (gift stickers included). Telegram Web
// (webK) uses it as a hard classifier for Lottie stickers, native clients ignore it.
const tgAnimatedStickerTGSFileName = "AnimatedSticker.tgs"

// This file centralizes the conversion of domain media value objects → tg.*;
// tg.* appears only in the rpc layer. Shared by reaction / sticker resource RPCs
// and message media.

// tgMessageMedia converts a message media snapshot into tg.MessageMediaClass; an empty payload falls back to MessageMediaEmpty.
func tgMessageMedia(m *domain.MessageMedia) tg.MessageMediaClass {
	if m.IsZero() {
		return &tg.MessageMediaEmpty{}
	}
	switch m.Kind {
	case domain.MessageMediaKindPhoto:
		out := &tg.MessageMediaPhoto{Spoiler: m.Spoiler}
		if m.Photo != nil {
			out.Photo = tgPhoto(*m.Photo)
		}
		if m.TTLSeconds > 0 {
			out.TTLSeconds = m.TTLSeconds
		}
		if m.LivePhotoVideo != nil {
			out.LivePhoto = true
			out.SetVideo(tgDocument(*m.LivePhotoVideo))
		}
		return out
	case domain.MessageMediaKindDocument:
		nopremium := m.Nopremium
		if m.Document != nil && m.Document.IsSticker() {
			nopremium = true
		}
		out := &tg.MessageMediaDocument{
			Spoiler:   m.Spoiler,
			Nopremium: nopremium,
			Voice:     m.Voice,
			Round:     m.Round,
			Video:     m.Video,
		}
		if m.Document != nil {
			out.Document = tgDocument(*m.Document)
		}
		if m.TTLSeconds > 0 {
			out.TTLSeconds = m.TTLSeconds
		}
		return out
	case domain.MessageMediaKindContact:
		if m.Contact == nil {
			return &tg.MessageMediaEmpty{}
		}
		return &tg.MessageMediaContact{
			PhoneNumber: m.Contact.PhoneNumber,
			FirstName:   m.Contact.FirstName,
			LastName:    m.Contact.LastName,
			Vcard:       m.Contact.Vcard,
			UserID:      m.Contact.UserID,
		}
	case domain.MessageMediaKindGeo:
		if m.Geo == nil {
			return &tg.MessageMediaEmpty{}
		}
		return &tg.MessageMediaGeo{Geo: tgGeoPoint(*m.Geo)}
	case domain.MessageMediaKindVenue:
		if m.Venue == nil {
			return &tg.MessageMediaEmpty{}
		}
		return &tg.MessageMediaVenue{
			Geo:       tgGeoPoint(m.Venue.Geo),
			Title:     m.Venue.Title,
			Address:   m.Venue.Address,
			Provider:  m.Venue.Provider,
			VenueID:   m.Venue.VenueID,
			VenueType: m.Venue.VenueType,
		}
	case domain.MessageMediaKindDice:
		if m.Dice == nil {
			return &tg.MessageMediaEmpty{}
		}
		return &tg.MessageMediaDice{Value: m.Dice.Value, Emoticon: m.Dice.Emoticon}
	case domain.MessageMediaKindPoll:
		if m.Poll == nil {
			return &tg.MessageMediaEmpty{}
		}
		out := &tg.MessageMediaPoll{Poll: tgPoll(*m.Poll), Results: tgPollResults(*m.Poll)}
		if m.Poll.AttachedMedia != nil {
			out.SetAttachedMedia(tgMessageMedia(m.Poll.AttachedMedia))
		}
		return out
	case domain.MessageMediaKindTodo:
		if m.Todo == nil {
			return &tg.MessageMediaEmpty{}
		}
		return tgTodoMedia(*m.Todo)
	case domain.MessageMediaKindWidget:
		if m.Widget == nil {
			return &tg.MessageMediaEmpty{}
		}
		return tgWidgetMedia(*m.Widget)
	case domain.MessageMediaKindGeoLive:
		if m.GeoLive == nil {
			return &tg.MessageMediaEmpty{}
		}
		out := &tg.MessageMediaGeoLive{
			Geo:    tgGeoPoint(m.GeoLive.Geo),
			Period: m.GeoLive.Period,
		}
		if m.GeoLive.Heading > 0 {
			out.SetHeading(m.GeoLive.Heading)
		}
		if m.GeoLive.ProximityNotificationRadius > 0 {
			out.SetProximityNotificationRadius(m.GeoLive.ProximityNotificationRadius)
		}
		return out
	case domain.MessageMediaKindStory:
		if m.Story == nil {
			return &tg.MessageMediaEmpty{}
		}
		peer := tgPeer(m.Story.Peer)
		if peer == nil {
			return &tg.MessageMediaEmpty{}
		}
		out := &tg.MessageMediaStory{
			ViaMention: m.Story.ViaMention,
			Peer:       peer,
			ID:         m.Story.ID,
		}
		if m.Story.Story != nil {
			out.SetStory(tgStoryItem(*m.Story.Story))
		}
		return out
	case domain.MessageMediaKindWebPage:
		if m.WebPage == nil {
			return &tg.MessageMediaEmpty{}
		}
		return tgWebPageMedia(*m.WebPage)
	case domain.MessageMediaKindGiveaway:
		if m.Giveaway == nil {
			return &tg.MessageMediaEmpty{}
		}
		out := &tg.MessageMediaGiveaway{
			OnlyNewSubscribers: m.Giveaway.OnlyNewSubscribers,
			WinnersAreVisible:  m.Giveaway.WinnersAreVisible,
			Channels:           append([]int64(nil), m.Giveaway.Channels...),
			Quantity:           m.Giveaway.Quantity,
			UntilDate:          m.Giveaway.UntilDate,
		}
		if m.Giveaway.CountriesISO2 != nil {
			out.SetCountriesISO2(append([]string(nil), m.Giveaway.CountriesISO2...))
		}
		if m.Giveaway.PrizeDescription != "" {
			out.SetPrizeDescription(m.Giveaway.PrizeDescription)
		}
		out.SetStars(m.Giveaway.Stars)
		return out
	case domain.MessageMediaKindInvoice:
		// A bot's own product sale and the built-in Premium bot share this media
		// kind but not their validation rules, so each is checked on its own.
		if m.ProductInvoice != nil {
			if !m.ProductInvoice.Valid() {
				return &tg.MessageMediaEmpty{}
			}
			return &tg.MessageMediaInvoice{
				Title:       m.ProductInvoice.Title,
				Description: m.ProductInvoice.Description,
				Currency:    domain.PremiumCurrencyStars,
				TotalAmount: m.ProductInvoice.AmountStars,
				StartParam:  m.ProductInvoice.StartParam,
			}
		}
		if m.Invoice == nil || !m.Invoice.Valid() {
			return &tg.MessageMediaEmpty{}
		}
		return &tg.MessageMediaInvoice{
			Title:       m.Invoice.Title,
			Description: m.Invoice.Description,
			Currency:    domain.PremiumCurrencyStars,
			TotalAmount: m.Invoice.AmountStars,
			StartParam:  m.Invoice.StartParam,
		}
	default:
		return &tg.MessageMediaEmpty{}
	}
}

// tgWebPageMedia converts a link preview snapshot into messageMediaWebPage: the outer
// wrapper carries force_large/force_small/manual/safe flags, and the inner part is
// projected by state into webPagePending / webPage / webPageEmpty.
func tgWebPageMedia(w domain.MessageWebPage) tg.MessageMediaClass {
	return &tg.MessageMediaWebPage{
		ForceLargeMedia: w.ForceLargeMedia,
		ForceSmallMedia: w.ForceSmallMedia,
		Manual:          w.Manual,
		Safe:            w.Safe,
		Webpage:         tgWebPage(w),
	}
}

// tgWebPage projects the corresponding tg.WebPageClass by the link preview snapshot's
// state. The done shape must always fill the non-optional id/url/display_url/hash,
// otherwise the client renders no card.
func tgWebPage(w domain.MessageWebPage) tg.WebPageClass {
	switch w.State {
	case domain.MessageWebPageStateDone:
		page := &tg.WebPage{
			ID:            w.ID,
			URL:           w.URL,
			DisplayURL:    w.DisplayURL,
			Hash:          w.Hash,
			HasLargeMedia: w.HasLargeMedia,
		}
		if w.Type != "" {
			page.SetType(w.Type)
		}
		if w.SiteName != "" {
			page.SetSiteName(w.SiteName)
		}
		if w.Title != "" {
			page.SetTitle(w.Title)
		}
		if w.Description != "" {
			page.SetDescription(w.Description)
		}
		if w.Author != "" {
			page.SetAuthor(w.Author)
		}
		if w.Photo != nil {
			if photo := tgPhoto(*w.Photo); photo != nil {
				if _, empty := photo.(*tg.PhotoEmpty); !empty {
					page.SetPhoto(photo)
				}
			}
		}
		var attrs []tg.WebPageAttributeClass
		if w.ComposeToneEmojiID != 0 {
			attrs = append(attrs, &tg.WebPageAttributeAiComposeTone{EmojiID: w.ComposeToneEmojiID})
		}
		if w.UniqueGift != nil {
			attrs = append(attrs, &tg.WebPageAttributeUniqueStarGift{Gift: tgUniqueStarGift(*w.UniqueGift)})
		}
		if len(w.CollectionIcons) > 0 {
			icons := make([]tg.DocumentClass, 0, len(w.CollectionIcons))
			for _, d := range w.CollectionIcons {
				icons = append(icons, tgDocument(d))
			}
			attrs = append(attrs, &tg.WebPageAttributeStarGiftCollection{Icons: icons})
		}
		if w.AuctionGift != nil {
			attrs = append(attrs, &tg.WebPageAttributeStarGiftAuction{
				Gift:    tgStarGift(*w.AuctionGift, int64(w.Date)),
				EndDate: w.AuctionEndDate,
			})
		}
		if len(attrs) > 0 {
			page.SetAttributes(attrs)
		}
		return page
	case domain.MessageWebPageStateEmpty:
		page := &tg.WebPageEmpty{ID: w.ID}
		if w.URL != "" {
			page.SetURL(w.URL)
		}
		return page
	default: // pending: webPagePending{id,date}; url is optional but the client needs it to show the unresolved link.
		page := &tg.WebPagePending{ID: w.ID, Date: w.Date}
		if w.URL != "" {
			page.SetURL(w.URL)
		}
		return page
	}
}

// tgGeoPoint converts a domain coordinate point into tg.GeoPoint.
func tgGeoPoint(g domain.MessageGeoPoint) tg.GeoPointClass {
	out := &tg.GeoPoint{Lat: g.Lat, Long: g.Long, AccessHash: g.AccessHash}
	if g.AccuracyRadius > 0 {
		out.SetAccuracyRadius(g.AccuracyRadius)
	}
	return out
}

// tgChatPhoto builds a ChatPhoto from the denormalized avatar fields of domain.Channel (channel/group avatar thumbnail).
func tgChatPhoto(ch domain.Channel) tg.ChatPhotoClass {
	if ch.PhotoID == 0 {
		return &tg.ChatPhotoEmpty{}
	}
	p := &tg.ChatPhoto{PhotoID: ch.PhotoID, DCID: ch.PhotoDCID}
	if len(ch.PhotoStripped) > 0 {
		p.SetStrippedThumb(ch.PhotoStripped)
	}
	return p
}

// tgChannelChatPhotoFull builds a full Photo for channelFull.chat_photo (synthesizing
// a/c sizes; getFile resolves by photo:<id>:<type> and ignores access_hash, so a
// synthetic size is downloadable too).
func tgChannelChatPhotoFull(ch domain.Channel) tg.PhotoClass {
	if ch.PhotoID == 0 {
		return &tg.PhotoEmpty{}
	}
	photo := &tg.Photo{ID: ch.PhotoID, DCID: ch.PhotoDCID, Sizes: syntheticAvatarSizes()}
	if len(ch.PhotoStripped) > 0 {
		photo.Sizes = append([]tg.PhotoSizeClass{&tg.PhotoStrippedSize{Type: "i", Bytes: ch.PhotoStripped}}, photo.Sizes...)
	}
	return photo
}

func syntheticAvatarSizes() []tg.PhotoSizeClass {
	return []tg.PhotoSizeClass{
		&tg.PhotoSize{Type: "a", W: 160, H: 160, Size: 0},
		&tg.PhotoSize{Type: "c", W: 640, H: 640, Size: 0},
	}
}

// tgPhoto converts domain.Photo into tg.PhotoClass.
func tgPhoto(p domain.Photo) tg.PhotoClass {
	if p.ID == 0 {
		return &tg.PhotoEmpty{}
	}
	sizes := tgPhotoSizes(p.Sizes)
	if len(sizes) == 0 {
		return &tg.PhotoEmpty{}
	}
	return &tg.Photo{
		ID:            p.ID,
		AccessHash:    p.AccessHash,
		FileReference: p.FileReference,
		Date:          p.Date,
		Sizes:         sizes,
		VideoSizes:    tgPhotoVideoSizes(p.Sizes),
		DCID:          p.DCID,
		HasStickers:   p.HasStickers,
	}
}

// tgDocument converts domain.Document into tg.DocumentClass.
func tgDocument(d domain.Document) tg.DocumentClass {
	if d.ID == 0 {
		return &tg.DocumentEmpty{}
	}
	return &tg.Document{
		ID:            d.ID,
		AccessHash:    d.AccessHash,
		FileReference: d.FileReference,
		Date:          d.Date,
		MimeType:      d.MimeType,
		Size:          d.Size,
		Thumbs:        withAnimatedStickerPlaceholder(d.MimeType, tgDocumentThumbs(d.Thumbs)),
		DCID:          d.DCID,
		Attributes:    tgDocumentAttributes(d.MimeType, d.Attributes),
	}
}

// emptyStickerPathThumb is an outline thumbnail of a single point: it draws
// nothing. The bytes decode to the SVG path "M0,0z".
var emptyStickerPathThumb = []byte{0x00, 0x80}

// withAnimatedStickerPlaceholder gives a .tgs document without thumbnails an
// invisible outline thumbnail. Telegram clients play a .tgs as an animated
// sticker only when it has at least one thumbnail and show it as a file
// otherwise (Android MessageObject.isAnimatedStickerDocument); every Telegram
// sticker carries one, but imported or uploaded ones often do not.
func withAnimatedStickerPlaceholder(mimeType string, thumbs []tg.PhotoSizeClass) []tg.PhotoSizeClass {
	if len(thumbs) > 0 || mimeType != mimeApplicationXTGSticker {
		return thumbs
	}
	return []tg.PhotoSizeClass{&tg.PhotoPathSize{Type: "j", Bytes: append([]byte(nil), emptyStickerPathThumb...)}}
}

func tgDocuments(docs []domain.Document) []tg.DocumentClass {
	out := make([]tg.DocumentClass, 0, len(docs))
	for _, d := range docs {
		out = append(out, tgDocument(d))
	}
	return out
}

func tgDocumentThumbs(sizes []domain.PhotoSize) []tg.PhotoSizeClass {
	if len(sizes) == 0 {
		return nil
	}
	out := make([]tg.PhotoSizeClass, 0, len(sizes))
	for _, s := range sizes {
		if s.Kind == domain.PhotoSizeKindCached && len(s.Bytes) > 0 {
			size := s.Size
			if size == 0 {
				size = len(s.Bytes)
			}
			if s.Type != "" && s.W > 0 && s.H > 0 && size > 0 {
				out = append(out, &tg.PhotoSize{Type: s.Type, W: s.W, H: s.H, Size: size})
			}
			continue
		}
		out = append(out, tgPhotoSize(s))
	}
	return compactPhotoSizeClasses(out)
}

func tgPhotoSizes(sizes []domain.PhotoSize) []tg.PhotoSizeClass {
	if len(sizes) == 0 {
		return nil
	}
	out := make([]tg.PhotoSizeClass, 0, len(sizes))
	for _, s := range sizes {
		if isPhotoVideoSize(s.Kind) {
			continue
		}
		out = append(out, tgPhotoSize(s))
	}
	return compactPhotoSizeClasses(out)
}

func tgPhotoSize(s domain.PhotoSize) tg.PhotoSizeClass {
	switch s.Kind {
	case domain.PhotoSizeKindDefault:
		return &tg.PhotoSize{Type: s.Type, W: s.W, H: s.H, Size: s.Size}
	case domain.PhotoSizeKindStripped:
		return &tg.PhotoStrippedSize{Type: s.Type, Bytes: s.Bytes}
	case domain.PhotoSizeKindCached:
		return &tg.PhotoCachedSize{Type: s.Type, W: s.W, H: s.H, Bytes: s.Bytes}
	case domain.PhotoSizeKindPath:
		return &tg.PhotoPathSize{Type: s.Type, Bytes: s.Bytes}
	case domain.PhotoSizeKindProgressive:
		return &tg.PhotoSizeProgressive{Type: s.Type, W: s.W, H: s.H, Sizes: s.Sizes}
	default:
		return nil
	}
}

func tgPhotoVideoSizes(sizes []domain.PhotoSize) []tg.VideoSizeClass {
	if len(sizes) == 0 {
		return nil
	}
	out := make([]tg.VideoSizeClass, 0, len(sizes))
	for _, s := range sizes {
		switch s.Kind {
		case domain.PhotoSizeKindVideo:
			v := &tg.VideoSize{Type: s.Type, W: s.W, H: s.H, Size: s.Size}
			if s.VideoStartTs != 0 {
				v.SetVideoStartTs(s.VideoStartTs)
			}
			out = append(out, v)
		case domain.PhotoSizeKindVideoEmojiMarkup:
			out = append(out, &tg.VideoSizeEmojiMarkup{
				EmojiID:          s.EmojiID,
				BackgroundColors: append([]int(nil), s.BackgroundColors...),
			})
		case domain.PhotoSizeKindVideoStickerMarkup:
			out = append(out, &tg.VideoSizeStickerMarkup{
				Stickerset:       tgInputStickerSetFromPhotoSize(s),
				StickerID:        s.StickerID,
				BackgroundColors: append([]int(nil), s.BackgroundColors...),
			})
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func tgInputStickerSetFromPhotoSize(s domain.PhotoSize) tg.InputStickerSetClass {
	if s.StickerSetID != 0 {
		return &tg.InputStickerSetID{ID: s.StickerSetID, AccessHash: s.StickerSetAccessHash}
	}
	if s.StickerSetShortName != "" {
		return &tg.InputStickerSetShortName{ShortName: s.StickerSetShortName}
	}
	if input, ok := tgInputStickerSetFromSystemKey(s.StickerSetSystemKey); ok {
		return input
	}
	return &tg.InputStickerSetEmpty{}
}

func tgInputStickerSetFromSystemKey(systemKey string) (tg.InputStickerSetClass, bool) {
	switch systemKey {
	case "animated_emoji":
		return &tg.InputStickerSetAnimatedEmoji{}, true
	case "animated_emoji_animations":
		return &tg.InputStickerSetAnimatedEmojiAnimations{}, true
	case "emoji_generic_animations":
		return &tg.InputStickerSetEmojiGenericAnimations{}, true
	case domain.StickerSetSystemKeyEmojiDefaultStatuses:
		return &tg.InputStickerSetEmojiDefaultStatuses{}, true
	case domain.StickerSetSystemKeyEmojiDefaultTopicIcons:
		return &tg.InputStickerSetEmojiDefaultTopicIcons{}, true
	case domain.StickerSetSystemKeyPremiumGifts:
		return &tg.InputStickerSetPremiumGifts{}, true
	case domain.StickerSetSystemKeyTonGifts:
		return &tg.InputStickerSetTonGifts{}, true
	default:
		if strings.HasPrefix(systemKey, "dice:") {
			return &tg.InputStickerSetDice{Emoticon: strings.TrimPrefix(systemKey, "dice:")}, true
		}
		return nil, false
	}
}

func isPhotoVideoSize(kind domain.PhotoSizeKind) bool {
	return kind == domain.PhotoSizeKindVideo || kind == domain.PhotoSizeKindVideoEmojiMarkup || kind == domain.PhotoSizeKindVideoStickerMarkup
}

func compactPhotoSizeClasses(in []tg.PhotoSizeClass) []tg.PhotoSizeClass {
	out := in[:0]
	for _, s := range in {
		if s != nil {
			out = append(out, s)
		}
	}
	return out
}

func tgDocumentAttributes(mimeType string, attrs []domain.DocumentAttribute) []tg.DocumentAttributeClass {
	out := make([]tg.DocumentAttributeClass, 0, len(attrs))
	for _, a := range attrs {
		switch a.Kind {
		case domain.DocAttrImageSize:
			out = append(out, &tg.DocumentAttributeImageSize{W: a.W, H: a.H})
		case domain.DocAttrAnimated:
			if mimeType == mimeApplicationXTGSticker {
				continue
			}
			out = append(out, &tg.DocumentAttributeAnimated{})
		case domain.DocAttrSticker:
			sticker := &tg.DocumentAttributeSticker{
				Mask:       a.Mask,
				Alt:        a.Alt,
				Stickerset: tgInputStickerSetFromIDs(a.StickerSetID, a.StickerSetAccessHash),
			}
			if a.MaskCoords != nil {
				sticker.SetMaskCoords(tg.MaskCoords{N: a.MaskCoords.N, X: a.MaskCoords.X, Y: a.MaskCoords.Y, Zoom: a.MaskCoords.Zoom})
			}
			out = append(out, sticker)
		case domain.DocAttrVideo:
			video := &tg.DocumentAttributeVideo{
				RoundMessage:      a.RoundMessage,
				SupportsStreaming: a.SupportsStreaming,
				Nosound:           a.NoSound,
				Duration:          a.Duration,
				W:                 a.W,
				H:                 a.H,
			}
			if a.VideoCodec != "" {
				video.SetVideoCodec(a.VideoCodec)
			}
			if metadata, ok := tgVideoDisplayMetadata(a.DisplayMetadata); ok {
				video.SetDisplayMetadata(metadata)
			}
			out = append(out, video)
		case domain.DocAttrAudio:
			attr := &tg.DocumentAttributeAudio{
				Voice:     a.Voice,
				Duration:  a.AudioDuration,
				Title:     a.Title,
				Performer: a.Performer,
			}
			if len(a.Waveform) > 0 {
				attr.SetWaveform(a.Waveform)
			}
			out = append(out, attr)
		case domain.DocAttrFilename:
			// All official Telegram TGS documents carry the canonical
			// "AnimatedSticker.tgs" filename; Telegram Web (webK) classifies a
			// sticker as Lottie only when mime is x-tgsticker AND the filename
			// matches exactly, so normalize it on the wire. Native clients
			// (TDesktop/Android/iOS) key off mime type alone and are unaffected.
			fileName := a.FileName
			if mimeType == mimeApplicationXTGSticker && fileName != tgAnimatedStickerTGSFileName {
				fileName = tgAnimatedStickerTGSFileName
			}
			out = append(out, &tg.DocumentAttributeFilename{FileName: fileName})
		case domain.DocAttrCustomEmoji:
			out = append(out, &tg.DocumentAttributeCustomEmoji{
				Free:       a.Free,
				TextColor:  a.TextColor,
				Alt:        a.Alt,
				Stickerset: tgInputStickerSetFromIDs(a.StickerSetID, a.StickerSetAccessHash),
			})
		}
	}
	return out
}

func tgInputStickerSetFromIDs(id, accessHash int64) tg.InputStickerSetClass {
	if id == 0 {
		return &tg.InputStickerSetEmpty{}
	}
	return &tg.InputStickerSetID{ID: id, AccessHash: accessHash}
}

// ---- available reactions ----

// tgAvailableReactions builds messages.availableReactions from real documents; docByID is preloaded by the handler.
func tgAvailableReactions(reactions []domain.AvailableReaction, docByID map[int64]domain.Document, hash int) *tg.MessagesAvailableReactions {
	out := &tg.MessagesAvailableReactions{Hash: hash, Reactions: make([]tg.AvailableReaction, 0, len(reactions))}
	doc := func(id int64) tg.DocumentClass {
		if d, ok := docByID[id]; ok {
			return tgDocument(d)
		}
		return &tg.DocumentEmpty{ID: id}
	}
	for _, r := range reactions {
		ar := tg.AvailableReaction{
			Inactive:          r.Inactive,
			Premium:           r.Premium,
			Reaction:          r.Reaction,
			Title:             r.Title,
			StaticIcon:        doc(r.StaticIconID),
			AppearAnimation:   doc(r.AppearAnimationID),
			SelectAnimation:   doc(r.SelectAnimationID),
			ActivateAnimation: doc(r.ActivateAnimationID),
			EffectAnimation:   doc(r.EffectAnimationID),
		}
		if r.AroundAnimationID != 0 {
			ar.SetAroundAnimation(doc(r.AroundAnimationID))
		}
		if r.CenterIconID != 0 {
			ar.SetCenterIcon(doc(r.CenterIconID))
		}
		out.Reactions = append(out.Reactions, ar)
	}
	return out
}

// reactionDocumentIDs collects all document ids referenced by a set of reactions (for batch preloading).
func reactionDocumentIDs(reactions []domain.AvailableReaction) []int64 {
	seen := make(map[int64]struct{})
	out := make([]int64, 0, len(reactions)*7)
	for _, r := range reactions {
		for _, id := range r.DocumentIDs() {
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	return out
}

// tgAvailableEffects builds messages.availableEffects: effects reference document
// ids, and the document objects go in a separate Documents array (deduped); docByID
// is preloaded by the handler.
func tgAvailableEffects(effects []domain.AvailableEffect, docByID map[int64]domain.Document, hash int) *tg.MessagesAvailableEffects {
	out := &tg.MessagesAvailableEffects{
		Hash:      hash,
		Effects:   make([]tg.AvailableEffect, 0, len(effects)),
		Documents: []tg.DocumentClass{},
	}
	seenDoc := make(map[int64]struct{})
	addDoc := func(id int64) {
		if id == 0 {
			return
		}
		if _, ok := seenDoc[id]; ok {
			return
		}
		if d, ok := docByID[id]; ok {
			out.Documents = append(out.Documents, tgDocument(d))
			seenDoc[id] = struct{}{}
		}
	}
	for _, e := range effects {
		eff := tg.AvailableEffect{
			ID:              e.ID,
			Emoticon:        e.Emoticon,
			EffectStickerID: e.EffectStickerID,
			PremiumRequired: e.PremiumRequired,
		}
		if e.StaticIconID != 0 {
			eff.SetStaticIconID(e.StaticIconID)
		}
		if e.EffectAnimationID != 0 {
			eff.SetEffectAnimationID(e.EffectAnimationID)
		}
		out.Effects = append(out.Effects, eff)
		addDoc(e.StaticIconID)
		addDoc(e.EffectStickerID)
		addDoc(e.EffectAnimationID)
	}
	return out
}

// effectDocumentIDs collects all document ids referenced by a set of effects (for batch preloading).
func effectDocumentIDs(effects []domain.AvailableEffect) []int64 {
	seen := make(map[int64]struct{})
	out := make([]int64, 0, len(effects)*3)
	for _, e := range effects {
		for _, id := range e.DocumentIDs() {
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	return out
}

// ---- sticker sets ----

func tgStickerSet(set domain.StickerSet) tg.StickerSet {
	out := tg.StickerSet{
		Archived:   set.Archived,
		Official:   set.Official,
		Masks:      set.Masks,
		Emojis:     set.Emojis,
		TextColor:  set.TextColor,
		Creator:    set.Creator,
		ID:         set.ID,
		AccessHash: set.AccessHash,
		Title:      set.Title,
		ShortName:  set.ShortName,
		Count:      set.Count,
		Hash:       set.Hash,
	}
	if set.Installed {
		date := set.InstalledDate
		if date == 0 {
			date = 1
		}
		out.SetInstalledDate(date)
	}
	if thumbs := tgStickerSetThumbs(set.Thumbs); len(thumbs) > 0 {
		out.SetThumbs(thumbs)
		out.SetThumbDCID(set.ThumbDCID)
		out.SetThumbVersion(set.ThumbVersion)
	}
	if set.ThumbDocumentID != 0 {
		out.SetThumbDocumentID(set.ThumbDocumentID)
	}
	return out
}

// tgStickerSetThumbs keeps only path outlines. upload.getFile serves no
// inputStickerSetThumb location, yet clients build one for a cached size as
// well as for downloadable ones and request it once the inline bytes leave
// their cache. Android also shows a stripped size as the set icon instead of
// the sticker. Without these sizes clients draw the icon from
// thumb_document_id or the first sticker.
func tgStickerSetThumbs(sizes []domain.PhotoSize) []tg.PhotoSizeClass {
	if len(sizes) == 0 {
		return nil
	}
	filtered := make([]domain.PhotoSize, 0, len(sizes))
	for _, s := range sizes {
		if s.Kind != domain.PhotoSizeKindPath {
			continue
		}
		filtered = append(filtered, s)
	}
	return tgPhotoSizes(filtered)
}

func tgStickerSets(sets []domain.StickerSet) []tg.StickerSet {
	out := make([]tg.StickerSet, 0, len(sets))
	for _, s := range sets {
		out = append(out, tgStickerSet(s))
	}
	return out
}

func tgStickerPacks(packs []domain.StickerPack) []tg.StickerPack {
	out := make([]tg.StickerPack, 0, len(packs))
	for _, p := range packs {
		out = append(out, tg.StickerPack{Emoticon: p.Emoticon, Documents: append([]int64(nil), p.DocumentIDs...)})
	}
	return out
}

func tgStickerKeywords(keywords []domain.StickerKeyword) []tg.StickerKeyword {
	out := make([]tg.StickerKeyword, 0, len(keywords))
	for _, kw := range keywords {
		if kw.DocumentID == 0 || len(kw.Keywords) == 0 {
			continue
		}
		out = append(out, tg.StickerKeyword{DocumentID: kw.DocumentID, Keyword: append([]string(nil), kw.Keywords...)})
	}
	return out
}

// tgMessagesStickerSet builds a full messages.stickerSet (set + packs + documents).
func tgMessagesStickerSet(set domain.StickerSet, docs []domain.Document) *tg.MessagesStickerSet {
	return &tg.MessagesStickerSet{
		Set:       tgStickerSet(set),
		Packs:     tgStickerPacks(set.Packs),
		Keywords:  tgStickerKeywords(set.Keywords),
		Documents: tgDocuments(docs),
	}
}

// stickerSetRefFromInput converts tg.InputStickerSet into domain.StickerSetRef.
func stickerSetRefFromInput(input tg.InputStickerSetClass) (domain.StickerSetRef, bool) {
	switch in := input.(type) {
	case *tg.InputStickerSetID:
		return domain.StickerSetRef{Kind: domain.StickerSetRefByID, ID: in.ID, AccessHash: in.AccessHash}, true
	case *tg.InputStickerSetShortName:
		return domain.StickerSetRef{Kind: domain.StickerSetRefByShortName, ShortName: in.ShortName}, true
	case *tg.InputStickerSetAnimatedEmoji:
		return domain.StickerSetRef{Kind: domain.StickerSetRefBySystem, SystemKey: "animated_emoji"}, true
	case *tg.InputStickerSetAnimatedEmojiAnimations:
		return domain.StickerSetRef{Kind: domain.StickerSetRefBySystem, SystemKey: "animated_emoji_animations"}, true
	case *tg.InputStickerSetEmojiGenericAnimations:
		return domain.StickerSetRef{Kind: domain.StickerSetRefBySystem, SystemKey: "emoji_generic_animations"}, true
	case *tg.InputStickerSetEmojiDefaultStatuses:
		return domain.StickerSetRef{Kind: domain.StickerSetRefBySystem, SystemKey: domain.StickerSetSystemKeyEmojiDefaultStatuses}, true
	case *tg.InputStickerSetEmojiChannelDefaultStatuses:
		return domain.StickerSetRef{Kind: domain.StickerSetRefBySystem, SystemKey: domain.StickerSetSystemKeyEmojiDefaultStatuses}, true
	case *tg.InputStickerSetEmojiDefaultTopicIcons:
		return domain.StickerSetRef{Kind: domain.StickerSetRefBySystem, SystemKey: domain.StickerSetSystemKeyEmojiDefaultTopicIcons}, true
	case *tg.InputStickerSetPremiumGifts:
		return domain.StickerSetRef{Kind: domain.StickerSetRefBySystem, SystemKey: domain.StickerSetSystemKeyPremiumGifts}, true
	case *tg.InputStickerSetTonGifts:
		return domain.StickerSetRef{Kind: domain.StickerSetRefBySystem, SystemKey: domain.StickerSetSystemKeyTonGifts}, true
	case *tg.InputStickerSetDice:
		return domain.StickerSetRef{Kind: domain.StickerSetRefBySystem, SystemKey: "dice:" + normalizeDiceEmoticon(in.Emoticon)}, true
	default:
		return domain.StickerSetRef{}, false
	}
}

// mediaCatalogHash computes a stable hash over a set of int64 (document/set ids), for the *NotModified cache decision.
func mediaCatalogHash(values []int64) int64 {
	var hash uint64
	for _, v := range values {
		hash ^= uint64(v)
		hash = hash*0x4f25 + uint64(v)
	}
	return int64(hash & 0x7fffffffffffffff)
}
