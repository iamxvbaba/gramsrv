package transcription

import (
	"context"
	"testing"

	"go.uber.org/zap/zaptest"

	"telesrv/internal/domain"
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
	ctx := context.Background()
	fake := newFakeTranscriptionStore()
	row, created, err := fake.CreateTranscriptionPending(ctx, domain.PendingTranscriptionRequest{
		DocumentID: 555, TranscriptionID: 77, RequestedBy: 1001,
		Peer: domain.Peer{Type: domain.PeerTypeUser, ID: 1002}, MsgID: 7,
	})
	if err != nil || !created || row.DocumentID != 555 {
		t.Fatalf("create pending row = %+v created=%v err=%v", row, created, err)
	}
	if err := fake.MarkTranscriptionDone(ctx, 555, "hello", nil); err != nil {
		t.Fatalf("mark done: %v", err)
	}
	store := &feedbackStore{fakeTranscriptionStore: fake}
	svc := NewService(store, &fakeFileSource{}, "http://127.0.0.1", 0, zaptest.NewLogger(t))
	if err := svc.RateTranscription(ctx, 1001, 555, 77, true); err != nil {
		t.Fatalf("RateTranscription: %v", err)
	}
	if store.id != 77 || !store.good {
		t.Fatalf("rated = id:%d good:%v, want 77/true", store.id, store.good)
	}
	store.id = 0
	if err := svc.RateTranscription(ctx, 1001, 555, 78, true); err == nil {
		t.Fatal("mismatched transcription id accepted")
	}
	if store.id != 0 {
		t.Fatalf("feedback persisted for mismatched transcription id: %d", store.id)
	}
	if err := svc.RateTranscription(ctx, 1001, 0, 77, true); err == nil {
		t.Fatal("zero document id accepted")
	}
	if err := svc.RateTranscription(ctx, 1001, 555, 0, true); err == nil {
		t.Fatal("zero transcription id accepted")
	}
	unsupported := NewService(newFakeTranscriptionStore(), &fakeFileSource{}, "http://127.0.0.1", 0, zaptest.NewLogger(t))
	if err := unsupported.RateTranscription(ctx, 1001, 555, 77, true); err == nil {
		t.Fatal("store without feedback capability accepted rating")
	}
}
