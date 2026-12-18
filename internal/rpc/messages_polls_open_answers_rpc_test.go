package rpc

import (
	"context"
	"testing"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
)

func pollAnswerTexts(t *testing.T, poll *tg.Poll) map[string][]byte {
	t.Helper()
	out := make(map[string][]byte, len(poll.Answers))
	for _, answerClass := range poll.Answers {
		answer, ok := answerClass.(*tg.PollAnswer)
		if !ok {
			t.Fatalf("poll answer type = %T, want *tg.PollAnswer", answerClass)
		}
		out[answer.Text.Text] = append([]byte(nil), answer.Option...)
	}
	return out
}

func TestOpenPollAnswerAddDeleteVisibleToOtherViewer(t *testing.T) {
	ctx := context.Background()
	r, owner, friend := newMediaTestRouter(t)
	ownerCtx := WithUserID(ctx, owner.ID)
	friendCtx := WithUserID(ctx, friend.ID)
	ownerPeerForFriend := &tg.InputPeerUser{UserID: owner.ID, AccessHash: owner.AccessHash}
	friendPeerForOwner := &tg.InputPeerUser{UserID: friend.ID, AccessHash: friend.AccessHash}

	msg := sendTestPoll(t, r, owner.ID, friendPeerForOwner, 9201, func(in *tg.InputMediaPoll) {
		in.Poll.OpenAnswers = true
		in.Poll.MultipleChoice = true
	})
	initialPoll := msg.Media.(*tg.MessageMediaPoll).Poll
	if !initialPoll.OpenAnswers {
		t.Fatal("open_answers was not preserved")
	}

	addUpdates, err := r.onMessagesAddPollAnswer(ownerCtx, &tg.MessagesAddPollAnswerRequest{
		Peer:   friendPeerForOwner,
		MsgID:  msg.ID,
		Answer: &tg.InputPollAnswer{Text: tg.TextWithEntities{Text: "yellow", Entities: []tg.MessageEntityClass{}}},
	})
	if err != nil {
		t.Fatalf("addPollAnswer: %v", err)
	}
	addedPoll, _ := pollFromUpdates(t, addUpdates)
	added := pollAnswerTexts(t, addedPoll)
	yellowOption, ok := added["yellow"]
	if !ok || len(yellowOption) == 0 || len(added) != 4 {
		t.Fatalf("answers after add = %v, want yellow with option", added)
	}

	// A second viewer reloads the message and sees the added answer.
	friendReload, err := r.onMessagesGetPollResults(friendCtx, &tg.MessagesGetPollResultsRequest{
		Peer:  ownerPeerForFriend,
		MsgID: msg.ID,
	})
	if err != nil {
		t.Fatalf("friend getPollResults: %v", err)
	}
	friendPoll, _ := pollFromUpdates(t, friendReload)
	if got := pollAnswerTexts(t, friendPoll); string(got["yellow"]) != string(yellowOption) {
		t.Fatalf("friend answers after add = %v, want yellow option %v", got, yellowOption)
	}

	// A non-creator who did not add the answer cannot delete it.
	if _, err := r.onMessagesDeletePollAnswer(friendCtx, &tg.MessagesDeletePollAnswerRequest{
		Peer:   ownerPeerForFriend,
		MsgID:  msg.ID,
		Option: yellowOption,
	}); err == nil || !tgerr.Is(err, "MESSAGE_AUTHOR_REQUIRED") {
		t.Fatalf("unauthorized deletePollAnswer err = %v, want MESSAGE_AUTHOR_REQUIRED", err)
	}

	deleteUpdates, err := r.onMessagesDeletePollAnswer(ownerCtx, &tg.MessagesDeletePollAnswerRequest{
		Peer:   friendPeerForOwner,
		MsgID:  msg.ID,
		Option: yellowOption,
	})
	if err != nil {
		t.Fatalf("deletePollAnswer: %v", err)
	}
	deletedPoll, _ := pollFromUpdates(t, deleteUpdates)
	if got := pollAnswerTexts(t, deletedPoll); len(got) != 3 {
		t.Fatalf("answers after delete = %v, want original 3", got)
	}
	if _, stillThere := pollAnswerTexts(t, deletedPoll)["yellow"]; stillThere {
		t.Fatal("deleted answer still present in response")
	}

	friendReload, err = r.onMessagesGetPollResults(friendCtx, &tg.MessagesGetPollResultsRequest{
		Peer:  ownerPeerForFriend,
		MsgID: msg.ID,
	})
	if err != nil {
		t.Fatalf("friend getPollResults after delete: %v", err)
	}
	friendPoll, _ = pollFromUpdates(t, friendReload)
	if _, stillThere := pollAnswerTexts(t, friendPoll)["yellow"]; stillThere {
		t.Fatal("deleted answer still visible after reload")
	}
}

