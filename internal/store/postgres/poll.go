package postgres

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/domain"
	"telesrv/internal/store/postgres/sqlcgen"
)

// This file implements the authoritative poll state (the polls / poll_votes tables, migration 0089):
//   - PollStore: create a poll on send, list getPollVotes;
//   - the private/channel message store's vote, close and read-path enrichment share this file's SQL helpers;
//   - validation and the viewer gate reuse domain.ValidatePollVote / ResolvePollResults, consistent with the memory implementation.
//
// options/correct_options/votes.options JSONB uniformly store a base64(option bytes) array
// (i.e. the natural form of json.Marshal([][]byte)).

// PollStore is the PostgreSQL implementation of store.PollStore.
type PollStore struct {
	db sqlcgen.DBTX
}

// NewPollStore creates a PollStore on top of a pgx pool (or transaction).
func NewPollStore(db sqlcgen.DBTX) *PollStore {
	return &PollStore{db: db}
}

func (s *PollStore) CreatePoll(ctx context.Context, def domain.PollDefinition) error {
	if def.ID == 0 || len(def.Options) == 0 {
		return domain.ErrPollInvalid
	}
	def.Answers = domain.NormalizePollAnswers(def.Options, def.Answers)
	options, err := json.Marshal(def.Options)
	if err != nil {
		return fmt.Errorf("marshal poll options: %w", err)
	}
	answerMetadata, err := json.Marshal(def.Answers)
	if err != nil {
		return fmt.Errorf("marshal poll answer metadata: %w", err)
	}
	correct, err := json.Marshal(def.CorrectOptions)
	if err != nil {
		return fmt.Errorf("marshal poll correct options: %w", err)
	}
	solutionEntities, err := encodeMessageEntities(def.SolutionEntities)
	if err != nil {
		return fmt.Errorf("marshal poll solution entities: %w", err)
	}
	solutionMedia := "{}"
	if def.SolutionMedia != nil {
		raw, err := json.Marshal(def.SolutionMedia)
		if err != nil {
			return fmt.Errorf("marshal poll solution media: %w", err)
		}
		solutionMedia = string(raw)
	}
	if _, err := s.db.Exec(ctx, `
INSERT INTO polls (
  poll_id, creator_user_id, multiple_choice, quiz, open_answers, public_voters, revoting_disabled, hide_results,
  closed, close_period, close_date, options, correct_options, solution, solution_entities, solution_media, answer_metadata
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)`,
		def.ID, def.CreatorUserID, def.MultipleChoice, def.Quiz, def.OpenAnswers, def.PublicVoters, def.RevotingDisabled, def.HideResultsUntilClose,
		def.Closed, int32(def.ClosePeriod), int32(def.CloseDate), options, correct, def.Solution, solutionEntities, solutionMedia, answerMetadata,
	); err != nil {
		return fmt.Errorf("insert poll: %w", err)
	}
	return nil
}

func (s *PollStore) GetPollDefinition(ctx context.Context, pollID int64) (domain.PollDefinition, bool, error) {
	defs, err := loadPollDefinitions(ctx, s.db, []int64{pollID}, false)
	if err != nil {
		return domain.PollDefinition{}, false, err
	}
	def, ok := defs[pollID]
	return def, ok, nil
}

