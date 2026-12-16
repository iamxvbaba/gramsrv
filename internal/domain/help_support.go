package domain

// HelpSupportInfo is the per-support-user info returned by help.getUserInfo and
// written by help.editUserInfo.
type HelpSupportInfo struct {
	Message  string
	Entities []MessageEntity
	Author   string
	Date     int
}
