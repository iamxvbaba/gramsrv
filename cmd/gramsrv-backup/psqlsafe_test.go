package main

import (
	"io"
	"strings"
	"testing"
)

func TestPSQLSafeReaderRejectsMetaCommands(t *testing.T) {
	rejected := []string{
		"\\! id\n",
		"SELECT 1;\n\\! id\n",
		"\\i /etc/passwd\n",
		"SELECT 1 \\g\n",
		"\\copy t FROM '/etc/passwd'\n",
		"COPY t FROM PROGRAM 'id';\n",
	}
	for _, input := range rejected {
		_, err := io.ReadAll(newPSQLSafeReader(strings.NewReader(input)))
		if err == nil {
			t.Errorf("psql input %q was accepted", input)
		}
	}
	allowed := []string{
		`SELECT '\!' AS literal;` + "\n",
		`SELECT $tag$\!$tag$;` + "\n",
		"COPY public.t (a) FROM stdin;\n\\! looks like data\n\\.\nSELECT 1;\n",
		"\\restrict abc123\nSELECT 1;\n\\unrestrict abc123\n",
	}
	for _, input := range allowed {
		got, err := io.ReadAll(newPSQLSafeReader(strings.NewReader(input)))
		if err != nil {
			t.Errorf("psql input %q rejected: %v", input, err)
			continue
		}
		if string(got) != input {
			t.Errorf("psql input changed: got %q want %q", got, input)
		}
	}
}
