package transcription

import (
	"context"
	"testing"

	"go.uber.org/zap/zaptest"
)

type feedbackStore struct {
	*fakeTranscriptionStore
	id   int64
	good bool
	fail bool
}

func (s *feedbackStore) RateTranscription(_ context.Context, transcriptionID int64, good bool) (bool, error) {
	if s.fail {
		return false, ErrDocument
	}
	s.id, s.good = transcriptionID, good
	return true, nil
}

func TestRateTranscriptionPersistsFeedback(t *testing.T) {
	store := &feedbackStore{fakeTranscriptionStore: newFakeTranscriptionStore()}
	svc := NewService(store, &fakeFileSource{}, "http://127.0.0.1", 0, zaptest.NewLogger(t))
	if err := svc.RateTranscription(context.Background(), 1001, 77, true); err != nil {
		t.Fatalf("RateTranscription: %v", err)
	}
	if store.id != 77 || !store.good {
		t.Fatalf("rated = id:%d good:%v, want 77/true", store.id, store.good)
	}
	if err := svc.RateTranscription(context.Background(), 1001, 0, true); err == nil {
		t.Fatal("zero transcription id accepted")
	}
	unsupported := NewService(newFakeTranscriptionStore(), &fakeFileSource{}, "http://127.0.0.1", 0, zaptest.NewLogger(t))
	if err := unsupported.RateTranscription(context.Background(), 1001, 77, true); err == nil {
		t.Fatal("store without feedback capability accepted rating")
	}
}
