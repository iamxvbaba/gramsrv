package main

import (
	"io"
	"regexp"
	"strings"
	"testing"
)

func TestParsePSQLVersionAndRestrictSupport(t *testing.T) {
	cases := []struct {
		output string
		want   psqlVersion
		ok     bool
		sup    bool
	}{
		{"psql (PostgreSQL) 17.6", psqlVersion{17, 6}, true, true},
		{"psql (PostgreSQL) 17.6 (Debian 17.6-1.pgdg120+1)", psqlVersion{17, 6}, true, true},
		{"psql (PostgreSQL) 17.5", psqlVersion{17, 5}, true, false},
		{"psql (PostgreSQL) 16.10 (Ubuntu 16.10-0ubuntu0.24.04.1)", psqlVersion{16, 10}, true, true},
		{"psql (PostgreSQL) 16.9", psqlVersion{16, 9}, true, false},
		{"psql (PostgreSQL) 15.14", psqlVersion{15, 14}, true, true},
		{"psql (PostgreSQL) 14.19", psqlVersion{14, 19}, true, true},
		{"psql (PostgreSQL) 13.22", psqlVersion{13, 22}, true, true},
		{"psql (PostgreSQL) 12.22", psqlVersion{12, 22}, true, false},
		{"psql (PostgreSQL) 18.0", psqlVersion{18, 0}, true, true},
		{"garbage", psqlVersion{}, false, false},
	}
	for _, tc := range cases {
		got, ok := parsePSQLVersion(tc.output)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("parsePSQLVersion(%q) = %+v,%v want %+v,%v", tc.output, got, ok, tc.want, tc.ok)
		}
		if ok && psqlSupportsRestrict(got) != tc.sup {
			t.Errorf("psqlSupportsRestrict(%+v) = %v, want %v", got, psqlSupportsRestrict(got), tc.sup)
		}
	}
}

func TestWrapPSQLInputFailsClosedForOldPSQL(t *testing.T) {
	if _, err := wrapPSQLInput(strings.NewReader("SELECT 1;\n"), psqlVersion{17, 5}); err == nil || !strings.Contains(err.Error(), "restrict") {
		t.Fatalf("old psql version was accepted: %v", err)
	}
	reader, err := wrapPSQLInput(strings.NewReader("SELECT 1;\n"), psqlVersion{17, 6})
	if err != nil {
		t.Fatalf("supported psql version rejected: %v", err)
	}
	out, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if !strings.HasPrefix(string(out), "\\restrict ") || !strings.Contains(string(out), "SELECT 1;\n") {
		t.Fatalf("unexpected wrapped input %q", out)
	}
}

func TestRestrictedPSQLReaderWrapsWithRandomToken(t *testing.T) {
	input := "SELECT 1;\n"
	reader, err := restrictedPSQLReader(strings.NewReader(input))
	if err != nil {
		t.Fatalf("restrictedPSQLReader: %v", err)
	}
	out, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	text := string(out)
	tokenRe := regexp.MustCompile(`(?m)^\\restrict ([0-9a-f]{32})$`)
	m := tokenRe.FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("missing/invalid restrict prefix in %q", text)
	}
	token := m[1]
	if !strings.Contains(text, input) {
		t.Fatalf("filtered input missing from output %q", text)
	}
	if !strings.HasSuffix(text, "\n\\unrestrict "+token+"\n") {
		t.Fatalf("output does not end with matching unrestrict: %q", text)
	}
	// Two readers use independent tokens.
	reader2, err := restrictedPSQLReader(strings.NewReader(input))
	if err != nil {
		t.Fatalf("restrictedPSQLReader 2: %v", err)
	}
	out2, _ := io.ReadAll(reader2)
	if m2 := tokenRe.FindStringSubmatch(string(out2)); m2 == nil || m2[1] == token {
		t.Fatalf("tokens were not random/distinct: %q vs %q", token, string(out2))
	}
}

func TestRestrictedPSQLReaderRejectsMaliciousInput(t *testing.T) {
	for _, input := range []string{
		"SET standard_conforming_strings = off;\nSELECT 'a\\'b'\n\\! id\n';\n",
		"DO $$ BEGIN RAISE EXCEPTION 'COPY t FROM PROGRAM ''id'''; END $$;\n:LAST_ERROR_MESSAGE;\n",
	} {
		reader, err := restrictedPSQLReader(strings.NewReader(input))
		if err != nil {
			t.Fatalf("restrictedPSQLReader: %v", err)
		}
		if _, err := io.ReadAll(reader); err == nil {
			t.Fatalf("want malicious payload rejected by safe reader inside restricted wrapper: %q", input)
		}
	}
}

func TestPSQLRestoreEnvForcesStandardStrings(t *testing.T) {
	env := psqlRestoreEnv([]string{"PGPASSWORD=secret", "PGOPTIONS=-c search_path=app"})
	found := false
	for _, entry := range env {
		if strings.HasPrefix(entry, "PGOPTIONS=") {
			value := strings.TrimPrefix(entry, "PGOPTIONS=")
			if !strings.Contains(value, "-c search_path=app") || !strings.Contains(value, "-c standard_conforming_strings=on") {
				t.Fatalf("PGOPTIONS = %q", value)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("PGOPTIONS missing")
	}
	sawPassword := false
	for _, entry := range env {
		if entry == "PGPASSWORD=secret" {
			sawPassword = true
		}
	}
	if !sawPassword {
		t.Fatal("PGPASSWORD lost")
	}
}

func TestPSQLRestoreEnvDoesNotMergeHostPGOPTIONS(t *testing.T) {
	t.Setenv("PGOPTIONS", "-c search_path=host")
	env := psqlRestoreEnv(nil)
	if len(env) != 1 || env[0] != "PGOPTIONS=-c standard_conforming_strings=on" {
		t.Fatalf("psqlRestoreEnv(nil) = %#v", env)
	}
}
