package rpc

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"strconv"
	"time"
	"unicode/utf8"

	"telesrv/internal/domain"
)

// botAPIMediaReply builds the reply header for a bot API send from the optional
// reply_to_message_id + message_thread_id pair.
func botAPIMediaReply(toPeer domain.Peer, replyTo, topMsgID int) (*domain.MessageReply, error) {
	var reply *domain.MessageReply
	if replyTo > 0 {
		reply = &domain.MessageReply{Peer: toPeer, MessageID: replyTo}
	}
	if topMsgID > 0 && toPeer.Type == domain.PeerTypeChannel {
		return mergeForwardTopMsgID(toPeer, reply, topMsgID, true)
	}
	return reply, nil
}

// botAPISendResolved sends one already-resolved media/text message to a private
// or channel peer, returning the created domain message. It mirrors the
// side effects of botAPISendChannelMessage / BotAPISendMessage: content policy,
// recipient validation, channel post author, fanout and discussion updates.
func (r *Router) botAPISendResolved(ctx context.Context, botID int64, peer domain.Peer, body string, entities []domain.MessageEntity, media *domain.MessageMedia, silent, noForwards bool, reply *domain.MessageReply, groupedID, randomID int64, date int) (domain.Message, error) {
	if err := r.rejectBotAPIText(ctx, botID, body); err != nil {
		return domain.Message{}, err
	}
	if randomID == 0 {
		randomID = randomNonZeroInt64()
	}
	if peer.Type == domain.PeerTypeChannel {
		if r.deps.Channels == nil {
			return domain.Message{}, errors.New("CHAT_ID_INVALID")
		}
		mentionUserIDs := r.mentionUserIDsFromDomain(ctx, botID, body, entities)
		res, err := r.deps.Channels.SendMessage(ctx, botID, domain.SendChannelMessageRequest{
			UserID: botID, ChannelID: peer.ID, RandomID: randomID,
			Message: body, Entities: append([]domain.MessageEntity(nil), entities...), Media: media,
			MentionUserIDs: mentionUserIDs, SkipRecipientLookup: true,
			PostAuthor: r.channelPostAuthorName(ctx, botID),
			Silent:     silent, NoForwards: noForwards, ReplyTo: reply, GroupedID: groupedID, Date: date,
		})
		if err != nil {
			return domain.Message{}, botAPIChannelSendErr(err)
		}
		if !res.Duplicate {
			r.enqueueChannelMessageFanout(ctx, botID, res, nil)
			r.pushChannelDiscussionUpdate(ctx, botID, res.Discussion)
			r.maybeEnqueueWebPageResolve(botID, domain.Peer{Type: domain.PeerTypeChannel, ID: peer.ID}, res.Message.ID, res.Message.Media)
		}
		return botAPIMessageFromChannel(botID, res.Message), nil
	}
	if r.deps.Messages == nil {
		return domain.Message{}, errors.New("CHAT_ID_INVALID")
	}
	sent, err := r.deps.Messages.SendPrivateText(ctx, botID, domain.SendPrivateTextRequest{
		SenderUserID: botID, RecipientUserID: peer.ID, RandomID: randomID,
		Message: body, Entities: append([]domain.MessageEntity(nil), entities...), Media: media,
		Silent: silent, NoForwards: noForwards, ReplyTo: reply, GroupedID: groupedID, Date: date,
	})
	if err != nil {
		return domain.Message{}, botAPIMessageError(err)
	}
	return sent.SenderMessage, nil
}

// botAPIPrecheckSendPeer validates the destination before any media is resolved
// or fetched, so an unauthorized request cannot trigger uploads/URL fetches.
func (r *Router) botAPIPrecheckSendPeer(ctx context.Context, botID int64, peer domain.Peer) error {
	if peer.Type == domain.PeerTypeChannel {
		if r.deps.Channels == nil {
			return errors.New("CHAT_ID_INVALID")
		}
		view, err := r.deps.Channels.GetChannel(ctx, botID, peer.ID)
		if err != nil {
			return botAPIChannelSendErr(err)
		}
		if view.Forbidden || view.Self.Status != domain.ChannelMemberActive {
			return errors.New("CHAT_ID_INVALID")
		}
		return nil
	}
	if r.deps.Users != nil && peer.ID != botID {
		if _, found, err := r.deps.Users.ByID(ctx, botID, peer.ID); err != nil {
			return err
		} else if !found {
			return errors.New("CHAT_ID_INVALID")
		}
	}
	if peer.Type == domain.PeerTypeUser {
		blocked, err := r.peerBlocksUser(ctx, botID, peer.ID)
		if err != nil {
			return err
		}
		if blocked {
			return errors.New("CHAT_FORBIDDEN")
		}
	}
	return nil
}