func (s *PollStore) ListPollVotes(ctx context.Context, req domain.PollVotesListRequest) (domain.PollVotesList, error) {
	if req.PollID == 0 || req.Limit <= 0 {
		return domain.PollVotesList{}, domain.ErrPollInvalid
	}
	defs, err := loadPollDefinitions(ctx, s.db, []int64{req.PollID}, false)
	if err != nil {
		return domain.PollVotesList{}, err
	}
	if _, ok := defs[req.PollID]; !ok {
		return domain.PollVotesList{}, domain.ErrPollNotFound
	}
	optionFilter := ""
	args := []any{req.PollID}
	if len(req.Option) > 0 {
		args = append(args, base64.StdEncoding.EncodeToString(req.Option))
		optionFilter = fmt.Sprintf("AND options ? $%d", len(args))
	}
	var count int
	if err := s.db.QueryRow(ctx, fmt.Sprintf(`
SELECT COUNT(*)::int FROM poll_votes WHERE poll_id = $1 %s`, optionFilter), args...).Scan(&count); err != nil {
		return domain.PollVotesList{}, fmt.Errorf("count poll votes: %w", err)
	}
	offsetFilter := ""
	if req.OffsetDate > 0 || req.OffsetUserID > 0 {
		args = append(args, int32(req.OffsetDate), req.OffsetUserID)
		offsetFilter = fmt.Sprintf("AND (vote_date, user_id) < ($%d, $%d)", len(args)-1, len(args))
	}
	args = append(args, int32(req.Limit+1))
	rows, err := s.db.Query(ctx, fmt.Sprintf(`
SELECT user_id, options::text, vote_date
FROM poll_votes
WHERE poll_id = $1 %s %s
ORDER BY vote_date DESC, user_id DESC
LIMIT $%d`, optionFilter, offsetFilter, len(args)), args...)
	if err != nil {
		return domain.PollVotesList{}, fmt.Errorf("list poll votes: %w", err)
	}
	defer rows.Close()
	out := domain.PollVotesList{Count: count}
	for rows.Next() {
		var userID int64
		var optionsJSON string
		var date int32
		if err := rows.Scan(&userID, &optionsJSON, &date); err != nil {
			return domain.PollVotesList{}, fmt.Errorf("scan poll vote: %w", err)
		}
		options, err := decodePollOptions(optionsJSON)
		if err != nil {
			return domain.PollVotesList{}, err
		}
		out.Votes = append(out.Votes, domain.PollVote{PollID: req.PollID, UserID: userID, Options: options, Date: int(date)})
	}
	if err := rows.Err(); err != nil {
		return domain.PollVotesList{}, fmt.Errorf("iterate poll votes: %w", err)
	}
	if len(out.Votes) > req.Limit {
		out.Votes = out.Votes[:req.Limit]
		out.HasMore = true
	}
	return out, nil
}

// AddPollOption appends an answer (option key + display metadata/author) to an open-answers poll definition.
func (s *PollStore) AddPollOption(ctx context.Context, pollID int64, answer domain.MessagePollAnswer, date int) (domain.PollDefinition, error) {
	return s.updateOpenAnswerOptions(ctx, pollID, nil, answer, date, true)
}

// RemovePollOption removes an option from an open-answers poll definition and
// records the resulting vote/retract events for every affected voter.
func (s *PollStore) RemovePollOption(ctx context.Context, pollID int64, option []byte, date int) (domain.PollDefinition, error) {
	return s.updateOpenAnswerOptions(ctx, pollID, option, domain.MessagePollAnswer{}, date, false)
}

