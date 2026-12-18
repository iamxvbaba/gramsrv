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
		"COPY t FROM\nPROGRAM 'id';\n",
		"COPY (SELECT 1) TO PROGRAM 'id';\n",
		"COPY (SELECT 1)\nTO\nPROGRAM 'id';\n",
		"COPY t FROM /* hidden */ PROGRAM 'id';\n",
		// A fake COPY header inside a string, comment or dollar-quoted body must
		// never switch the reader into verbatim copy mode.
		"SELECT '\nCOPY t FROM stdin;\n';\n\\! id\n\\.\n",
		"/*\nCOPY t FROM stdin;\n*/\n\\! id\n\\.\n",
		"SELECT $q$\nCOPY t FROM stdin;\n$q$;\n\\! id\n\\.\n",
		// Standalone end-of-copy is only meaningful inside a COPY data block.
		"\\.\n",
		// Meta-commands after a pending statement are not allowed either.
		"SELECT 1\n\\restrict abc123\n",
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
		// Legitimate multi-line SQL with backslashes inside literals/comments is
		// not a psql meta-command.
		"SELECT 'line one\n\\! still inside the string\nline three';\n",
		"SELECT $tag$\n\\! inside dollar quotes\n$tag$;\n",
		"/*\n\\! inside a block comment\n*/\nSELECT 1;\n",
		"SELECT E'it\\'s \\! ok';\n",
		// Multi-line COPY header and a FROM inside a subquery are valid SQL.
		"COPY public.t (\n a,\n b\n) FROM stdin;\ndata line\n\\.\n",
		"COPY (SELECT 1 FROM program) TO STDOUT;\n",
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