// BotAPISendMediaGroup sends an album of media items sharing one grouped_id.
func (r *Router) BotAPISendMediaGroup(ctx context.Context, botID, chatID int64, items []domain.BotAPIMediaGroupItem, silent, protectContent bool, replyTo, topMsgID int) ([]domain.Message, error) {
	if r == nil || r.deps.Files == nil || r.deps.Messages == nil || botID == 0 {
		return nil, errors.New("BOT_INVALID")
	}
	peer, ok := botAPIPeerFromChatID(chatID)
	if !ok {
		return nil, errors.New("CHAT_ID_INVALID")
	}
	if len(items) < 2 || len(items) > 10 {
		return nil, errors.New("MEDIA_INVALID")
	}
	reply, err := botAPIMediaReply(peer, replyTo, topMsgID)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if err := r.rejectBotAPIText(ctx, botID, item.Caption); err != nil {
			return nil, err
		}
	}
	if err := r.botAPIPrecheckSendPeer(ctx, botID, peer); err != nil {
		return nil, err
	}
	type resolved struct {
		media    *domain.MessageMedia
		body     string
		entities []domain.MessageEntity
		randomID int64
	}
	prepared := make([]resolved, 0, len(items))
	reservations := make([]domain.AlbumGroupReservationItem, 0, len(items))
	for _, item := range items {
		if utf8.RuneCountInString(item.Caption) > domain.MaxMessageTextLength {
			return nil, errors.New("MESSAGE_TOO_LONG")
		}
		media, err := r.botAPIFileMedia(ctx, botID, item.Kind, item.File)
		if err != nil {
			return nil, err
		}
		randomID := randomNonZeroInt64()
		prepared = append(prepared, resolved{
			media: media, body: item.Caption, entities: append([]domain.MessageEntity(nil), item.Entities...),
			randomID: randomID,
		})
		reservations = append(reservations, domain.AlbumGroupReservationItem{RandomID: randomID, IntentHash: botAPIMediaGroupIntent(item)})
	}
	groupedID, err := r.reserveAlbumGroup(ctx, botID, peer, reservations)
	if err != nil {
		return nil, err
	}
	date := int(time.Now().Unix())
	out := make([]domain.Message, 0, len(prepared))
	for _, item := range prepared {
		msg, err := r.botAPISendResolved(ctx, botID, peer, item.body, item.entities, item.media, silent, protectContent, reply, groupedID, item.randomID, date)
		if err != nil {
			return nil, err
		}
		out = append(out, msg)
	}
	return out, nil
}

func botAPIMediaGroupIntent(item domain.BotAPIMediaGroupItem) []byte {
	h := sha256.New()
	h.Write([]byte(item.Kind))
	h.Write([]byte{0})
	h.Write([]byte(item.File.LocationKey))
	h.Write([]byte{0})
	h.Write([]byte(item.File.RemoteURL))
	h.Write([]byte{0})
	h.Write([]byte(item.Caption))
	var length [8]byte
	binary.LittleEndian.PutUint64(length[:], uint64(len(item.File.Bytes)))
	h.Write(length[:])
	_ = item.ShowCaptionAboveMedia
	return h.Sum(nil)
}

