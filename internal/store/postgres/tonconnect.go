package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/domain"
	"telesrv/internal/store"
	"telesrv/internal/store/postgres/sqlcgen"
)

// TonConnectStore implements store.TonConnectStore durably, so a wallet session
// survives a server restart instead of forcing the user to reconnect.
type TonConnectStore struct {
	db sqlcgen.DBTX
}

var _ store.TonConnectStore = (*TonConnectStore)(nil)

func NewTonConnectStore(db sqlcgen.DBTX) *TonConnectStore {
	return &TonConnectStore{db: db}
}

const tonConnectSessionColumns = `id,user_id,dapp_client_id,token,client_id,nonce,manifest_url,manifest_name,manifest_icon_url,manifest_error,pending,closing,closed,event_id,challenge,public_key,address,date`

// nonNil keeps an absent byte slice as an empty value rather than SQL NULL, so
// the NOT NULL columns never reject a session that has no nonce yet.
func nonNil(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	return b
}

type tonConnectSessionScanner interface {
	Scan(dest ...any) error
}

func scanTonConnectSession(row tonConnectSessionScanner) (domain.TonConnectSession, error) {
	var session domain.TonConnectSession
	var challenge, publicKey []byte
	if err := row.Scan(&session.ID, &session.UserID, &session.DappClientID, &session.Token, &session.ClientID, &session.Nonce,
		&session.Manifest.URL, &session.Manifest.Name, &session.Manifest.IconURL, &session.ManifestError,
		&session.Pending, &session.Closing, &session.Closed, &session.EventID, &challenge, &publicKey, &session.Address,
		&session.Date); err != nil {
		return domain.TonConnectSession{}, err
	}
	session.Challenge = challenge
	session.PublicKey = publicKey
	return session, nil
}

func (s *TonConnectStore) CreateSession(ctx context.Context, session domain.TonConnectSession) (domain.TonConnectSession, error) {
	if s == nil || s.db == nil || session.UserID <= 0 || !domain.ValidTonConnectClientID(session.DappClientID) || session.Token == "" {
		return domain.TonConnectSession{}, domain.ErrTonConnectInputInvalid
	}
	var id int64
	ttlSeconds := int64(domain.TonConnectSessionTTL / time.Second)
	err := withTx(ctx, s.db, "create ton connect session", func(tx pgx.Tx) error {
		// Prune the user's closed and aged-out sessions so they stop counting
		// toward the quota (a closed session must not lock the user out forever).
		if _, err := tx.Exec(ctx, `DELETE FROM ton_connect_sessions
 WHERE user_id=$1 AND (closed OR date < now() - ($2 * interval '1 second'))`, session.UserID, ttlSeconds); err != nil {
			return err
		}
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM ton_connect_sessions WHERE user_id=$1 AND NOT closed`, session.UserID).Scan(&count); err != nil {
			return err
		}
		if count >= domain.MaxTonConnectSessions {
			return domain.ErrTonConnectInputInvalid
		}
		return tx.QueryRow(ctx, `INSERT INTO ton_connect_sessions
(user_id,dapp_client_id,token,client_id,nonce,manifest_url,manifest_name,manifest_icon_url,manifest_error,pending,closing,closed,event_id,challenge,public_key,address,date)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17) RETURNING id`,
			session.UserID, session.DappClientID, session.Token, session.ClientID, nonNil(session.Nonce),
			session.Manifest.URL, session.Manifest.Name, session.Manifest.IconURL, session.ManifestError,
			session.Pending, session.Closing, session.Closed, session.EventID,
			nonNil(session.Challenge), nonNil(session.PublicKey), session.Address, session.Date).Scan(&id)
	})
	if err != nil {
		return domain.TonConnectSession{}, err
	}
	session.ID = id
	return session, nil
}

// SessionByToken resolves the unguessable bridge capability. There is no user
// check: the token itself is the capability the dapp presents.
func (s *TonConnectStore) SessionByToken(ctx context.Context, token string) (domain.TonConnectSession, bool, error) {
	if s == nil || s.db == nil || token == "" {
		return domain.TonConnectSession{}, false, nil
	}
	session, err := scanTonConnectSession(s.db.QueryRow(ctx,
		`SELECT `+tonConnectSessionColumns+` FROM ton_connect_sessions WHERE token=$1`, token))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.TonConnectSession{}, false, nil
	}
	if err != nil {
		return domain.TonConnectSession{}, false, fmt.Errorf("load ton connect session by token: %w", err)
	}
	return session, true, nil
}

func (s *TonConnectStore) Session(ctx context.Context, userID, sessionID int64) (domain.TonConnectSession, bool, error) {
	if s == nil || s.db == nil {
		return domain.TonConnectSession{}, false, nil
	}
	session, err := scanTonConnectSession(s.db.QueryRow(ctx,
		`SELECT `+tonConnectSessionColumns+` FROM ton_connect_sessions WHERE id=$1 AND user_id=$2`, sessionID, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.TonConnectSession{}, false, nil
	}
	if err != nil {
		return domain.TonConnectSession{}, false, fmt.Errorf("load ton connect session: %w", err)
	}
	return session, true, nil
}

func (s *TonConnectStore) Sessions(ctx context.Context, userID int64) ([]domain.TonConnectSession, error) {
	if s == nil || s.db == nil || userID <= 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `SELECT `+tonConnectSessionColumns+` FROM ton_connect_sessions WHERE user_id=$1 ORDER BY id DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("list ton connect sessions: %w", err)
	}
	defer rows.Close()
	out := make([]domain.TonConnectSession, 0)
	for rows.Next() {
		session, err := scanTonConnectSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, session)
	}
	return out, rows.Err()
}

