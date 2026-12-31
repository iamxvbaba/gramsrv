package memory

import (
	"context"
	"sync"
	"time"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// MessageTranscriptionStore is the in-memory store.TranscriptionStore and
// store.TranscriptionFeedbackStore used by tests and the memory/dev backend.
type MessageTranscriptionStore struct {
	mu   sync.Mutex
	rows map[int64]domain.MessageTranscription
}

func NewMessageTranscriptionStore() *MessageTranscriptionStore {
	return &MessageTranscriptionStore{rows: make(map[int64]domain.MessageTranscription)}
}

var (
	_ store.TranscriptionStore         = (*MessageTranscriptionStore)(nil)
	_ store.TranscriptionFeedbackStore = (*MessageTranscriptionStore)(nil)
)

func cloneMessageTranscription(row domain.MessageTranscription) domain.MessageTranscription {
	if row.FeedbackGood != nil {
		v := *row.FeedbackGood
		row.FeedbackGood = &v
	}
	row.Timestamps = append([]domain.TranscriptionTimestamp{}, row.Timestamps...)
	return row
}

func (s *MessageTranscriptionStore) GetTranscription(_ context.Context, documentID int64) (domain.MessageTranscription, bool, error) {
	if s == nil || documentID <= 0 {
		return domain.MessageTranscription{}, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.rows[documentID]
	if !ok {
		return domain.MessageTranscription{}, false, nil
	}
	return cloneMessageTranscription(row), true, nil
}

func (s *MessageTranscriptionStore) CreateTranscriptionPending(_ context.Context, req domain.PendingTranscriptionRequest) (domain.MessageTranscription, bool, error) {
	if s == nil || req.DocumentID <= 0 || req.TranscriptionID <= 0 {
		return domain.MessageTranscription{}, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.rows[req.DocumentID]; ok {
		return domain.MessageTranscription{}, false, nil
	}
	now := time.Now().UTC()
	row := domain.MessageTranscription{
		DocumentID:      req.DocumentID,
		TranscriptionID: req.TranscriptionID,
		Status:          domain.TranscriptionStatusPending,
		RequestedBy:     req.RequestedBy,
		Peer:            req.Peer,
		MsgID:           req.MsgID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	s.rows[req.DocumentID] = row
	return cloneMessageTranscription(row), true, nil
}

func (s *MessageTranscriptionStore) ResetTranscriptionPending(_ context.Context, req domain.PendingTranscriptionRequest) (domain.MessageTranscription, bool, error) {
	if s == nil || req.DocumentID <= 0 || req.TranscriptionID <= 0 {
		return domain.MessageTranscription{}, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.rows[req.DocumentID]
	if !ok || row.Status != domain.TranscriptionStatusFailed {
		return domain.MessageTranscription{}, false, nil
	}
	row.Status = domain.TranscriptionStatusPending
	row.TranscriptionID = req.TranscriptionID
	row.RequestedBy = req.RequestedBy
	row.Peer = req.Peer
	row.MsgID = req.MsgID
	row.Failure = ""
	row.Timestamps = nil
	row.UpdatedAt = time.Now().UTC()
	s.rows[req.DocumentID] = row
	return cloneMessageTranscription(row), true, nil
}

func (s *MessageTranscriptionStore) MarkTranscriptionDone(_ context.Context, documentID int64, text string, timestamps []domain.TranscriptionTimestamp) error {
	if s == nil || documentID <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.rows[documentID]
	if !ok {
		return nil
	}
	row.Status = domain.TranscriptionStatusDone
	row.Text = text
	row.Timestamps = append([]domain.TranscriptionTimestamp{}, timestamps...)
	row.Failure = ""
	row.UpdatedAt = time.Now().UTC()
	s.rows[documentID] = row
	return nil
}

func (s *MessageTranscriptionStore) MarkTranscriptionFailed(_ context.Context, documentID int64, failure string) error {
	if s == nil || documentID <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok := s.rows[documentID]
	if !ok || row.Status == domain.TranscriptionStatusDone {
		return nil
	}
	row.Status = domain.TranscriptionStatusFailed
	row.Failure = failure
	row.UpdatedAt = time.Now().UTC()
	s.rows[documentID] = row
	return nil
}

func (s *MessageTranscriptionStore) RateTranscription(_ context.Context, transcriptionID int64, good bool) (bool, error) {
	if s == nil || transcriptionID <= 0 {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for documentID, row := range s.rows {
		if row.Status != domain.TranscriptionStatusDone || row.TranscriptionID != transcriptionID {
			continue
		}
		v := good
		row.FeedbackGood = &v
		row.UpdatedAt = time.Now().UTC()
		s.rows[documentID] = row
		return true, nil
	}
	return false, nil
}