func TestOpenPollAnswerDeleteStripsOnlyRemovedOptionFromMultiChoiceVote(t *testing.T) {
	ctx := context.Background()
	r, owner, friend := newMediaTestRouter(t)
	ownerCtx := WithUserID(ctx, owner.ID)
	friendCtx := WithUserID(ctx, friend.ID)
	ownerPeerForFriend := &tg.InputPeerUser{UserID: owner.ID, AccessHash: owner.AccessHash}
	friendPeerForOwner := &tg.InputPeerUser{UserID: friend.ID, AccessHash: friend.AccessHash}

	msg := sendTestPoll(t, r, owner.ID, friendPeerForOwner, 9202, func(in *tg.InputMediaPoll) {
		in.Poll.OpenAnswers = true
		in.Poll.MultipleChoice = true
	})
	poll := msg.Media.(*tg.MessageMediaPoll).Poll
	options := pollAnswerTexts(t, &poll)
	redOption := options["red"]
	blueOption := options["blue"]

	if _, err := r.onMessagesAddPollAnswer(ownerCtx, &tg.MessagesAddPollAnswerRequest{
		Peer:   friendPeerForOwner,
		MsgID:  msg.ID,
		Answer: &tg.InputPollAnswer{Text: tg.TextWithEntities{Text: "yellow", Entities: []tg.MessageEntityClass{}}},
	}); err != nil {
		t.Fatalf("addPollAnswer: %v", err)
	}
	updates, err := r.onMessagesSendVote(friendCtx, &tg.MessagesSendVoteRequest{
		Peer:    ownerPeerForFriend,
		MsgID:   msg.ID,
		Options: [][]byte{redOption, blueOption},
	})
	if err != nil {
		t.Fatalf("multi-choice vote: %v", err)
	}
	_, results := pollFromUpdates(t, updates)
	if v := votersByOption(t, results)[blueOption[0]]; !v.Chosen || mustVoters(t, v) != 1 {
		t.Fatalf("blue vote entry = %+v, want chosen with one voter", v)
	}
	if _, err := r.onMessagesDeletePollAnswer(ownerCtx, &tg.MessagesDeletePollAnswerRequest{
		Peer:   friendPeerForOwner,
		MsgID:  msg.ID,
		Option: redOption,
	}); err != nil {
		t.Fatalf("deletePollAnswer red: %v", err)
	}
	reload, err := r.onMessagesGetPollResults(friendCtx, &tg.MessagesGetPollResultsRequest{
		Peer:  ownerPeerForFriend,
		MsgID: msg.ID,
	})
	if err != nil {
		t.Fatalf("friend getPollResults: %v", err)
	}
	_, reloadedResults := pollFromUpdates(t, reload)
	byOption := votersByOption(t, reloadedResults)
	if redEntry, exists := byOption[redOption[0]]; exists {
		t.Fatalf("removed option still present in results: %+v", redEntry)
	}
	if blueEntry := byOption[blueOption[0]]; !blueEntry.Chosen || mustVoters(t, blueEntry) != 1 {
		t.Fatalf("remaining blue selection lost after option removal: %+v", blueEntry)
	}
}
