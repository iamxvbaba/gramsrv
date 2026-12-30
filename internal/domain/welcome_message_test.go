package domain

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestWelcomeMessageContentAndFingerprint(t *testing.T) {
	peer := Peer{Type: PeerTypeChannel, ID: 42}
	content := WelcomeMessageContent{Message: "Welcome 👋"}
	if err := content.Validate(); err != nil {
		t.Fatalf("valid content: %v", err)
	}
	first, err := WelcomeCreateFingerprint(peer, 7, 99, content)
	if err != nil {
		t.Fatal(err)
	}
	second, err := WelcomeCreateFingerprint(peer, 7, 99, content)
	if err != nil || first != second || first == ([32]byte{}) {
		t.Fatalf("deterministic fingerprint = %x/%x err=%v", first, second, err)
	}
	changed, err := WelcomeCreateFingerprint(peer, 7, 99, WelcomeMessageContent{Message: "Different"})
	if err != nil || changed == first {
		t.Fatalf("changed fingerprint = %x err=%v", changed, err)
	}
	if err := (WelcomeMessageContent{Message: "text", InvertMedia: true}).Validate(); !errors.Is(err, ErrWelcomeMessageInvalid) {
		t.Fatalf("invert without media err = %v", err)
	}
}

func TestWelcomeMessageEditFields(t *testing.T) {
	current := WelcomeMessageContent{Message: "before", NoForwards: true}
	updated, err := (WelcomeMessageEditFields{
		SetMessage: true, Message: "after", SetEntities: true,
	}).Apply(current)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Message != "after" || !updated.NoForwards || len(updated.Entities) != 0 {
		t.Fatalf("updated content = %+v", updated)
	}
	if _, err := (WelcomeMessageEditFields{}).Apply(current); !errors.Is(err, ErrWelcomeMessageInvalid) {
		t.Fatalf("empty edit err = %v", err)
	}
}

func TestWelcomeMessageTranscriptionFieldsValidateAndEdit(t *testing.T) {
	timestamps := []TranscriptionTimestamp{{Offset: 0, TimeMs: 100}, {Offset: 4, TimeMs: 250}}
	content := WelcomeMessageContent{
		Message: "voice", Transcribed: true, TranscriptionTimestamps: timestamps,
	}
	if err := content.Validate(); err != nil {
		t.Fatalf("valid transcription content: %v", err)
	}
	if err := (WelcomeMessageContent{
		Message: "voice", TranscriptionTimestamps: []TranscriptionTimestamp{{Offset: -1, TimeMs: 1}},
	}).Validate(); !errors.Is(err, ErrWelcomeMessageInvalid) {
		t.Fatalf("negative transcription offset err = %v, want ErrWelcomeMessageInvalid", err)
	}
	updated, err := (WelcomeMessageEditFields{
		SetTranscribed: true, Transcribed: true,
		SetTranscriptionTimestamps: true, TranscriptionTimestamps: timestamps,
	}).Apply(WelcomeMessageContent{Message: "voice"})
	if err != nil || !updated.Transcribed || len(updated.TranscriptionTimestamps) != 2 {
		t.Fatalf("transcription edit = %+v err=%v", updated, err)
	}
	cleared, err := (WelcomeMessageEditFields{
		SetTranscriptionTimestamps: true, TranscriptionTimestamps: []TranscriptionTimestamp{},
	}).Apply(updated)
	if err != nil || !cleared.Transcribed || len(cleared.TranscriptionTimestamps) != 0 {
		t.Fatalf("cleared timestamps edit = %+v err=%v", cleared, err)
	}
}

func TestWelcomeMessageMediaEditClearsStaleTranscription(t *testing.T) {
	oldMedia := &MessageMedia{Kind: MessageMediaKindContact, Contact: &MessageContact{PhoneNumber: "+100", FirstName: "Old"}}
	newMedia := &MessageMedia{Kind: MessageMediaKindContact, Contact: &MessageContact{PhoneNumber: "+200", FirstName: "New"}}
	current := WelcomeMessageContent{
		Message: "voice", Media: oldMedia, Transcribed: true,
		TranscriptionTimestamps: []TranscriptionTimestamp{{Offset: 0, TimeMs: 100}},
	}
	if err := current.Validate(); err != nil {
		t.Fatalf("seed content: %v", err)
	}
	updated, err := (WelcomeMessageEditFields{SetMedia: true, Media: newMedia}).Apply(current)
	if err != nil {
		t.Fatalf("media edit: %v", err)
	}
	if updated.Media != newMedia || updated.Transcribed || len(updated.TranscriptionTimestamps) != 0 {
		t.Fatalf("media replacement kept stale transcription: %+v", updated)
	}
	kept, err := (WelcomeMessageEditFields{
		SetMedia: true, Media: newMedia,
		SetTranscribed: true, Transcribed: true,
		SetTranscriptionTimestamps: true, TranscriptionTimestamps: []TranscriptionTimestamp{{Offset: 2, TimeMs: 250}},
	}).Apply(current)
	if err != nil {
		t.Fatalf("media edit with transcription: %v", err)
	}
	if !kept.Transcribed || len(kept.TranscriptionTimestamps) != 1 || kept.TranscriptionTimestamps[0].TimeMs != 250 {
		t.Fatalf("explicit transcription on media edit = %+v", kept)
	}
}

func TestNextWelcomeRevision(t *testing.T) {
	if next, err := NextWelcomeRevision(InitialWelcomeRevision); err != nil || next != 2 {
		t.Fatalf("next revision = %d,%v", next, err)
	}
	if _, err := NextWelcomeRevision(0); !errors.Is(err, ErrWelcomeMessageRevisionOverflow) {
		t.Fatalf("zero revision err = %v", err)
	}
}

// Zero-valued Layer 239 transcription fields must stay absent from JSON so
// fingerprints and payload hashes for pre-upgrade payloads remain byte-identical.
func TestWelcomeMessageZeroTranscriptionJSONCompatibility(t *testing.T) {
	legacy := `{"Message":"hello","Entities":null,"Media":null,"ReplyMarkup":null,"RichMessage":null,"InvertMedia":false,"NoForwards":false}`
	raw, err := json.Marshal(WelcomeMessageContent{Message: "hello"})
	if err != nil || string(raw) != legacy {
		t.Fatalf("zero transcription JSON = %s err=%v, want legacy %s", raw, err, legacy)
	}
	withMeta, err := json.Marshal(WelcomeMessageContent{
		Message: "hello", Transcribed: true,
		TranscriptionTimestamps: []TranscriptionTimestamp{{Offset: 1, TimeMs: 2}},
	})
	if err != nil || string(withMeta) == legacy ||
		!strings.Contains(string(withMeta), `"Transcribed":true`) ||
		!strings.Contains(string(withMeta), `"TranscriptionTimestamps":[{"Offset":1,"TimeMs":2}]`) {
		t.Fatalf("transcribed JSON = %s err=%v", withMeta, err)
	}
}