// BotAPISendDice sends an interactive emoji (dice). An empty emoticon defaults
// to the die.
func (r *Router) BotAPISendDice(ctx context.Context, botID, chatID int64, emoticon string, silent, protectContent bool, replyTo, topMsgID int) (domain.Message, error) {
	if r == nil || r.deps.Messages == nil || botID == 0 {
		return domain.Message{}, errors.New("BOT_INVALID")
	}
	peer, ok := botAPIPeerFromChatID(chatID)
	if !ok {
		return domain.Message{}, errors.New("CHAT_ID_INVALID")
	}
	if err := r.botAPIPrecheckSendPeer(ctx, botID, peer); err != nil {
		return domain.Message{}, err
	}
	normalized := normalizeDiceEmoticon(emoticon)
	if normalized == "" {
		normalized = "\U0001F3B2"
	}
	sides, ok := diceValueSides(normalized)
	if !ok {
		return domain.Message{}, errors.New("MEDIA_INVALID")
	}
	value, err := randomDiceValue(sides)
	if err != nil {
		return domain.Message{}, errors.New("MEDIA_INVALID")
	}
	media := &domain.MessageMedia{Kind: domain.MessageMediaKindDice, Dice: &domain.MessageDice{Emoticon: normalized, Value: value}}
	reply, err := botAPIMediaReply(peer, replyTo, topMsgID)
	if err != nil {
		return domain.Message{}, err
	}
	return r.botAPISendResolved(ctx, botID, peer, "", nil, media, silent, protectContent, reply, 0, 0, int(time.Now().Unix()))
}

// BotAPISendPoll creates a poll and sends it as a message, returning the message.
func (r *Router) BotAPISendPoll(ctx context.Context, botID, chatID int64, input domain.BotAPIPollInput, silent, protectContent bool, replyTo, topMsgID int) (domain.Message, error) {
	if r == nil || r.deps.Polls == nil || r.deps.Messages == nil || botID == 0 {
		return domain.Message{}, errors.New("BOT_INVALID")
	}
	peer, ok := botAPIPeerFromChatID(chatID)
	if !ok {
		return domain.Message{}, errors.New("CHAT_ID_INVALID")
	}
	if err := r.botAPIPrecheckSendPeer(ctx, botID, peer); err != nil {
		return domain.Message{}, err
	}
	if input.Quiz && input.MultipleAnswers {
		return domain.Message{}, errors.New("POLL_INVALID")
	}
	if !input.Quiz && stringsNonEmpty(input.Explanation) {
		return domain.Message{}, errors.New("POLL_INVALID")
	}
	if len(input.Answers) < domain.MinPollAnswers || len(input.Answers) > domain.MaxPollAnswers {
		return domain.Message{}, errors.New("POLL_INVALID")
	}
	if input.CorrectOptionID < -1 || input.CorrectOptionID >= len(input.Answers) {
		return domain.Message{}, errors.New("POLL_INVALID")
	}
	if input.Quiz && input.CorrectOptionID < 0 {
		return domain.Message{}, errors.New("POLL_INVALID")
	}
	if err := r.rejectBotAPIText(ctx, botID, input.Question); err != nil {
		return domain.Message{}, err
	}
	if err := r.rejectBotAPIText(ctx, botID, input.Explanation); err != nil {
		return domain.Message{}, err
	}
	for _, answer := range input.Answers {
		if err := r.rejectBotAPIText(ctx, botID, answer.Text); err != nil {
			return domain.Message{}, err
		}
	}
	now := int(time.Now().Unix())
	closeDate := input.CloseDate
	closePeriod := input.OpenPeriod
	if closePeriod != 0 {
		if closePeriod < domain.MinPollClosePeriod || closePeriod > domain.MaxPollClosePeriod {
			return domain.Message{}, errors.New("POLL_INVALID")
		}
		closeDate = now + closePeriod
	} else if closeDate != 0 {
		if closeDate <= now || closeDate > now+domain.MaxPollClosePeriod+60 {
			return domain.Message{}, errors.New("POLL_INVALID")
		}
	}
	pollID, err := randomPollID()
	if err != nil {
		return domain.Message{}, errors.New("INTERNAL_SERVER_ERROR")
	}
	options := make([][]byte, 0, len(input.Answers))
	answers := make([]domain.MessagePollAnswer, 0, len(input.Answers))
	for i, answer := range input.Answers {
		option := []byte(strconv.Itoa(i + 1))
		options = append(options, option)
		answers = append(answers, domain.MessagePollAnswer{
			Text: answer.Text, Entities: append([]domain.MessageEntity(nil), answer.Entities...), Option: option,
			AddedByUserID: botID, Date: now,
		})
	}
	def := domain.PollDefinition{
		ID: pollID, CreatorUserID: botID, Options: options, Answers: append([]domain.MessagePollAnswer(nil), answers...),
		PublicVoters: !input.Anonymous, MultipleChoice: input.MultipleAnswers && !input.Quiz,
		Quiz: input.Quiz, RevotingDisabled: input.Quiz || input.RevotingDisabled,
		HideResultsUntilClose: input.HideResults, ClosePeriod: closePeriod, CloseDate: closeDate,
		Solution: input.Explanation, SolutionEntities: append([]domain.MessageEntity(nil), input.ExplanationEntities...),
	}
	if input.Quiz && input.CorrectOptionID >= 0 {
		def.CorrectOptions = [][]byte{options[input.CorrectOptionID]}
	}
	if err := r.deps.Polls.CreatePoll(ctx, def); err != nil {
		return domain.Message{}, errors.New("POLL_INVALID")
	}
	snapshot := &domain.MessagePoll{
		ID: pollID, Question: input.Question, QuestionEntities: append([]domain.MessageEntity(nil), input.QuestionEntities...),
		Answers: answers, PublicVoters: !input.Anonymous, MultipleChoice: def.MultipleChoice, Quiz: input.Quiz,
		RevotingDisabled: def.RevotingDisabled, ShuffleAnswers: input.ShuffleAnswers, HideResultsUntilClose: input.HideResults,
		ClosePeriod: closePeriod, CloseDate: closeDate,
	}
	media := &domain.MessageMedia{Kind: domain.MessageMediaKindPoll, Poll: snapshot}
	reply, err := botAPIMediaReply(peer, replyTo, topMsgID)
	if err != nil {
		return domain.Message{}, err
	}
	return r.botAPISendResolved(ctx, botID, peer, "", nil, media, silent, protectContent, reply, 0, 0, now)
}

