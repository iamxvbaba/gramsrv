package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"telesrv/internal/domain"
)

func TestPollOpenAnswerRemoveKeepsOtherSelectionsAndRecordsEventsPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	users := NewUserStore(pool)
	owner, err := users.Create(ctx, domain.User{AccessHash: 99701, Phone: "+1897" + randomSuffix(t) + "61", FirstName: "OpenPollOwner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	pollID := time.Now().UnixNano()
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM polls WHERE poll_id = $1", pollID)
		_, _ = pool.Exec(ctx, "DELETE FROM users WHERE id = $1", owner.ID)
	})
	polls := NewPollStore(pool)
	def := domain.PollDefinition{
		ID:             pollID,
		CreatorUserID:  owner.ID,
		Options:        [][]byte{[]byte("a"), []byte("b")},
		Answers:        []domain.MessagePollAnswer{{Text: "A", Option: []byte("a")}, {Text: "B", Option: []byte("b")}},
		OpenAnswers:    true,
		MultipleChoice: true,
	}
	if err := polls.CreatePoll(ctx, def); err != nil {
		t.Fatalf("create poll: %v", err)
	}
	added, err := polls.AddPollOption(ctx, pollID, domain.MessagePollAnswer{Text: "C", Option: []byte("c"), AddedByUserID: owner.ID}, 200)
	if err != nil || !added.HasOption([]byte("c")) || len(added.Answers) != 3 || added.Answers[2].Text != "C" {
		t.Fatalf("add open answer = %+v err=%v", added, err)
	}
	if err := applyPollVote(ctx, pool, def, 10, [][]byte{[]byte("a"), []byte("b")}, 100); err != nil {
		t.Fatalf("vote multi a,b: %v", err)
	}
	if err := applyPollVote(ctx, pool, def, 11, [][]byte{[]byte("a")}, 101); err != nil {
		t.Fatalf("vote a: %v", err)
	}
	if err := applyPollVote(ctx, pool, def, 12, [][]byte{[]byte("b")}, 102); err != nil {
		t.Fatalf("vote b: %v", err)
	}
	removed, err := polls.RemovePollOption(ctx, pollID, []byte("a"), 500)
	if err != nil {
		t.Fatalf("remove option a: %v", err)
	}
	if removed.HasOption([]byte("a")) || !removed.HasOption([]byte("b")) || !removed.HasOption([]byte("c")) {
		t.Fatalf("options after remove = %+v", removed.Options)
	}
	if len(removed.Answers) != 2 || removed.Answers[0].Text != "B" || removed.Answers[1].Text != "C" {
		t.Fatalf("answers after remove = %+v", removed.Answers)
	}
	var vote10Options, vote12Options string
	if err := pool.QueryRow(ctx, "SELECT options::text FROM poll_votes WHERE poll_id = $1 AND user_id = 10", pollID).Scan(&vote10Options); err != nil {
		t.Fatalf("load user10 vote: %v", err)
	}
	if err := pool.QueryRow(ctx, "SELECT options::text FROM poll_votes WHERE poll_id = $1 AND user_id = 12", pollID).Scan(&vote12Options); err != nil {
		t.Fatalf("load user12 vote: %v", err)
	}
	if vote10Options != `["Yg=="]` || vote12Options != `["Yg=="]` {
		t.Fatalf("post-removal vote options = user10 %s user12 %s, want [b]", vote10Options, vote12Options)
	}
	var remaining int
	if err := pool.QueryRow(ctx, "SELECT count(*)::int FROM poll_votes WHERE poll_id = $1 AND user_id = 11", pollID).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("removed single-option vote rows = %d err=%v, want 0", remaining, err)
	}
	var voteEvents, retractEvents int
	if err := pool.QueryRow(ctx, `
SELECT
  count(*) FILTER (WHERE event_type = 'vote' AND event_date = 500)::int,
  count(*) FILTER (WHERE event_type = 'retract' AND event_date = 500)::int
FROM poll_vote_events WHERE poll_id = $1`, pollID).Scan(&voteEvents, &retractEvents); err != nil {
		t.Fatalf("count removal events: %v", err)
	}
	if voteEvents != 1 || retractEvents != 1 {
		t.Fatalf("option removal events = %d vote/%d retract, want 1/1", voteEvents, retractEvents)
	}
}

