package domain

import (
	"encoding/json"
	"testing"
)

// ChannelAdminRights has no json tags: existing channel_members /
// community_members JSONB rows and raw SQL predicates use the Go field names
// (PascalCase). Bot API default-rights persistence must not change this shape.
func TestChannelAdminRightsKeepPascalCaseJSON(t *testing.T) {
	var rights ChannelAdminRights
	raw := []byte(`{"ChangeInfo":true,"PostMessages":true,"ManageDirectMessages":true,"Anonymous":true}`)
	if err := json.Unmarshal(raw, &rights); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !rights.ChangeInfo || !rights.PostMessages || !rights.ManageDirectMessages || !rights.Anonymous {
		t.Fatalf("rights lost during unmarshal: %+v", rights)
	}
	encoded, err := json.Marshal(rights)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var keys map[string]bool
	if err := json.Unmarshal(encoded, &keys); err != nil {
		t.Fatalf("decode keys: %v", err)
	}
	if !keys["ChangeInfo"] || !keys["ManageDirectMessages"] {
		t.Fatalf("serialized keys changed: %s", encoded)
	}
	if _, snake := keys["change_info"]; snake {
		t.Fatalf("unexpected snake_case key in shared admin rights: %s", encoded)
	}
}