func stringsNonEmpty(value string) bool {
	for _, r := range value {
		if r != ' ' && r != '\t' && r != '\n' && r != '\r' {
			return true
		}
	}
	return false
}

// BotAPIStopPoll closes the poll on a message the bot created and returns the
// closed poll snapshot.
func (r *Router) BotAPIStopPoll(ctx context.Context, botID, chatID int64, messageID int) (domain.MessagePoll, error) {
	peer, ok := botAPIPeerFromChatID(chatID)
	if r == nil || botID == 0 || !ok || messageID <= 0 {
		return domain.MessagePoll{}, errors.New("CHAT_ID_INVALID")
	}
	now := int(time.Now().Unix())
	if peer.Type == domain.PeerTypeChannel {
		if r.deps.Channels == nil {
			return domain.MessagePoll{}, errors.New("CHAT_ID_INVALID")
		}
		res, err := r.deps.Channels.CloseMessagePoll(ctx, botID, domain.CloseChannelMessagePollRequest{UserID: botID, ChannelID: peer.ID, MessageID: messageID, Date: now})
		if err != nil {
			return domain.MessagePoll{}, botAPIPollError(err)
		}
		if res.Message.Media == nil || res.Message.Media.Poll == nil {
			return domain.MessagePoll{}, errors.New("MESSAGE_ID_INVALID")
		}
		r.channelPollUpdates(ctx, botID, peer, messageID, res, true)
		return *res.Message.Media.Poll, nil
	}
	if r.deps.Messages == nil {
		return domain.MessagePoll{}, errors.New("CHAT_ID_INVALID")
	}
	res, err := r.deps.Messages.CloseMessagePoll(ctx, botID, domain.ClosePrivateMessagePollRequest{UserID: botID, Peer: peer, MessageID: messageID, Date: now})
	if err != nil {
		return domain.MessagePoll{}, botAPIPollError(err)
	}
	r.privatePollUpdates(ctx, botID, res)
	for _, msg := range res.Messages {
		if msg.Media != nil && msg.Media.Poll != nil {
			return *msg.Media.Poll, nil
		}
	}
	return domain.MessagePoll{}, errors.New("MESSAGE_ID_INVALID")
}
