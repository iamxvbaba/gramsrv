package memory

import (
	"context"
	"errors"
	"testing"

	"telesrv/internal/domain"
)

func TestRemovePollOptionStripsSelectionAndRecordsEvents(t *testing.T) {
	ctx := context.Background()
	store := NewPollStore()
	const pollID int64 = 77
	def := domain.PollDefinition{
		ID:             pollID,
		CreatorUserID:  1,
		Options:        [][]byte{[]byte("a"), []byte("b")},
		Answers:        []domain.MessagePollAnswer{{Text: "A", Option: []byte("a")}, {Text: "B", Option: []byte("b")}},
		OpenAnswers:    true,
		MultipleChoice: true,
	}
	if err := store.CreatePoll(ctx, def); err != nil {
		t.Fatalf("create poll: %v", err)
	}
	// Adding an open answer persists its metadata alongside the option key.
	added, err := store.AddPollOption(ctx, pollID, domain.MessagePollAnswer{
		Text: "C", Option: []byte("c"), AddedByUserID: 2,
	}, 200)
	if err != nil || !added.HasOption([]byte("c")) || len(added.Answers) != 3 || added.Answers[2].Text != "C" || added.Answers[2].AddedByUserID != 2 {
		t.Fatalf("add open answer = %+v err=%v", added, err)
	}
	if err := store.Vote(pollID, 10, [][]byte{[]byte("a"), []byte("b")}, 100); err != nil {
		t.Fatalf("vote multi a,b: %v", err)
	}
	if err := store.Vote(pollID, 11, [][]byte{[]byte("a")}, 101); err != nil {
		t.Fatalf("vote a: %v", err)
	}
	if err := store.Vote(pollID, 12, [][]byte{[]byte("b")}, 102); err != nil {
		t.Fatalf("vote b: %v", err)
	}
	removed, err := store.RemovePollOption(ctx, pollID, []byte("a"), 500)
	if err != nil {
		t.Fatalf("remove option a: %v", err)
	}
	if removed.HasOption([]byte("a")) || !removed.HasOption([]byte("b")) || !removed.HasOption([]byte("c")) {
		t.Fatalf("options after remove = %+v", removed.Options)
	}
	if len(removed.Answers) != 2 || removed.Answers[0].Text != "B" || removed.Answers[1].Text != "C" {
		t.Fatalf("answers after remove = %+v", removed.Answers)
	}
	votes11, ok := store.votes[pollID][11]
	if ok || votes11.UserID != 0 {
		t.Fatalf("single-option vote for removed option should be deleted, got %+v found=%v", votes11, ok)
	}
	vote10, ok := store.votes[pollID][10]
	if !ok || len(vote10.Options) != 1 || string(vote10.Options[0]) != "b" {
		t.Fatalf("multi-choice vote should keep remaining option b, got %+v found=%v", vote10, ok)
	}
	vote12, ok := store.votes[pollID][12]
	if !ok || len(vote12.Options) != 1 || string(vote12.Options[0]) != "b" {
		t.Fatalf("unrelated vote changed: %+v found=%v", vote12, ok)
	}
	events := store.voteEvents[pollID]
	if len(events) != 5 {
		t.Fatalf("vote event count = %d (%+v), want 3 initial votes + 2 removal events", len(events), events)
	}
	removal := make(map[int64]domain.PollVoteEventType)
	for _, event := range events {
		if event.Date == 500 {
			removal[event.UserID] = event.Type
		}
	}
	if removal[10] != domain.PollVoteEventVote || removal[11] != domain.PollVoteEventRetract || len(removal) != 2 {
		t.Fatalf("option-removal events = %+v, want user10 vote and user11 retract at date 500; all=%+v", removal, events)
	}
}

func TestOpenAnswerMutationsRespectCloseDateAndDuplicateVoteNoEvent(t *testing.T) {
	ctx := context.Background()
	store := NewPollStore()
	const pollID int64 = 78
	if err := store.CreatePoll(ctx, domain.PollDefinition{
		ID: pollID, CreatorUserID: 1,
		Options:     [][]byte{[]byte("a"), []byte("b")},
		OpenAnswers: true,
		CloseDate:   1000,
	}); err != nil {
		t.Fatalf("create poll: %v", err)
	}
	if _, err := store.AddPollOption(ctx, pollID, domain.MessagePollAnswer{Text: "C", Option: []byte("c")}, 1000); !errors.Is(err, domain.ErrPollClosed) {
		t.Fatalf("add after close_date err = %v, want ErrPollClosed", err)
	}
	if _, err := store.RemovePollOption(ctx, pollID, []byte("a"), 1000); !errors.Is(err, domain.ErrPollClosed) {
		t.Fatalf("remove after close_date err = %v, want ErrPollClosed", err)
	}

	const pollID2 int64 = 79
	if err := store.CreatePoll(ctx, domain.PollDefinition{
		ID: pollID2, CreatorUserID: 1,
		Options:        [][]byte{[]byte("a"), []byte("b")},
		MultipleChoice: true,
	}); err != nil {
		t.Fatalf("create poll2: %v", err)
	}
	if err := store.Vote(pollID2, 2, [][]byte{[]byte("a")}, 100); err != nil {
		t.Fatalf("vote: %v", err)
	}
	if err := store.Vote(pollID2, 2, [][]byte{[]byte("a")}, 150); err != nil {
		t.Fatalf("duplicate vote: %v", err)
	}
	if events := store.voteEvents[pollID2]; len(events) != 1 || events[0].Date != 100 {
		t.Fatalf("duplicate identical vote recorded events = %+v, want only original vote", events)
	}
}
