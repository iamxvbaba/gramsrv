package domain

import "errors"

var (
	ErrHelpSupportInfoInvalid     = errors.New("help support info invalid")
	ErrHelpSupportInfoUnavailable = errors.New("help support info store unavailable")
)

// HelpSupportInfo is the per-support-user info returned by help.getUserInfo and
// written by help.editUserInfo.
type HelpSupportInfo struct {
	Message  string
	Entities []MessageEntity
	Author   string
	Date     int
}
