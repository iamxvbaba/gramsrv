package rpc

import (
	"github.com/iamxvbaba/td/tg"

	"telesrv/internal/domain"
)

const (
	videoTrackDataTrackMap  = "track_map"
	videoTrackDataLayout    = "layout"
	videoTrackDataShape     = "shape"
	videoTrackDataPipMove   = "pip_move"
	videoTrackDataPipCorner = "pip_corner"
)

func videoShapeFromTG(shape tg.VideoMessageShapeClass) (string, bool) {
	switch shape.(type) {
	case *tg.VideoMessageShapeCircle:
		return "circle", true
	case *tg.VideoMessageShapeHeart:
		return "heart", true
	case *tg.VideoMessageShapeHexagon:
		return "hexagon", true
	case *tg.VideoMessageShapeSquircle:
		return "squircle", true
	default:
		return "", false
	}
}

func tgVideoShapeFromDomain(shape string) tg.VideoMessageShapeClass {
	switch shape {
	case "circle":
		return &tg.VideoMessageShapeCircle{}
	case "heart":
		return &tg.VideoMessageShapeHeart{}
	case "hexagon":
		return &tg.VideoMessageShapeHexagon{}
	case "squircle":
		return &tg.VideoMessageShapeSquircle{}
	default:
		return nil
	}
}

func domainVideoRect(rect tg.Rect) domain.VideoRect {
	return domain.VideoRect{X: rect.X, Y: rect.Y, W: rect.W, H: rect.H}
}

func tgVideoRect(rect domain.VideoRect) tg.Rect {
	return tg.Rect{X: rect.X, Y: rect.Y, W: rect.W, H: rect.H}
}

func domainVideoMappedTrack(track tg.VideoMessageMappedTrack) domain.VideoMappedTrack {
	return domain.VideoMappedTrack{Rect: domainVideoRect(track.Rect)}
}

func tgVideoMappedTrack(track domain.VideoMappedTrack) tg.VideoMessageMappedTrack {
	return tg.VideoMessageMappedTrack{Rect: tgVideoRect(track.Rect)}
}

// domainVideoDisplayMetadata converts and bounds the Layer 239 video display
// metadata. ok=false means the payload was malformed and should be dropped.
func domainVideoDisplayMetadata(in tg.VideoMessageDisplayMetadata) (*domain.VideoMessageDisplayMetadata, bool) {
	if len(in.Events) > domain.MaxVideoDisplayMetadataEvents {
		return nil, false
	}
	out := &domain.VideoMessageDisplayMetadata{Events: make([]domain.VideoMessageTrackEvent, 0, len(in.Events))}
	for _, event := range in.Events {
		details := domain.VideoTrackEventDetails{}
		switch data := event.Data.(type) {
		case *tg.VideoMessageTrackEventDataTrackMap:
			if data == nil {
				return nil, false
			}
			details.Kind = videoTrackDataTrackMap
			details.Primary = domainVideoMappedTrack(data.Primary)
			if secondary, ok := data.GetSecondary(); ok {
				details.Secondary = domainVideoMappedTrack(secondary)
				details.HasSecondary = true
			}
		case *tg.VideoMessageTrackEventDataLayout:
			if data == nil {
				return nil, false
			}
			details.Kind = videoTrackDataLayout
			details.Swapped, details.Pip = data.Swapped, data.Pip
		case *tg.VideoMessageTrackEventDataShape:
			if data == nil {
				return nil, false
			}
			shape, ok := videoShapeFromTG(data.Shape)
			if !ok {
				return nil, false
			}
			details.Kind = videoTrackDataShape
			details.Shape = shape
		case *tg.VideoMessageTrackEventDataPipMove:
			if data == nil {
				return nil, false
			}
			details.Kind = videoTrackDataPipMove
			details.X, details.Y = data.X, data.Y
		case *tg.VideoMessageTrackEventDataPipCorner:
			if data == nil {
				return nil, false
			}
			details.Kind = videoTrackDataPipCorner
			details.Left, details.Bottom = data.Left, data.Bottom
		default:
			return nil, false
		}
		out.Events = append(out.Events, domain.VideoMessageTrackEvent{
			Instant: event.Instant, Pts: event.Pts, Data: details,
		})
	}
	if len(out.Events) == 0 {
		return nil, true
	}
	return out, true
}

// tgVideoDisplayMetadata projects the stored timeline back to the wire shape.
func tgVideoDisplayMetadata(in *domain.VideoMessageDisplayMetadata) (tg.VideoMessageDisplayMetadata, bool) {
	if in == nil || len(in.Events) == 0 {
		return tg.VideoMessageDisplayMetadata{}, false
	}
	out := tg.VideoMessageDisplayMetadata{Events: make([]tg.VideoMessageTrackEvent, 0, len(in.Events))}
	for _, event := range in.Events {
		var data tg.VideoMessageTrackEventDataClass
		switch event.Data.Kind {
		case videoTrackDataTrackMap:
			trackMap := &tg.VideoMessageTrackEventDataTrackMap{Primary: tgVideoMappedTrack(event.Data.Primary)}
			if event.Data.HasSecondary {
				trackMap.SetSecondary(tgVideoMappedTrack(event.Data.Secondary))
			}
			data = trackMap
		case videoTrackDataLayout:
			data = &tg.VideoMessageTrackEventDataLayout{Swapped: event.Data.Swapped, Pip: event.Data.Pip}
		case videoTrackDataShape:
			shape := tgVideoShapeFromDomain(event.Data.Shape)
			if shape == nil {
				continue
			}
			data = &tg.VideoMessageTrackEventDataShape{Shape: shape}
		case videoTrackDataPipMove:
			data = &tg.VideoMessageTrackEventDataPipMove{X: event.Data.X, Y: event.Data.Y}
		case videoTrackDataPipCorner:
			data = &tg.VideoMessageTrackEventDataPipCorner{Left: event.Data.Left, Bottom: event.Data.Bottom}
		default:
			continue
		}
		out.Events = append(out.Events, tg.VideoMessageTrackEvent{
			Instant: event.Instant, Pts: event.Pts, Data: data,
		})
	}
	if len(out.Events) == 0 {
		return tg.VideoMessageDisplayMetadata{}, false
	}
	return out, true
}
