package domain

import "strings"

// ClientSessionMetadata is request-scoped initConnection/session context for
// in-process features such as localized service bots. It is deliberately not a
// durable message field and must never be exposed through the public Bot API.
type ClientSessionMetadata struct {
	AuthKeyID      [8]byte
	SessionID      int64
	SystemLangCode string
	LangPack       string
	LangCode       string
}

// PreferredLanguage returns a normalized BCP-47 primary language subtag.
// Telegram clients normally send lang_code, with system_lang_code as fallback.
func (m ClientSessionMetadata) PreferredLanguage() string {
	value := strings.TrimSpace(m.LangCode)
	if value == "" {
		value = strings.TrimSpace(m.SystemLangCode)
	}
	return NormalizeUserLanguage(value)
}

// NormalizeUserLanguage reduces a client or persisted language tag to a
// lowercase primary subtag suitable for aggregate statistics. Only ASCII
// alphabetic primary subtags of 2-8 letters are accepted; undetermined or
// malformed values return "" so callers report them as unknown rather than
// inventing a language.
func NormalizeUserLanguage(value string) string {
	value = strings.ToLower(strings.TrimSpace(strings.ReplaceAll(value, "_", "-")))
	if at := strings.IndexByte(value, '-'); at >= 0 {
		value = value[:at]
	}
	if len(value) < 2 || len(value) > 8 || value == "und" || value == "unknown" {
		return ""
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 'a' || value[i] > 'z' {
			return ""
		}
	}
	return value
}
