package domain

import (
	"reflect"
	"strings"
	"testing"
)

func TestDetectAutomaticMessageEntitiesUsesUTF16AndWhitespaceBoundaries(t *testing.T) {
	message := "اعلان 🚀\n\n@matrixG"
	want := []MessageEntity{{Type: MessageEntityMention, Offset: 10, Length: 8}}
	if got := DetectAutomaticMessageEntities(message, nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("entities = %+v, want %+v", got, want)
	}
}

func TestDetectAutomaticMessageEntitiesCoversLexicalTypes(t *testing.T) {
	message := "@alice #golang $USD /help@matrix_bot"
	want := []MessageEntity{
		{Type: MessageEntityMention, Offset: 0, Length: 6},
		{Type: MessageEntityHashtag, Offset: 7, Length: 7},
		{Type: MessageEntityCashtag, Offset: 15, Length: 4},
		{Type: MessageEntityBotCommand, Offset: 20, Length: 16},
	}
	if got := DetectAutomaticMessageEntities(message, nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("entities = %+v, want %+v", got, want)
	}
}

func TestDetectAutomaticMessageEntitiesSkipsEmailURLsAndOccupiedRanges(t *testing.T) {
	message := "mail bob@example.com https://t.me/@scam github.com/@other @real"
	got := DetectAutomaticMessageEntities(message, []MessageEntitySpan{{Offset: 58, Length: 5}})
	want := []MessageEntity{{Type: MessageEntityEmail, Offset: 5, Length: 15}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("entities = %+v, want %+v", got, want)
	}
}

func TestDetectAutomaticMessageEntitiesEmailAndPhone(t *testing.T) {
	message := "call +1 (555) 123-4567 or mail a.b@example.org now"
	got := DetectAutomaticMessageEntities(message, nil)
	want := []MessageEntity{
		{Type: MessageEntityEmail, Offset: 31, Length: 15},
		{Type: MessageEntityPhone, Offset: 5, Length: 17},
	}
	// Phone precedes email in detector order but accept() preserves that order.
	if len(got) != 2 {
		t.Fatalf("entities = %+v, want email and phone", got)
	}
	foundEmail, foundPhone := false, false
	for _, entity := range got {
		if entity.Type == MessageEntityEmail && entity.Offset == 31 && entity.Length == 15 {
			foundEmail = true
		}
		if entity.Type == MessageEntityPhone && entity.Offset == 5 && entity.Length == 17 {
			foundPhone = true
		}
	}
	if !foundEmail || !foundPhone {
		t.Fatalf("entities = %+v, want %+v", got, want)
	}
}

func TestDetectAutomaticMessageEntitiesMentionBoundaries(t *testing.T) {
	tests := []struct {
		name    string
		message string
		want    []MessageEntity
	}{
		{
			name:    "maximum username length",
			message: "\n@" + strings.Repeat("a", 32),
			want:    []MessageEntity{{Type: MessageEntityMention, Offset: 1, Length: 33}},
		},
		{
			name:    "username too long",
			message: "@" + strings.Repeat("a", 33),
		},
		{
			name:    "unicode word prefix",
			message: "نام@matrixG",
		},
		{
			name:    "duplicate at prefix",
			message: "@@matrixG",
		},
		{
			name:    "punctuation boundary",
			message: "(@matrixG)",
			want:    []MessageEntity{{Type: MessageEntityMention, Offset: 1, Length: 8}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := DetectAutomaticMessageEntities(tt.message, nil); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("entities = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestDetectAutomaticMessageEntitiesCapsDerivedEntities(t *testing.T) {
	message := strings.Repeat("@a ", MaxMessageEntityCount+1)
	got := DetectAutomaticMessageEntities(message, nil)
	if len(got) != MaxMessageEntityCount {
		t.Fatalf("entity count = %d, want %d", len(got), MaxMessageEntityCount)
	}
}
