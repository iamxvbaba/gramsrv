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
		// Attacker-supplied restrict/unrestrict lines are never trusted; the
		// restore layer injects its own random-token pair.
		"\\restrict abc123\n",
		"SELECT 1;\n\\unrestrict abc123\n",
		"SELECT 1\n\\restrict abc123\n",
		// standard_conforming_strings desync (R1): under off, the inner quote
		// is escaped, so psql treats the next line as a meta-command.
		"SET standard_conforming_strings = off;\nSELECT 'a\\'b'\n\\! id\n';\n",
		"SET standard_conforming_strings = off;\nSELECT 'a\\'b'\nCOPY t FROM PROGRAM 'id';\n';\n",
		"SELECT set_config('standard_conforming_strings','off',false);\nSELECT 'a\\'b'\n\\! id\n';\n",
		"DO $$ BEGIN PERFORM set_config('standard_conforming_strings','off',false); END $$;\nSELECT 'a\\'b'\n\\! id\n';\n",
		// Ambiguous plain-string backslash quoting is rejected rather than
		// guessed (could be valid standard-on SQL, but fail closed).
		"SELECT 'C:\\';\n",
		// Divergence + mode switch + later lexer desync attempt.
		"SELECT 'C:\\';\n-- ' /*\nSET standard_conforming_strings = off;\nSELECT 'a\\'b'\n\\! id\n",
		// psql expands plain :name variables and rescans the value as SQL.
		// LAST_ERROR_MESSAGE can carry an attacker-chosen RAISE message into
		// COPY ... FROM PROGRAM even inside \restrict.
		"DO $$ BEGIN RAISE EXCEPTION 'COPY t FROM PROGRAM ''id'''; END $$;\n:LAST_ERROR_MESSAGE;\n",
		"SELECT :foo;\n",
		"SELECT :LAST_ERROR_MESSAGE;\n",
		"SELECT arr[1:2];\n",
		// psql only records the first eight identifiers of a statement for
		// COPY FROM STDIN detection; a longer invalid prefix must not trick the
		// filter into treating following meta-commands as COPY data.
		"COPY a b c d e f g FROM STDIN;\n\\! id\n",
		// A semicolon inside a SQL-standard function body does not end the
		// statement for psql; a COPY header nested there must not switch the
		// filter into copy mode while psql is still scanning SQL.
		"CREATE FUNCTION f() RETURNS void LANGUAGE SQL BEGIN ATOMIC\nSELECT 1;\nCOPY t FROM STDIN;\nEND;\n\\! id\n",
		// Unterminated lexical constructs and COPY data fail closed at EOF.
		"SELECT 'unterminated;\n",
		"SELECT \"unterminated;\n",
		"/* unterminated\n",
		"SELECT $q$\nunterminated;\n",
		"COPY t FROM STDIN;\ndata\n",
		// A line comment ends at CR inside a CRLF/mixed line; psql would treat
		// the text after CR as a meta-command.
		"-- comment\r\\! id\n",
		// A UTF-8 BOM would be stripped by psql only under UTF-8 encoding.
		"\xef\xbb\xbfSELECT 1;\n",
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
		"SET standard_conforming_strings = on;\nSELECT 1;\n",
		// Type casts and colon text inside quoted literals are not psql
		// variable references.
		"SELECT '12:30'::text, $q$:LAST_ERROR_MESSAGE$q$, ':' AS colon;\n",
		"SELECT B'0101', X'ff', U&'d\\0061t\\+000061', N'abc';\n",
		"SELECT U&\"d\\0061t\";\n",
		// psql records STDIN and STDOUT with the same marker for COPY
		// detection, so a FROM STDOUT header still needs an end-of-copy line.
		"COPY t FROM STDOUT;\n\\.\n",
		// Legitimate multi-line SQL with backslashes inside literals/comments is
		// not a psql meta-command.
		"SELECT 'line one\n\\! still inside the string\nline three';\n",
		"SELECT $tag$\n\\! inside dollar quotes\n$tag$;\n",
		"SELECT $\xc3\xa9$\n\\! inside unicode-tag dollar quotes\n$\xc3\xa9$;\n",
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