func (s *TonConnectStore) UpdateSession(ctx context.Context, session domain.TonConnectSession) error {
	if s == nil || s.db == nil || session.ID <= 0 {
		return domain.ErrTonConnectSessionNotFound
	}
	tag, err := s.db.Exec(ctx, `UPDATE ton_connect_sessions SET
client_id=$3,challenge=$4,public_key=$5,address=$6,pending=$7,closing=$8,closed=$9,event_id=$10,manifest_error=$11
WHERE id=$1 AND user_id=$2`,
		session.ID, session.UserID, session.ClientID, nonNil(session.Challenge), nonNil(session.PublicKey), session.Address,
		session.Pending, session.Closing, session.Closed, session.EventID, session.ManifestError)
	if err != nil {
		return fmt.Errorf("update ton connect session: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.ErrTonConnectSessionNotFound
	}
	return nil
}

func (s *TonConnectStore) NextEventID(ctx context.Context, userID, sessionID int64) (int64, error) {
	if s == nil || s.db == nil {
		return 0, domain.ErrTonConnectSessionNotFound
	}
	var eventID int64
	err := s.db.QueryRow(ctx,
		`UPDATE ton_connect_sessions SET event_id=event_id+1 WHERE id=$1 AND user_id=$2 RETURNING event_id`,
		sessionID, userID).Scan(&eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, domain.ErrTonConnectSessionNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("bump ton connect event id: %w", err)
	}
	return eventID, nil
}

const tonConnectRequestColumns = `session_id,msg_id,app_request_id,body,expires_at,topic,trace_id,state,challenge_answer,response,created_at`

func scanTonConnectRequest(row tonConnectSessionScanner) (domain.TonConnectRequest, error) {
	var request domain.TonConnectRequest
	var expires *time.Time
	if err := row.Scan(&request.SessionID, &request.MsgID, &request.AppRequestID, &request.Body, &expires,
		&request.Topic, &request.TraceID, &request.State, &request.ChallengeAnswer, &request.Response, &request.Created); err != nil {
		return domain.TonConnectRequest{}, err
	}
	if expires != nil {
		request.Expires = *expires
	}
	return request, nil
}

func (s *TonConnectStore) EnqueueRequest(ctx context.Context, request domain.TonConnectRequest) (domain.TonConnectRequest, error) {
	if s == nil || s.db == nil || request.SessionID <= 0 {
		return domain.TonConnectRequest{}, domain.ErrTonConnectSessionNotFound
	}
	err := withTx(ctx, s.db, "enqueue ton connect request", func(tx pgx.Tx) error {
		var closed bool
		if err := tx.QueryRow(ctx, `SELECT closed FROM ton_connect_sessions WHERE id=$1 FOR UPDATE`, request.SessionID).Scan(&closed); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return domain.ErrTonConnectSessionNotFound
			}
			return err
		}
		if closed {
			return domain.ErrTonConnectClosed
		}
		// Bound the stored queue: keep every pending request, at most
		// MaxTonConnectRequests answered ones.
		if _, err := tx.Exec(ctx, `DELETE FROM ton_connect_requests WHERE session_id=$1 AND state<>'pending' AND msg_id IN (
    SELECT msg_id FROM ton_connect_requests WHERE session_id=$1 AND state<>'pending' ORDER BY msg_id DESC OFFSET $2)`,
			request.SessionID, domain.MaxTonConnectRequests); err != nil {
			return err
		}
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM ton_connect_requests WHERE session_id=$1 AND state='pending'`, request.SessionID).Scan(&count); err != nil {
			return err
		}
		if count >= domain.MaxTonConnectRequests {
			return domain.ErrTonConnectInputInvalid
		}
		if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(msg_id),0)+1 FROM ton_connect_requests WHERE session_id=$1`, request.SessionID).Scan(&request.MsgID); err != nil {
			return err
		}
		request.State = domain.TonConnectRequestPending
		if request.Created.IsZero() {
			request.Created = time.Now().UTC()
		}
		var expires any
		if !request.Expires.IsZero() {
			expires = request.Expires
		}
		_, err := tx.Exec(ctx, `INSERT INTO ton_connect_requests
(session_id,msg_id,app_request_id,body,expires_at,topic,trace_id,state,challenge_answer,response,created_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
			request.SessionID, request.MsgID, request.AppRequestID, nonNil(request.Body), expires,
			request.Topic, request.TraceID, request.State, nonNil(request.ChallengeAnswer), nonNil(request.Response), request.Created)
		return err
	})
	if err != nil {
		return domain.TonConnectRequest{}, err
	}
	return request, nil
}

func (s *TonConnectStore) Requests(ctx context.Context, userID, sessionID int64) ([]domain.TonConnectRequest, error) {
	if _, found, err := s.Session(ctx, userID, sessionID); err != nil {
		return nil, err
	} else if !found {
		return nil, domain.ErrTonConnectSessionNotFound
	}
	return s.RequestsBySession(ctx, sessionID)
}

func (s *TonConnectStore) RequestsBySession(ctx context.Context, sessionID int64) ([]domain.TonConnectRequest, error) {
	if s == nil || s.db == nil || sessionID <= 0 {
		return nil, domain.ErrTonConnectSessionNotFound
	}
	rows, err := s.db.Query(ctx, `SELECT `+tonConnectRequestColumns+` FROM ton_connect_requests WHERE session_id=$1 ORDER BY msg_id`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("list ton connect requests: %w", err)
	}
	defer rows.Close()
	out := make([]domain.TonConnectRequest, 0)
	for rows.Next() {
		request, err := scanTonConnectRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, request)
	}
	return out, rows.Err()
}

func (s *TonConnectStore) ClaimRequest(ctx context.Context, userID, sessionID int64, msgID int, answer []byte, declined bool) (domain.TonConnectRequest, error) {
	state := domain.TonConnectRequestClaimed
	if declined {
		state = domain.TonConnectRequestDeclined
	}
	return s.mutateRequest(ctx, userID, sessionID, msgID, `challenge_answer=$3,state=$4`, answer, state)
}

func (s *TonConnectStore) SubmitResponse(ctx context.Context, userID, sessionID int64, msgID int, body []byte) (domain.TonConnectRequest, error) {
	return s.mutateRequest(ctx, userID, sessionID, msgID, `response=$3,state=$4`, body, domain.TonConnectRequestResponded)
}

func (s *TonConnectStore) mutateRequest(ctx context.Context, userID, sessionID int64, msgID int, set string, value []byte, state string) (domain.TonConnectRequest, error) {
	if s == nil || s.db == nil {
		return domain.TonConnectRequest{}, domain.ErrTonConnectRequestNotFound
	}
	if _, found, err := s.Session(ctx, userID, sessionID); err != nil {
		return domain.TonConnectRequest{}, err
	} else if !found {
		return domain.TonConnectRequest{}, domain.ErrTonConnectSessionNotFound
	}
	row := s.db.QueryRow(ctx, `UPDATE ton_connect_requests SET `+set+` WHERE session_id=$1 AND msg_id=$2 RETURNING `+tonConnectRequestColumns,
		sessionID, msgID, nonNil(value), state)
	request, err := scanTonConnectRequest(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.TonConnectRequest{}, domain.ErrTonConnectRequestNotFound
	}
	if err != nil {
		return domain.TonConnectRequest{}, fmt.Errorf("update ton connect request: %w", err)
	}
	return request, nil
}