func (s *PollStore) updateOpenAnswerOptions(ctx context.Context, pollID int64, option []byte, answer domain.MessagePollAnswer, date int, add bool) (domain.PollDefinition, error) {
	if pollID == 0 || (!add && len(option) == 0) || (add && option == nil && answer.Option == nil) {
		return domain.PollDefinition{}, domain.ErrPollInvalid
	}
	now := date
	if now <= 0 {
		now = int(time.Now().Unix())
	}
	var out domain.PollDefinition
	err := withTx(ctx, s.db, "update poll open options", func(tx pgx.Tx) error {
		defs, err := loadPollDefinitions(ctx, tx, []int64{pollID}, true)
		if err != nil {
			return err
		}
		def, ok := defs[pollID]
		if !ok {
			return domain.ErrPollNotFound
		}
		if !def.OpenAnswers {
			return domain.ErrPollInvalid
		}
		if def.ClosedAt(now) {
			return domain.ErrPollClosed
		}
		if add {
			if len(answer.Option) == 0 {
				answer.Option = domain.NextOpenPollOption(def.Options)
			}
			option = answer.Option
			if len(option) == 0 || len(option) > 255 || def.HasOption(option) || len(def.Options) >= domain.MaxPollAnswers {
				return domain.ErrPollOptionInvalid
			}
			if answer.Date == 0 {
				answer.Date = now
			}
			def.Options = append(append([][]byte(nil), def.Options...), append([]byte(nil), option...))
			def.Answers = domain.NormalizePollAnswers(def.Options, def.Answers)
			answer.Option = append([]byte(nil), option...)
			def.Answers[len(def.Answers)-1] = domain.CloneMessagePollAnswer(answer)
		} else {
			found := false
			options := make([][]byte, 0, len(def.Options))
			for _, existing := range def.Options {
				if string(existing) == string(option) {
					found = true
					continue
				}
				options = append(options, existing)
			}
			if !found {
				return domain.ErrPollOptionInvalid
			}
			if len(options) < domain.MinPollAnswers {
				return domain.ErrPollOptionInvalid
			}
			def.Options = options
			def.Answers = domain.NormalizePollAnswers(def.Options, def.Answers)
		}
		encoded, err := json.Marshal(def.Options)
		if err != nil {
			return fmt.Errorf("marshal poll options: %w", err)
		}
		encodedAnswers, err := json.Marshal(def.Answers)
		if err != nil {
			return fmt.Errorf("marshal poll answer metadata: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE polls SET options = $2, answer_metadata = $3 WHERE poll_id = $1`, pollID, encoded, encodedAnswers); err != nil {
			return fmt.Errorf("update poll open options: %w", err)
		}
		if !add {
			encodedOption := base64.StdEncoding.EncodeToString(option)
			rows, err := tx.Query(ctx, `
SELECT user_id, options::text
FROM poll_votes
WHERE poll_id = $1 AND options ? $2
FOR UPDATE`, pollID, encodedOption)
			if err != nil {
				return fmt.Errorf("load poll votes for removed option: %w", err)
			}
			var keptUsers []int64
			var keptOptions []string
			var retractUsers []int64
			for rows.Next() {
				var userID int64
				var raw string
				if err := rows.Scan(&userID, &raw); err != nil {
					rows.Close()
					return fmt.Errorf("scan poll vote for removed option: %w", err)
				}
				existing, err := decodePollOptions(raw)
				if err != nil {
					rows.Close()
					return err
				}
				kept := make([][]byte, 0, len(existing))
				for _, chosen := range existing {
					if string(chosen) != string(option) {
						kept = append(kept, chosen)
					}
				}
				if len(kept) == len(existing) {
					continue
				}
				if len(kept) == 0 {
					retractUsers = append(retractUsers, userID)
					continue
				}
				encoded, err := json.Marshal(kept)
				if err != nil {
					rows.Close()
					return fmt.Errorf("marshal kept poll vote options: %w", err)
				}
				keptUsers = append(keptUsers, userID)
				keptOptions = append(keptOptions, string(encoded))
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return fmt.Errorf("iterate poll votes for removed option: %w", err)
			}
			rows.Close()
			if len(keptUsers) > 0 {
				if _, err := tx.Exec(ctx, `
UPDATE poll_votes p
SET options = v.options::jsonb, vote_date = $4
FROM unnest($2::bigint[], $3::text[]) AS v(user_id, options)
WHERE p.poll_id = $1 AND p.user_id = v.user_id`, pollID, keptUsers, keptOptions, int32(now)); err != nil {
					return fmt.Errorf("update poll votes for removed option: %w", err)
				}
				if _, err := tx.Exec(ctx, `
INSERT INTO poll_vote_events (poll_id, user_id, event_type, event_date)
SELECT $1, user_id, $4, $3
FROM unnest($2::bigint[]) AS user_id`, pollID, keptUsers, int32(now), string(domain.PollVoteEventVote)); err != nil {
					return fmt.Errorf("insert poll vote events for removed option: %w", err)
				}
			}
			if len(retractUsers) > 0 {
				if _, err := tx.Exec(ctx, `
DELETE FROM poll_votes
WHERE poll_id = $1 AND user_id = ANY($2::bigint[])`, pollID, retractUsers); err != nil {
					return fmt.Errorf("delete poll votes for removed option: %w", err)
				}
				if _, err := tx.Exec(ctx, `
INSERT INTO poll_vote_events (poll_id, user_id, event_type, event_date)
SELECT $1, user_id, $4, $3
FROM unnest($2::bigint[]) AS user_id`, pollID, retractUsers, int32(now), string(domain.PollVoteEventRetract)); err != nil {
					return fmt.Errorf("insert poll vote retract events for removed option: %w", err)
				}
			}
		}
		out = def
		return nil
	})
	if err != nil {
		return domain.PollDefinition{}, err
	}
	return out, nil
}

// loadPollDefinitions loads authoritative definitions in bulk; locks rows when forUpdate (used by the vote/close transactions).
func loadPollDefinitions(ctx context.Context, db sqlcgen.DBTX, pollIDs []int64, forUpdate bool) (map[int64]domain.PollDefinition, error) {
	if len(pollIDs) == 0 {
		return map[int64]domain.PollDefinition{}, nil
	}
	suffix := ""
	if forUpdate {
		suffix = " FOR UPDATE"
	}
	rows, err := db.Query(ctx, `
SELECT poll_id, creator_user_id, multiple_choice, quiz, open_answers, public_voters, revoting_disabled, hide_results,
       closed, close_period, close_date, options::text, correct_options::text, solution, solution_entities::text, solution_media::text, answer_metadata::text
FROM polls
WHERE poll_id = ANY($1)`+suffix, pollIDs)
	if err != nil {
		return nil, fmt.Errorf("load poll definitions: %w", err)
	}
	defer rows.Close()
	out := make(map[int64]domain.PollDefinition, len(pollIDs))
	for rows.Next() {
		var def domain.PollDefinition
		var closePeriod, closeDate int32
		var optionsJSON, correctJSON, solutionEntitiesJSON, solutionMediaJSON, answerMetadataJSON string
		if err := rows.Scan(&def.ID, &def.CreatorUserID, &def.MultipleChoice, &def.Quiz, &def.OpenAnswers, &def.PublicVoters, &def.RevotingDisabled, &def.HideResultsUntilClose,
			&def.Closed, &closePeriod, &closeDate, &optionsJSON, &correctJSON, &def.Solution, &solutionEntitiesJSON, &solutionMediaJSON, &answerMetadataJSON); err != nil {
			return nil, fmt.Errorf("scan poll definition: %w", err)
		}
		def.ClosePeriod = int(closePeriod)
		def.CloseDate = int(closeDate)
		if def.Options, err = decodePollOptions(optionsJSON); err != nil {
			return nil, err
		}
		if def.Answers, err = decodePollAnswers(answerMetadataJSON); err != nil {
			return nil, err
		}
		def.Answers = domain.NormalizePollAnswers(def.Options, def.Answers)
		if def.CorrectOptions, err = decodePollOptions(correctJSON); err != nil {
			return nil, err
		}
		if def.SolutionEntities, err = decodeMessageEntities(solutionEntitiesJSON); err != nil {
			return nil, fmt.Errorf("decode poll solution entities: %w", err)
		}
		if solutionMediaJSON != "" && solutionMediaJSON != "{}" && solutionMediaJSON != "null" {
			var media domain.MessageMedia
			if err := json.Unmarshal([]byte(solutionMediaJSON), &media); err != nil {
				return nil, fmt.Errorf("decode poll solution media: %w", err)
			}
			if !media.IsZero() {
				def.SolutionMedia = &media
			}
		}
		out[def.ID] = def
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate poll definitions: %w", err)
	}
	return out, nil
}

// applyPollVote performs one vote inside the caller's transaction (validation + upsert/vote-retraction delete).
// The def passed in must already be locked with FOR UPDATE to avoid concurrent double voting in a quiz.
func applyPollVote(ctx context.Context, db sqlcgen.DBTX, def domain.PollDefinition, userID int64, options [][]byte, date int) error {
	var existingJSON *string
	err := db.QueryRow(ctx, `
SELECT options::text FROM poll_votes WHERE poll_id = $1 AND user_id = $2 FOR UPDATE`, def.ID, userID).Scan(&existingJSON)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("load existing poll vote: %w", err)
	}
	var existing [][]byte
	if existingJSON != nil {
		if existing, err = decodePollOptions(*existingJSON); err != nil {
			return err
		}
	}
	if err := domain.ValidatePollVote(def, existing, options, date); err != nil {
		return err
	}
	if len(options) == 0 {
		if _, err := db.Exec(ctx, `DELETE FROM poll_votes WHERE poll_id = $1 AND user_id = $2`, def.ID, userID); err != nil {
			return fmt.Errorf("delete poll vote: %w", err)
		}
		if len(existing) > 0 {
			if _, err := db.Exec(ctx, `
INSERT INTO poll_vote_events (poll_id, user_id, event_type, event_date)
VALUES ($1, $2, $3, $4)`, def.ID, userID, string(domain.PollVoteEventRetract), int32(date)); err != nil {
				return fmt.Errorf("insert poll vote retract event: %w", err)
			}
		}
		return nil
	}
	encoded, err := json.Marshal(options)
	if err != nil {
		return fmt.Errorf("marshal poll vote options: %w", err)
	}
	if _, err := db.Exec(ctx, `
INSERT INTO poll_votes (poll_id, user_id, options, vote_date)
VALUES ($1, $2, $3, $4)
ON CONFLICT (poll_id, user_id)
DO UPDATE SET options = EXCLUDED.options, vote_date = EXCLUDED.vote_date`, def.ID, userID, encoded, int32(date)); err != nil {
		return fmt.Errorf("upsert poll vote: %w", err)
	}
	if domain.PollOptionsEqual(existing, options) {
		return nil
	}
	if _, err := db.Exec(ctx, `
INSERT INTO poll_vote_events (poll_id, user_id, event_type, event_date)
VALUES ($1, $2, $3, $4)`, def.ID, userID, string(domain.PollVoteEventVote), int32(date)); err != nil {
		return fmt.Errorf("insert poll vote event: %w", err)
	}
	return nil
}

