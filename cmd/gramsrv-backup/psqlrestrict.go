package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
)

// psqlVersion is a parsed psql --version major.minor.
type psqlVersion struct {
	major int
	minor int
}

// parsePSQLVersion parses output such as "psql (PostgreSQL) 17.6" or
// "psql (PostgreSQL) 16.10 (Debian 16.10-1.pgdg120+1)".
func parsePSQLVersion(output string) (psqlVersion, bool) {
	s := strings.TrimSpace(output)
	if i := strings.Index(s, "PostgreSQL)"); i >= 0 {
		s = strings.TrimSpace(s[i+len("PostgreSQL)"):])
	}
	if s == "" {
		return psqlVersion{}, false
	}
	i := 0
	for i < len(s) && (s[i] < '0' || s[i] > '9') {
		i++
	}
	if i == len(s) {
		return psqlVersion{}, false
	}
	start := i
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	major, err := atoiDigits(s[start:i])
	if err != nil {
		return psqlVersion{}, false
	}
	minor := 0
	if i < len(s) && s[i] == '.' {
		i++
		start = i
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i > start {
			minor, err = atoiDigits(s[start:i])
			if err != nil {
				return psqlVersion{}, false
			}
		}
	}
	return psqlVersion{major: major, minor: minor}, true
}

func atoiDigits(s string) (int, error) {
	if s == "" {
		return 0, fmt.Errorf("empty number")
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("not digits: %q", s)
		}
		n = n*10 + int(s[i]-'0')
	}
	return n, nil
}

// psqlSupportsRestrict reports whether psql has \restrict/\unrestrict (the
// CVE-2025-8714 fix, first shipped in the 2025-08-14 minor releases).
func psqlSupportsRestrict(v psqlVersion) bool {
	switch v.major {
	case 13:
		return v.minor >= 22
	case 14:
		return v.minor >= 19
	case 15:
		return v.minor >= 14
	case 16:
		return v.minor >= 10
	case 17:
		return v.minor >= 6
	default:
		return v.major >= 18
	}
}

// wrapPSQLInput builds the psql stdin stream for an untrusted restore. The
// psql-side \restrict envelope is required: it is the primary defense against
// psql scanner desynchronization (encoding changes, variables, future lexer
// differences), while the Go filter inside it adds defense in depth and blocks
// SQL-level COPY ... FROM/TO PROGRAM. Older psql versions fail closed.
func wrapPSQLInput(r io.Reader, version psqlVersion) (io.Reader, error) {
	if !psqlSupportsRestrict(version) {
		return nil, fmt.Errorf("psql %d.%d does not support \\restrict; restore requires psql 17.6+, 16.10+, 15.14+, 14.19+, 13.22+, or 18+", version.major, version.minor)
	}
	return restrictedPSQLReader(r)
}

// restrictedPSQLReader wraps the filtered SQL stream in psql's restricted mode
// with a random per-restore key. While restricted, psql refuses every
// meta-command except the matching \unrestrict at the end. The token never
// comes from the bundle.
func restrictedPSQLReader(r io.Reader) (io.Reader, error) {
	tokenBytes := make([]byte, 16)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, fmt.Errorf("generate psql restrict token: %w", err)
	}
	token := hex.EncodeToString(tokenBytes)
	prefix := "\\restrict " + token + "\n"
	// Leading newline terminates any unterminated final line/comment in the
	// untrusted input before our own \unrestrict line is read.
	suffix := "\n\\unrestrict " + token + "\n"
	return io.MultiReader(strings.NewReader(prefix), newPSQLSafeReader(r), strings.NewReader(suffix)), nil
}

// psqlRestoreEnv returns env plus a PGOPTIONS that forces
// standard_conforming_strings=on for the restore connection while preserving
// any PGOPTIONS passed in env. A PGOPTIONS inherited from the host process is
// intentionally not merged: in docker mode it does not belong to the
// container, and in local mode the appended PGOPTIONS entry overrides it.
func psqlRestoreEnv(env []string) []string {
	options := ""
	for _, entry := range env {
		if strings.HasPrefix(entry, "PGOPTIONS=") {
			options = strings.TrimPrefix(entry, "PGOPTIONS=")
		}
	}
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if strings.HasPrefix(entry, "PGOPTIONS=") {
			continue
		}
		out = append(out, entry)
	}
	const required = "-c standard_conforming_strings=on"
	if strings.TrimSpace(options) == "" {
		options = required
	} else {
		options = strings.TrimSpace(options) + " " + required
	}
	return append(out, "PGOPTIONS="+options)
}
