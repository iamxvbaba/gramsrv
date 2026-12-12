package domain

import (
	"errors"
	"strings"
)

// NewsFeedMode is the deployment's News feed availability (TELESRV_NEWS_FEED).
// It is published to clients as the app-config news_feed key and enforced
// server-side on the feed.* family and the for_news join.
type NewsFeedMode string

const (
	// NewsFeedEnabled opens the News feed to every account.
	NewsFeedEnabled NewsFeedMode = "enabled"
	// NewsFeedPremium restricts the News feed to active Premium subscribers.
	NewsFeedPremium NewsFeedMode = "premium"
	// NewsFeedDisabled turns the News feed off for every account.
	NewsFeedDisabled NewsFeedMode = "disabled"
)

// ParseNewsFeedMode parses a TELESRV_NEWS_FEED value case-insensitively. ok is
// false for an unknown value so the caller can reject or default it.
func ParseNewsFeedMode(value string) (NewsFeedMode, bool) {
	switch NewsFeedMode(strings.ToLower(strings.TrimSpace(value))) {
	case NewsFeedEnabled:
		return NewsFeedEnabled, true
	case NewsFeedPremium:
		return NewsFeedPremium, true
	case NewsFeedDisabled:
		return NewsFeedDisabled, true
	default:
		return "", false
	}
}

// ResolveNewsFeedMode resolves a configured mode for the serving paths. An unset
// (empty) value is disabled, so a programmatically-built config that never sets
// the mode fails closed; the config loader resolves an unset TELESRV_NEWS_FEED to
// the enabled default explicitly, so a normal deployment is unaffected. A valid
// value is itself; a non-empty unrecognised value is disabled, so a typo fails
// closed. The config loader additionally rejects an unrecognised
// TELESRV_NEWS_FEED at startup.
func ResolveNewsFeedMode(value string) NewsFeedMode {
	if strings.TrimSpace(value) == "" {
		return NewsFeedDisabled
	}
	if mode, ok := ParseNewsFeedMode(value); ok {
		return mode
	}
	return NewsFeedDisabled
}

// Layer 235 feed bounds. They keep pagination and telemetry work deterministic
// and independent of how many channels a viewer follows.
const (
	// MaxFeedChannels is the number of candidate channels considered for one
	// feed page.
	MaxFeedChannels = 100
	// MaxFeedLimit is the largest page size accepted by feed.getFeed.
	MaxFeedLimit = 100
	// MaxFeedInterestCategories bounds the selected interest category set.
	MaxFeedInterestCategories = 100
	// MaxFeedEvents bounds the input feed event vector of
	// messages.reportFeedEvents.
	MaxFeedEvents = 100
	// MaxFeedEventStringLength bounds the free-form strings of an input feed
	// event (action, surface, kind, role).
	MaxFeedEventStringLength = 128
	// MaxForYouChannels is the number of public broadcast channels considered
	// when assembling the For-You feed.
	MaxForYouChannels = 50
	// MaxForYouItems bounds the For-You feed item count.
	MaxForYouItems = 100
	// MaxFeedSourceFolders bounds the FeedSourcesSettings.filter_ids vector so a
	// single getFeed cannot force one dialog query per requested folder.
	MaxFeedSourceFolders = 8
)

// ErrFeedInvalid reports malformed or out-of-range feed input.
var ErrFeedInvalid = errors.New("feed invalid")