// closePollAsCreator closes a poll (idempotent); returns ErrPollNotCreator for non-creators.
func closePollAsCreator(ctx context.Context, db sqlcgen.DBTX, def domain.PollDefinition, byUserID int64) error {
	if def.CreatorUserID != byUserID {
		return domain.ErrPollNotCreator
	}
	if _, err := db.Exec(ctx, `UPDATE polls SET closed = TRUE WHERE poll_id = $1`, def.ID); err != nil {
		return fmt.Errorf("close poll: %w", err)
	}
	return nil
}

// pollViewerAggregates computes the viewer's raw aggregates in bulk (counts/total/recent/viewer options).
func pollViewerAggregates(ctx context.Context, db sqlcgen.DBTX, viewerUserID int64, pollIDs []int64) (map[int64]domain.PollAggregates, error) {
	out := make(map[int64]domain.PollAggregates, len(pollIDs))
	if len(pollIDs) == 0 {
		return out, nil
	}
	ensure := func(pollID int64) domain.PollAggregates {
		agg, ok := out[pollID]
		if !ok {
			agg = domain.PollAggregates{Counts: make(map[string]int)}
		}
		return agg
	}
	counts, err := db.Query(ctx, `
SELECT poll_id, opt, COUNT(*)::int
FROM poll_votes, LATERAL jsonb_array_elements_text(options) AS opt
WHERE poll_id = ANY($1)
GROUP BY poll_id, opt`, pollIDs)
	if err != nil {
		return nil, fmt.Errorf("aggregate poll counts: %w", err)
	}
	for counts.Next() {
		var pollID int64
		var encoded string
		var count int32
		if err := counts.Scan(&pollID, &encoded, &count); err != nil {
			counts.Close()
			return nil, fmt.Errorf("scan poll count: %w", err)
		}
		option, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			counts.Close()
			return nil, fmt.Errorf("decode poll count option: %w", err)
		}
		agg := ensure(pollID)
		agg.Counts[string(option)] = int(count)
		out[pollID] = agg
	}
	if err := counts.Err(); err != nil {
		counts.Close()
		return nil, fmt.Errorf("iterate poll counts: %w", err)
	}
	counts.Close()

	totals, err := db.Query(ctx, `
SELECT poll_id, COUNT(*)::int FROM poll_votes WHERE poll_id = ANY($1) GROUP BY poll_id`, pollIDs)
	if err != nil {
		return nil, fmt.Errorf("aggregate poll totals: %w", err)
	}
	for totals.Next() {
		var pollID int64
		var total int32
		if err := totals.Scan(&pollID, &total); err != nil {
			totals.Close()
			return nil, fmt.Errorf("scan poll total: %w", err)
		}
		agg := ensure(pollID)
		agg.TotalVoters = int(total)
		out[pollID] = agg
	}
	if err := totals.Err(); err != nil {
		totals.Close()
		return nil, fmt.Errorf("iterate poll totals: %w", err)
	}
	totals.Close()

	recent, err := db.Query(ctx, `
SELECT poll_id, user_id
FROM (
    SELECT poll_id, user_id,
           row_number() OVER (PARTITION BY poll_id ORDER BY vote_date DESC, user_id DESC) AS rn
    FROM poll_votes
    WHERE poll_id = ANY($1)
) ranked
WHERE rn <= $2
ORDER BY poll_id, rn`, pollIDs, int32(domain.MaxPollRecentVoters))
	if err != nil {
		return nil, fmt.Errorf("aggregate poll recent voters: %w", err)
	}
	for recent.Next() {
		var pollID, userID int64
		if err := recent.Scan(&pollID, &userID); err != nil {
			recent.Close()
			return nil, fmt.Errorf("scan poll recent voter: %w", err)
		}
		agg := ensure(pollID)
		agg.RecentVoters = append(agg.RecentVoters, userID)
		out[pollID] = agg
	}
	if err := recent.Err(); err != nil {
		recent.Close()
		return nil, fmt.Errorf("iterate poll recent voters: %w", err)
	}
	recent.Close()

	if viewerUserID != 0 {
		viewer, err := db.Query(ctx, `
SELECT poll_id, options::text FROM poll_votes WHERE poll_id = ANY($1) AND user_id = $2`, pollIDs, viewerUserID)
		if err != nil {
			return nil, fmt.Errorf("load viewer poll votes: %w", err)
		}
		for viewer.Next() {
			var pollID int64
			var optionsJSON string
			if err := viewer.Scan(&pollID, &optionsJSON); err != nil {
				viewer.Close()
				return nil, fmt.Errorf("scan viewer poll vote: %w", err)
			}
			options, err := decodePollOptions(optionsJSON)
			if err != nil {
				viewer.Close()
				return nil, err
			}
			agg := ensure(pollID)
			agg.ViewerOptions = options
			out[pollID] = agg
		}
		if err := viewer.Err(); err != nil {
			viewer.Close()
			return nil, fmt.Errorf("iterate viewer poll votes: %w", err)
		}
		viewer.Close()
	}
	return out, nil
}

