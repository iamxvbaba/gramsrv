package botapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"telesrv/internal/domain"
)

// MediaExtraGatewayService exposes sendMediaGroup / sendDice / sendPoll /
// stopPoll to the HTTP Bot API. It is optional; the production Router implements
// it over the same media/poll state machines as the MTProto sendMedia methods.
type MediaExtraGatewayService interface {
	BotAPISendMediaGroup(ctx context.Context, botID, chatID int64, items []domain.BotAPIMediaGroupItem, silent, protectContent bool, replyTo, topMsgID int) ([]domain.Message, error)
	BotAPISendDice(ctx context.Context, botID, chatID int64, emoticon string, silent, protectContent bool, replyTo, topMsgID int) (domain.Message, error)
	BotAPISendPoll(ctx context.Context, botID, chatID int64, input domain.BotAPIPollInput, silent, protectContent bool, replyTo, topMsgID int) (domain.Message, error)
	BotAPIStopPoll(ctx context.Context, botID, chatID int64, messageID int) (domain.MessagePoll, error)
}

func (h *handler) mediaExtraGateway(w http.ResponseWriter) (MediaExtraGatewayService, bool) {
	gateway, ok := h.gateway.(MediaExtraGatewayService)
	if !ok {
		writeAPIError(w, http.StatusNotImplemented, "METHOD_NOT_FOUND")
		return nil, false
	}
	return gateway, true
}

type apiMediaGroupEntry struct {
	Type            string          `json:"type"`
	Media           string          `json:"media"`
	Caption         string          `json:"caption"`
	ParseMode       string          `json:"parse_mode"`
	CaptionEntities json.RawMessage `json:"caption_entities"`
	Width           int             `json:"width"`
	Height          int             `json:"height"`
	Duration        int             `json:"duration"`
	Title           string          `json:"title"`
	Performer       string          `json:"performer"`
	Emoji           string          `json:"emoji"`
}

func (h *handler) sendMediaGroup(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.mediaExtraGateway(w)
	if !ok {
		return
	}
	values, files, err := requestValuesWithFiles(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	chatID, err := strconv.ParseInt(strings.TrimSpace(values["chat_id"]), 10, 64)
	if err != nil || chatID == 0 {
		writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
		return
	}
	var entries []apiMediaGroupEntry
	if err := json.Unmarshal([]byte(values["media"]), &entries); err != nil || len(entries) < 2 || len(entries) > 10 {
		writeAPIError(w, http.StatusBadRequest, "MEDIA_INVALID")
		return
	}
	items := make([]domain.BotAPIMediaGroupItem, 0, len(entries))
	for _, entry := range entries {
		kind, ok := botAPIMediaGroupKind(entry.Type)
		if !ok {
			writeAPIError(w, http.StatusBadRequest, "MEDIA_INVALID")
			return
		}
		file, ok := botAPIFileInput(botID, entry.Media, files, "", values)
		if !ok {
			writeAPIError(w, http.StatusBadRequest, "FILE_ID_INVALID")
			return
		}
		// Per-entry media metadata takes precedence over any top-level fields.
		file.Width, file.Height, file.Duration = entry.Width, entry.Height, entry.Duration
		file.Title, file.Performer, file.Emoji = entry.Title, entry.Performer, entry.Emoji
		caption, entities, err := botAPIFormattedTextRaw(entry.Caption, entry.ParseMode, string(entry.CaptionEntities), domain.MaxEphemeralCaptionLength, false)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err.Error())
			return
		}
		items = append(items, domain.BotAPIMediaGroupItem{Kind: kind, File: file, Caption: caption, Entities: entities})
	}
	messages, err := gateway.BotAPISendMediaGroup(r.Context(), botID, chatID, items, apiBool(values["disable_notification"]), apiBool(values["protect_content"]), apiInt(values["reply_to_message_id"], 0), apiInt(values["message_thread_id"], 0))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	users := h.messageUsers(r, botID)
	out := make([]map[string]any, 0, len(messages))
	for _, msg := range messages {
		out = append(out, apiMessage(botID, msg, users))
	}
	writeAPIOK(w, out)
}

func botAPIMediaGroupKind(typ string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "photo":
		return "photo", true
	case "video":
		return "video", true
	case "animation":
		return "animation", true
	case "audio":
		return "audio", true
	case "document":
		return "document", true
	default:
		return "", false
	}
}

func (h *handler) sendDice(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.mediaExtraGateway(w)
	if !ok {
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	chatID, err := strconv.ParseInt(strings.TrimSpace(values["chat_id"]), 10, 64)
	if err != nil || chatID == 0 {
		writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
		return
	}
	msg, err := gateway.BotAPISendDice(r.Context(), botID, chatID, values["emoji"], apiBool(values["disable_notification"]), apiBool(values["protect_content"]), apiInt(values["reply_to_message_id"], 0), apiInt(values["message_thread_id"], 0))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, apiMessage(botID, msg, h.messageUsers(r, botID)))
}

