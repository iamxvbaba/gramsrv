package domain

import "errors"

// ErrPeerSpamInvalid reports a malformed per-user peer spam marking (a zero
// user, an empty peer type or a zero peer id).
var ErrPeerSpamInvalid = errors.New("peer spam invalid")