// pollMediaRef marks a poll media to enrich together with its viewer (box owner for private chats, request viewer for channels).
type pollMediaRef struct {
	media  *domain.MessageMedia
	viewer int64
}

// enrichPollMediaRefs is the postgres read paths' unified poll enrichment:
// viewer options are loaded grouped by (viewer), while counts/total/recent/definition are queried once.
func enrichPollMediaRefs(ctx context.Context, db sqlcgen.DBTX, refs []pollMediaRef) error {
	if len(refs) == 0 {
		return nil
	}
	now := int(time.Now().Unix())
	pollIDSet := make(map[int64]struct{}, len(refs))
	viewers := make(map[int64][]pollMediaRef)
	for _, ref := range refs {
		if ref.media == nil || ref.media.Kind != domain.MessageMediaKindPoll || ref.media.Poll == nil || ref.media.Poll.ID == 0 {
			continue
		}
		pollIDSet[ref.media.Poll.ID] = struct{}{}
		viewers[ref.viewer] = append(viewers[ref.viewer], ref)
	}
	if len(pollIDSet) == 0 {
		return nil
	}
	pollIDs := make([]int64, 0, len(pollIDSet))
	for id := range pollIDSet {
		pollIDs = append(pollIDs, id)
	}
	defs, err := loadPollDefinitions(ctx, db, pollIDs, false)
	if err != nil {
		return err
	}
	for viewer, group := range viewers {
		aggs, err := pollViewerAggregates(ctx, db, viewer, pollIDs)
		if err != nil {
			return err
		}
		for _, ref := range group {
			def, ok := defs[ref.media.Poll.ID]
			if !ok {
				continue
			}
			agg, ok := aggs[ref.media.Poll.ID]
			if !ok {
				agg = domain.PollAggregates{Counts: map[string]int{}}
			}
			results := domain.ResolvePollResults(def, agg, viewer, now)
			domain.ApplyPollState(ref.media.Poll, def, results, now)
		}
	}
	return nil
}

