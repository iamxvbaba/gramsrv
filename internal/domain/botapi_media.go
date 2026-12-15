package domain

// BotAPIMediaGroupItem is one element of a Bot API sendMediaGroup album.
type BotAPIMediaGroupItem struct {
	Kind                  string
	File                  BotAPIFileInput
	Caption               string
	Entities              []MessageEntity
	ShowCaptionAboveMedia bool
}

// BotAPIPollAnswer is one answer of a Bot API sendPoll.
type BotAPIPollAnswer struct {
	Text     string
	Entities []MessageEntity
}

// BotAPIPollInput is the protocol-neutral input of the Bot API sendPoll method.
type BotAPIPollInput struct {
	Question            string
	QuestionEntities    []MessageEntity
	Answers             []BotAPIPollAnswer
	Anonymous           bool
	MultipleAnswers     bool
	Quiz                bool
	CorrectOptionID     int
	Explanation         string
	ExplanationEntities []MessageEntity
	OpenPeriod          int
	CloseDate           int
	ShuffleAnswers      bool
	RevotingDisabled    bool
	HideResults         bool
}