func TestPollOpenAnswerAdditionAllocatesOptionKeyPostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	users := NewUserStore(pool)
	owner, err := users.Create(ctx, domain.User{AccessHash: 99703, Phone: "+1897" + randomSuffix(t) + "63", FirstName: "OpenPollAllocOwner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	pollID := time.Now().UnixNano()
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM polls WHERE poll_id = $1", pollID)
		_, _ = pool.Exec(ctx, "DELETE FROM users WHERE id = $1", owner.ID)
	})
	polls := NewPollStore(pool)
	if err := polls.CreatePoll(ctx, domain.PollDefinition{
		ID:             pollID,
		CreatorUserID:  owner.ID,
		Options:        [][]byte{[]byte("a"), []byte("b")},
		Answers:        []domain.MessagePollAnswer{{Text: "A", Option: []byte("a")}, {Text: "B", Option: []byte("b")}},
		OpenAnswers:    true,
		MultipleChoice: true,
	}); err != nil {
		t.Fatalf("create poll: %v", err)
	}
	added, err := polls.AddPollOption(ctx, pollID, domain.MessagePollAnswer{
		Text: "Auto", AddedByUserID: owner.ID, Date: 200,
	}, 200)
	if err != nil {
		t.Fatalf("add open answer with nil option: %v", err)
	}
	if len(added.Options) != 3 || string(added.Options[2]) != string([]byte{0}) {
		t.Fatalf("allocated options = %v, want a,b,0x00", added.Options)
	}
	if len(added.Answers) != 3 || added.Answers[2].Text != "Auto" || added.Answers[2].Date != 200 ||
		string(added.Answers[2].Option) != string(added.Options[2]) {
		t.Fatalf("allocated answers = %+v", added.Answers)
	}
	reloaded, ok, err := polls.GetPollDefinition(ctx, pollID)
	if err != nil || !ok || len(reloaded.Options) != 3 || !reloaded.HasOption([]byte{0}) {
		t.Fatalf("reloaded poll = %+v ok=%v err=%v", reloaded, ok, err)
	}
}

func TestPollOpenAnswerMutationsRespectCloseDatePostgres(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	users := NewUserStore(pool)
	owner, err := users.Create(ctx, domain.User{AccessHash: 99702, Phone: "+1897" + randomSuffix(t) + "62", FirstName: "ClosedPollOwner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	pollID := time.Now().UnixNano()
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM polls WHERE poll_id = $1", pollID)
		_, _ = pool.Exec(ctx, "DELETE FROM users WHERE id = $1", owner.ID)
	})
	polls := NewPollStore(pool)
	if err := polls.CreatePoll(ctx, domain.PollDefinition{
		ID: pollID, CreatorUserID: owner.ID,
		Options:     [][]byte{[]byte("a"), []byte("b")},
		OpenAnswers: true,
		CloseDate:   1000,
	}); err != nil {
		t.Fatalf("create closed poll: %v", err)
	}
	if _, err := polls.AddPollOption(ctx, pollID, domain.MessagePollAnswer{Text: "C", Option: []byte("c")}, 1000); !errors.Is(err, domain.ErrPollClosed) {
		t.Fatalf("add after close_date err = %v, want ErrPollClosed", err)
	}
	if _, err := polls.RemovePollOption(ctx, pollID, []byte("a"), 1000); !errors.Is(err, domain.ErrPollClosed) {
		t.Fatalf("remove after close_date err = %v, want ErrPollClosed", err)
	}
}