func decodePollOptions(raw string) ([][]byte, error) {
	if raw == "" || raw == "[]" || raw == "null" {
		return nil, nil
	}
	var out [][]byte
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("decode poll options: %w", err)
	}
	return out, nil
}

func decodePollAnswers(raw string) ([]domain.MessagePollAnswer, error) {
	if raw == "" || raw == "[]" || raw == "null" {
		return nil, nil
	}
	var out []domain.MessagePollAnswer
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("decode poll answer metadata: %w", err)
	}
	return out, nil
}

func (s *PollStore) GetPollVotesReadDate(ctx context.Context, userID int64, peer domain.Peer, topMsgID int) (int, error) {
	if userID == 0 || peer.ID == 0 {
		return 0, nil
	}
	var readUntil int32
	err := s.db.QueryRow(ctx, `
SELECT read_until FROM poll_vote_reads
WHERE user_id = $1 AND peer_type = $2 AND peer_id = $3 AND top_msg_id = $4`,
		userID, string(peer.Type), peer.ID, int32(topMsgID)).Scan(&readUntil)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil
		}
		return 0, fmt.Errorf("get poll votes read date: %w", err)
	}
	return int(readUntil), nil
}

func (s *PollStore) SetPollVotesReadDate(ctx context.Context, userID int64, peer domain.Peer, topMsgID, date int) error {
	if userID == 0 || peer.ID == 0 {
		return nil
	}
	if date < 0 {
		date = 0
	}
	return withTx(ctx, s.db, "set poll votes read date", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
			"poll-vote-reads:"+strconv.FormatInt(userID, 10)); err != nil {
			return fmt.Errorf("lock poll votes read dates: %w", err)
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO poll_vote_reads (user_id, peer_type, peer_id, top_msg_id, read_until)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (user_id, peer_type, peer_id, top_msg_id) DO UPDATE SET
    read_until = GREATEST(poll_vote_reads.read_until, EXCLUDED.read_until),
    updated_at = now()`,
			userID, string(peer.Type), peer.ID, int32(topMsgID), int32(date)); err != nil {
			return fmt.Errorf("set poll votes read date: %w", err)
		}
		if _, err := tx.Exec(ctx, `
DELETE FROM poll_vote_reads
WHERE user_id = $1
  AND (peer_type, peer_id, top_msg_id) IN (
    SELECT peer_type, peer_id, top_msg_id FROM poll_vote_reads
    WHERE user_id = $1
    ORDER BY updated_at DESC, read_until DESC, peer_type DESC, peer_id DESC, top_msg_id DESC
    OFFSET $2
  )`, userID, domain.MaxPollVoteReadStatesPerUser); err != nil {
			return fmt.Errorf("prune poll votes read dates: %w", err)
		}
		return nil
	})
}

func (s *PollStore) PollVoteCountAfter(ctx context.Context, pollIDs []int64, after int) (map[int64]int, error) {
	out := make(map[int64]int, len(pollIDs))
	if len(pollIDs) == 0 {
		return out, nil
	}
	rows, err := s.db.Query(ctx, `
SELECT poll_id, COUNT(*)::int
FROM poll_votes
WHERE poll_id = ANY($1) AND vote_date > $2
GROUP BY poll_id`, pollIDs, int32(after))
	if err != nil {
		return nil, fmt.Errorf("count unread poll votes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var pollID int64
		var count int32
		if err := rows.Scan(&pollID, &count); err != nil {
			return nil, fmt.Errorf("scan unread poll votes: %w", err)
		}
		if count > 0 {
			out[pollID] = int(count)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate unread poll votes: %w", err)
	}
	return out, nil
}
