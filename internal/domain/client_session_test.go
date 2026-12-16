package domain

import "testing"

func TestClientSessionMetadataPreferredLanguage(t *testing.T) {
	for _, test := range []struct {
		name string
		in   ClientSessionMetadata
		want string
	}{
		{name: "lang code wins", in: ClientSessionMetadata{LangCode: "RU-ru", SystemLangCode: "en-US"}, want: "ru"},
		{name: "system fallback", in: ClientSessionMetadata{SystemLangCode: "pt_BR"}, want: "pt"},
		{name: "invalid primary subtag", in: ClientSessionMetadata{LangCode: "1234"}, want: ""},
		{name: "empty", in: ClientSessionMetadata{}, want: ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := test.in.PreferredLanguage(); got != test.want {
				t.Fatalf("PreferredLanguage() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestBuildChannelStatsLanguagesFoldsUnknownAndSorts(t *testing.T) {
	got := BuildChannelStatsLanguages(map[string]int{
		"RU-ru": 2,
		"en":    2,
		"und":   1,
		"":      3,
		"bad!":  1,
		"zz":    0,
	})
	want := []ChannelStatsLanguageCount{
		{Language: UnknownStatsLanguage, Count: 5},
		{Language: "en", Count: 2},
		{Language: "ru", Count: 2},
	}
	if len(got) != len(want) {
		t.Fatalf("languages = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("languages[%d] = %+v, want %+v (all=%+v)", i, got[i], want[i], got)
		}
	}
}