func (h *handler) sendPoll(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.mediaExtraGateway(w)
	if !ok {
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	chatID, err := strconv.ParseInt(strings.TrimSpace(values["chat_id"]), 10, 64)
	if err != nil || chatID == 0 {
		writeAPIError(w, http.StatusBadRequest, "CHAT_ID_INVALID")
		return
	}
	input, ok := parseBotAPIPollInput(values, w)
	if !ok {
		return
	}
	msg, err := gateway.BotAPISendPoll(r.Context(), botID, chatID, input, apiBool(values["disable_notification"]), apiBool(values["protect_content"]), apiInt(values["reply_to_message_id"], 0), apiInt(values["message_thread_id"], 0))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	writeAPIOK(w, apiMessage(botID, msg, h.messageUsers(r, botID)))
}

func parseBotAPIPollInput(values map[string]string, w http.ResponseWriter) (domain.BotAPIPollInput, bool) {
	var input domain.BotAPIPollInput
	question, qEntities, err := botAPIFormattedTextRaw(values["question"], values["question_parse_mode"], values["question_entities"], domain.MaxPollQuestionLength, false)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return input, false
	}
	if strings.TrimSpace(question) == "" {
		writeAPIError(w, http.StatusBadRequest, "POLL_INVALID")
		return input, false
	}
	input.Question, input.QuestionEntities = question, qEntities
	var rawOptions []json.RawMessage
	if err := json.Unmarshal([]byte(values["options"]), &rawOptions); err != nil || len(rawOptions) < domain.MinPollAnswers || len(rawOptions) > domain.MaxPollAnswers {
		writeAPIError(w, http.StatusBadRequest, "POLL_INVALID")
		return input, false
	}
	for _, raw := range rawOptions {
		var optionString string
		if json.Unmarshal(raw, &optionString) == nil {
			if strings.TrimSpace(optionString) == "" || utf8.RuneCountInString(optionString) > domain.MaxPollAnswerTextLength {
				writeAPIError(w, http.StatusBadRequest, "POLL_INVALID")
				return input, false
			}
			input.Answers = append(input.Answers, domain.BotAPIPollAnswer{Text: optionString})
			continue
		}
		var option struct {
			Text         string          `json:"text"`
			ParseMode    string          `json:"text_parse_mode"`
			TextEntities json.RawMessage `json:"text_entities"`
		}
		if err := json.Unmarshal(raw, &option); err != nil || strings.TrimSpace(option.Text) == "" {
			writeAPIError(w, http.StatusBadRequest, "POLL_INVALID")
			return input, false
		}
		text, entities, err := botAPIFormattedTextRaw(option.Text, option.ParseMode, string(option.TextEntities), domain.MaxPollAnswerTextLength, false)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err.Error())
			return input, false
		}
		input.Answers = append(input.Answers, domain.BotAPIPollAnswer{Text: text, Entities: entities})
	}
	input.Anonymous = true
	if raw, present := values["is_anonymous"]; present {
		input.Anonymous = apiBool(raw)
	}
	switch strings.ToLower(strings.TrimSpace(values["type"])) {
	case "", "regular":
		input.Quiz = false
	case "quiz":
		input.Quiz = true
	default:
		writeAPIError(w, http.StatusBadRequest, "POLL_INVALID")
		return input, false
	}
	input.MultipleAnswers = apiBool(values["allows_multiple_answers"])
	input.CorrectOptionID = -1
	if raw, present := values["correct_option_id"]; present {
		id, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || id < 0 {
			writeAPIError(w, http.StatusBadRequest, "POLL_INVALID")
			return input, false
		}
		input.CorrectOptionID = id
	}
	if input.Quiz && input.CorrectOptionID < 0 {
		writeAPIError(w, http.StatusBadRequest, "POLL_INVALID")
		return input, false
	}
	input.OpenPeriod = apiInt(values["open_period"], 0)
	input.CloseDate = apiInt(values["close_date"], 0)
	if input.OpenPeriod != 0 && input.CloseDate != 0 {
		writeAPIError(w, http.StatusBadRequest, "POLL_INVALID")
		return input, false
	}
	if input.OpenPeriod != 0 && (input.OpenPeriod < domain.MinPollClosePeriod || input.OpenPeriod > domain.MaxPollClosePeriod) {
		writeAPIError(w, http.StatusBadRequest, "POLL_INVALID")
		return input, false
	}
	input.ShuffleAnswers = apiBool(values["shuffle_answers"])
	input.RevotingDisabled = apiBool(values["allows_revoting"]) == false && values["allows_revoting"] != ""
	input.HideResults = apiBool(values["hide_results_until_close"])
	if raw := strings.TrimSpace(values["explanation"]); raw != "" {
		if !input.Quiz {
			writeAPIError(w, http.StatusBadRequest, "POLL_INVALID")
			return input, false
		}
		explanation, entities, err := botAPIFormattedTextRaw(raw, values["explanation_parse_mode"], values["explanation_entities"], domain.MaxPollSolutionLength, false)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err.Error())
			return input, false
		}
		input.Explanation, input.ExplanationEntities = explanation, entities
	}
	return input, true
}

func (h *handler) stopPoll(w http.ResponseWriter, r *http.Request, botID int64) {
	gateway, ok := h.mediaExtraGateway(w)
	if !ok {
		return
	}
	values, err := requestValues(r)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST")
		return
	}
	chatID, messageID, ok := botAPIChatAndMessageID(values, w)
	if !ok {
		return
	}
	poll, err := gateway.BotAPIStopPoll(r.Context(), botID, chatID, messageID)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, apiErrorDescription(err))
		return
	}
	users := map[int64]domain.User{}
	if self, err := h.gateway.BotAPISelf(r.Context(), botID); err == nil && self.ID != 0 {
		users[self.ID] = self
	}
	writeAPIOK(w, apiPoll(botID, poll, users))
}
