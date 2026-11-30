package main

import (
	"encoding/json"
	"testing"
)

// The storage object list builds ORDER BY from operator-supplied sort/order
// tokens, so the whitelist is the only thing keeping arbitrary text out of the
// query. Cover the accepted tokens and the rejected ones.
func TestStorageObjectOrderClause(t *testing.T) {
	cases := []struct {
		sort, order string
		want        string
		ok          bool
	}{
		{"", "", "size DESC, object_key ASC", true},
		{"size", "asc", "size ASC, object_key ASC", true},
		{"size", "desc", "size DESC, object_key ASC", true},
		{"created", "asc", "created_at ASC, object_key ASC", true},
		{"references", "desc", "reference_count DESC, object_key ASC", true},
		{"type", "asc", "mime_type ASC, object_key ASC", true},
		{"key", "desc", "object_key DESC", true},
		{"key", "asc", "object_key ASC", true},
		{"size; DROP TABLE file_blobs", "", "", false},
		{"size", "sideways", "", false},
	}
	for _, tc := range cases {
		got, ok := storageObjectOrderClause(tc.sort, tc.order)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("storageObjectOrderClause(%q,%q)=(%q,%v), want (%q,%v)", tc.sort, tc.order, got, ok, tc.want, tc.ok)
		}
	}
}

// SizeBytes and ReferenceCount are int64 and must cross the BFF as decimal
// strings, like every other snowflake-sized field, so the SPA's BigInt math and
// the API contract stay consistent.
func TestStorageObjectRowJSONKeepsBigIntegersAsStrings(t *testing.T) {
	raw, err := json.Marshal(StorageObjectRow{
		Backend:        "localfs",
		ObjectKey:      "abc",
		SizeBytes:      9007199254740993, // 2^53+1, not representable as a JS number
		ReferenceCount: 12,
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded["SizeBytes"] != "9007199254740993" {
		t.Fatalf("SizeBytes=%v, want decimal string", decoded["SizeBytes"])
	}
	if decoded["ReferenceCount"] != "12" {
		t.Fatalf("ReferenceCount=%v, want decimal string", decoded["ReferenceCount"])
	}
}
