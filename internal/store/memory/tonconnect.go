package memory

import (
	"context"
	"sort"
	"sync"

	"telesrv/internal/domain"
	"telesrv/internal/store"
)

// TonConnectStore is the in-memory store.TonConnectStore.
type TonConnectStore struct {
	mu            sync.Mutex
	nextSessionID int64
	sessions      map[int64]*domain.TonConnectSession
	requests      map[int64][]*domain.TonConnectRequest
}

var _ store.TonConnectStore = (*TonConnectStore)(nil)

func NewTonConnectStore() *TonConnectStore {
	return &TonConnectStore{
		sessions: map[int64]*domain.TonConnectSession{},
		requests: map[int64][]*domain.TonConnectRequest{},
	}
}

func cloneSession(s domain.TonConnectSession) domain.TonConnectSession {
	s.Nonce = append([]byte(nil), s.Nonce...)
	s.Challenge = append([]byte(nil), s.Challenge...)
	s.PublicKey = append([]byte(nil), s.PublicKey...)
	return s
}

func cloneRequest(r domain.TonConnectRequest) domain.TonConnectRequest {
	r.Body = append([]byte(nil), r.Body...)
	r.ChallengeAnswer = append([]byte(nil), r.ChallengeAnswer...)
	r.Response = append([]byte(nil), r.Response...)
	return r
}

func (s *TonConnectStore) CreateSession(_ context.Context, session domain.TonConnectSession) (domain.TonConnectSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, existing := range s.sessions {
		if existing.UserID == session.UserID {
			count++
		}
	}
	if count >= domain.MaxTonConnectSessions {
		return domain.TonConnectSession{}, domain.ErrTonConnectInputInvalid
	}
	s.nextSessionID++
	session.ID = s.nextSessionID
	s.sessions[session.ID] = &session
	return cloneSession(session), nil
}

func (s *TonConnectStore) Session(_ context.Context, userID, sessionID int64) (domain.TonConnectSession, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[sessionID]
	if !ok || session.UserID != userID {
		return domain.TonConnectSession{}, false, nil
	}
	return cloneSession(*session), true, nil
}

func (s *TonConnectStore) Sessions(_ context.Context, userID int64) ([]domain.TonConnectSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]domain.TonConnectSession, 0)
	for _, session := range s.sessions {
		if session.UserID == userID {
			out = append(out, cloneSession(*session))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

func (s *TonConnectStore) UpdateSession(_ context.Context, session domain.TonConnectSession) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.sessions[session.ID]
	if !ok || existing.UserID != session.UserID {
		return domain.ErrTonConnectSessionNotFound
	}
	updated := session
	s.sessions[session.ID] = &updated
	return nil
}

func (s *TonConnectStore) NextEventID(_ context.Context, userID, sessionID int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[sessionID]
	if !ok || session.UserID != userID {
		return 0, domain.ErrTonConnectSessionNotFound
	}
	session.EventID++
	return session.EventID, nil
}

func (s *TonConnectStore) EnqueueRequest(_ context.Context, request domain.TonConnectRequest) (domain.TonConnectRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.sessions[request.SessionID]; !ok {
		return domain.TonConnectRequest{}, domain.ErrTonConnectSessionNotFound
	}
	list := s.requests[request.SessionID]
	if len(list) >= domain.MaxTonConnectRequests {
		return domain.TonConnectRequest{}, domain.ErrTonConnectInputInvalid
	}
	request.MsgID = len(list) + 1
	request.State = domain.TonConnectRequestPending
	stored := request
	list = append(list, &stored)
	s.requests[request.SessionID] = list
	return cloneRequest(stored), nil
}

func (s *TonConnectStore) Requests(_ context.Context, userID, sessionID int64) ([]domain.TonConnectRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[sessionID]
	if !ok || session.UserID != userID {
		return nil, domain.ErrTonConnectSessionNotFound
	}
	list := s.requests[sessionID]
	out := make([]domain.TonConnectRequest, 0, len(list))
	for _, request := range list {
		out = append(out, cloneRequest(*request))
	}
	return out, nil
}

func (s *TonConnectStore) RequestsBySession(_ context.Context, sessionID int64) ([]domain.TonConnectRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.sessions[sessionID]; !ok {
		return nil, domain.ErrTonConnectSessionNotFound
	}
	list := s.requests[sessionID]
	out := make([]domain.TonConnectRequest, 0, len(list))
	for _, request := range list {
		out = append(out, cloneRequest(*request))
	}
	return out, nil
}

func (s *TonConnectStore) ClaimRequest(_ context.Context, userID, sessionID int64, msgID int, answer []byte, declined bool) (domain.TonConnectRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[sessionID]
	if !ok || session.UserID != userID {
		return domain.TonConnectRequest{}, domain.ErrTonConnectSessionNotFound
	}
	request := findRequest(s.requests[sessionID], msgID)
	if request == nil {
		return domain.TonConnectRequest{}, domain.ErrTonConnectRequestNotFound
	}
	request.ChallengeAnswer = append([]byte(nil), answer...)
	if declined {
		request.State = domain.TonConnectRequestDeclined
	} else {
		request.State = domain.TonConnectRequestClaimed
	}
	return cloneRequest(*request), nil
}

func (s *TonConnectStore) SubmitResponse(_ context.Context, userID, sessionID int64, msgID int, body []byte) (domain.TonConnectRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[sessionID]
	if !ok || session.UserID != userID {
		return domain.TonConnectRequest{}, domain.ErrTonConnectSessionNotFound
	}
	request := findRequest(s.requests[sessionID], msgID)
	if request == nil {
		return domain.TonConnectRequest{}, domain.ErrTonConnectRequestNotFound
	}
	request.Response = append([]byte(nil), body...)
	request.State = domain.TonConnectRequestResponded
	return cloneRequest(*request), nil
}

func findRequest(list []*domain.TonConnectRequest, msgID int) *domain.TonConnectRequest {
	for _, request := range list {
		if request.MsgID == msgID {
			return request
		}
	}
	return nil
}
