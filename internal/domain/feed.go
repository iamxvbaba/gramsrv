package domain

import "errors"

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
)

// ErrFeedInvalid reports malformed or out-of-range feed input.
var ErrFeedInvalid = errors.New("feed invalid")
