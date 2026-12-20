package rpc

import (
	"context"

	"github.com/iamxvbaba/td/tg"

	"telesrv/internal/domain"
)

func (r *Router) ensureVoiceMessagesAllowed(ctx context.Context, senderUserID int64, peer domain.Peer, voiceOrRound bool) error {
	if !voiceOrRound || peer.Type != domain.PeerTypeUser || peer.ID == 0 || peer.ID == senderUserID || r.deps.Privacy == nil {
		return nil
	}
	allowed, err := r.deps.Privacy.CanSee(ctx, peer.ID, senderUserID, domain.PrivacyKeyVoiceMessages)
	if err != nil {
		return internalErr()
	}
	if !allowed {
		return chatSendVoicesForbiddenErr()
	}
	return nil
}

// preflightVoiceOrRound inspects upload attributes and referenced documents
// before resolveInputMedia materializes any uploaded blob. Referenced document
// misses are loaded in one bounded read-model batch.
func (r *Router) preflightVoiceOrRound(ctx context.Context, inputs []tg.InputMediaClass) (bool, error) {
	documentIDs := make([]int64, 0)
	accessHashes := make(map[int64]int64)
	for _, input := range inputs {
		switch media := input.(type) {
		case *tg.InputMediaUploadedDocument:
			if documentAttributesVoiceOrRound(domainDocumentAttributes(media.Attributes)) {
				return true, nil
			}
		case *tg.InputMediaDocument:
			documentInput, ok := media.ID.(*tg.InputDocument)
			if !ok || documentInput == nil || documentInput.ID == 0 || documentInput.AccessHash == 0 {
				continue // resolveInputMedia retains MEDIA_INVALID precedence.
			}
			if _, ok := accessHashes[documentInput.ID]; ok {
				continue
			}
			accessHashes[documentInput.ID] = documentInput.AccessHash
			documentIDs = append(documentIDs, documentInput.ID)
		}
	}
	if len(documentIDs) == 0 || r.deps.Files == nil {
		return false, nil
	}
	documents, err := r.deps.Files.GetDocuments(ctx, documentIDs)
	if err != nil {
		return false, internalErr()
	}
	for _, document := range documents {
		if document.AccessHash == 0 || accessHashes[document.ID] != document.AccessHash {
			continue
		}
		if documentAttributesVoiceOrRound(document.Attributes) {
			return true, nil
		}
	}
	return false, nil
}

func documentAttributesVoiceOrRound(attributes []domain.DocumentAttribute) bool {
	for _, attribute := range attributes {
		switch attribute.Kind {
		case domain.DocAttrAudio:
			if attribute.Voice {
				return true
			}
		case domain.DocAttrVideo:
			if attribute.RoundMessage {
				return true
			}
		}
	}
	return false
}
