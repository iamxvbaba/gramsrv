package postgres

import "fmt"

// pgChannelTopicMatch returns a SQL predicate matching channel_messages rows
// belonging to forum topic topParam. Topic 1 (General) owns messages without
// an explicit topic placement (reply_to_top_id = 0) as well as explicit
// General placements (reply_to_top_id = 1), including replies whose
// reply_to_msg_id is non-zero. Other topics resolve reply_to_msg_id only as
// the fallback for legacy rows without reply_to_top_id.
func pgChannelTopicMatch(alias, topParam string) string {
	prefix := ""
	if alias != "" {
		prefix = alias + "."
	}
	idCol := prefix + "id"
	topCol := prefix + "reply_to_top_id"
	replyCol := prefix + "reply_to_msg_id"
	return fmt.Sprintf(
		"(%[1]s = %[2]s OR ((%[2]s = 1 AND COALESCE(%[3]s, 0) IN (0, 1)) OR (%[2]s <> 1 AND COALESCE(NULLIF(%[3]s, 0), NULLIF(%[4]s, 0), 0) = %[2]s)))",
		idCol, topParam, topCol, replyCol)
}
