package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"strings"
)

// psql interprets backslash meta-commands in script input, including \! which
// executes a shell command as the restore user. Restore input comes from an
// untrusted bundle, so the SQL stream is passed through this filter before it
// reaches psql:
//   - SQL lexical state (single/double quotes, E-string escapes, dollar-quoted
//     bodies, line comments and nested block comments) is tracked across lines
//     under BOTH standard_conforming_strings modes; the two parses must stay
//     compatible or the input is refused as ambiguous;
//   - COPY ... FROM stdin data blocks are passed verbatim until the \. line,
//     but copy mode is only entered for a top-level COPY ... FROM STDIN
//     statement discovered by the tokenizer (never for text inside a string or
//     comment);
//   - COPY ... FROM PROGRAM / TO PROGRAM is rejected token-wise across lines
//     and comments;
//   - every backslash outside SQL strings/comments/dollar-quotes is refused,
//     including attacker-supplied \restrict / \unrestrict lines.
//
// Restore additionally wraps this stream in a random \restrict token when the
// psql version supports it (a second, psql-side defense against any scanner
// desynchronization).
type psqlLexState struct {
	singleQuote  bool
	escapeString bool
	rawQuote     bool // B'...'/X'...' literals: a quote always ends the literal
	doubleQuote  bool
	dollarTag    string
	blockDepth   int
}

// compatible reports whether a and b describe the same psql scanner state.
// The only expected difference between the two models is escapeString inside
// an ordinary single-quoted string, which is exactly the mode-dependent
// behavior being modeled; any other difference means the input's quoting is
// genuinely ambiguous.
func (a psqlLexState) compatible(b psqlLexState) bool {
	if a.singleQuote != b.singleQuote || a.rawQuote != b.rawQuote ||
		a.doubleQuote != b.doubleQuote || a.dollarTag != b.dollarTag || a.blockDepth != b.blockDepth {
		return false
	}
	if a.singleQuote && !a.rawQuote {
		return true
	}
	return a.escapeString == b.escapeString
}

// psqlStmtState mirrors the statement tracking in psqlscan.l: the first eight
// identifiers of a statement (outside parentheses), the BEGIN/CASE/END depth of
// CREATE [OR REPLACE] FUNCTION/PROCEDURE, and the token following FROM/TO in a
// COPY statement (used to reject PROGRAM).
type psqlStmtState struct {
	idents     [8]byte
	identCount int
	depth      int
	beginDepth int
	copyExpect string // "FROM" or "TO" at top level awaiting the next token
}

// psqlScanner is one lexical model of psql's scanner. escapeOrdinary models
// standard_conforming_strings=off, where ordinary '...' strings allow backslash
// escapes like escape strings.
type psqlScanner struct {
	escapeOrdinary bool
	state          psqlLexState
	stmt           psqlStmtState
	inCopy         bool
	tokenErr       error
}

type psqlSafeReader struct {
	r         *bufio.Reader
	out       bytes.Buffer
	on        psqlScanner
	off       psqlScanner
	firstLine bool
	done      bool
	err       error
}

func newPSQLSafeReader(r io.Reader) *psqlSafeReader {
	return &psqlSafeReader{
		r:         bufio.NewReader(r),
		on:        psqlScanner{escapeOrdinary: false},
		off:       psqlScanner{escapeOrdinary: true},
		firstLine: true,
	}
}

func (p *psqlSafeReader) Read(dst []byte) (int, error) {
	for p.out.Len() == 0 {
		if p.err != nil {
			return 0, p.err
		}
		line, readErr := p.r.ReadString('\n')
		if len(line) > 0 {
			filtered, err := p.processLine(line)
			if err != nil {
				p.err = err
				return 0, err
			}
			_, _ = p.out.WriteString(filtered)
		}
		if readErr == io.EOF {
			p.done = true
			if err := p.finish(); err != nil {
				p.err = err
			} else {
				p.err = io.EOF
			}
			if p.out.Len() == 0 {
				return 0, p.err
			}
		} else if readErr != nil {
			p.err = readErr
			if p.out.Len() == 0 {
				return 0, readErr
			}
		}
	}
	return p.out.Read(dst)
}

func (p *psqlSafeReader) processLine(line string) (string, error) {
	if p.firstLine {
		p.firstLine = false
		// psql strips a UTF-8 BOM on line 1 only when its client encoding is
		// UTF-8, which would make identifier/copy tracking depend on the
		// connection encoding. Backups never carry one; fail closed.
		if strings.HasPrefix(line, "\xef\xbb\xbf") {
			return "", fmt.Errorf("refusing restore input with a byte-order mark")
		}
	}
	if p.on.inCopy || p.off.inCopy {
		if p.on.inCopy != p.off.inCopy {
			return "", fmt.Errorf("refusing ambiguous COPY state in restore input")
		}
		if strings.TrimRight(line, "\r\n") == `\.` {
			p.on.inCopy = false
			p.off.inCopy = false
		}
		return line, nil
	}
	if err := p.on.scanLine(line); err != nil {
		return "", err
	}
	if err := p.off.scanLine(line); err != nil {
		return "", err
	}
	if p.on.inCopy != p.off.inCopy {
		return "", fmt.Errorf("refusing ambiguous COPY state in restore input")
	}
	if !p.on.state.compatible(p.off.state) || p.on.stmt != p.off.stmt {
		return "", fmt.Errorf("refusing SQL whose quoting depends on standard_conforming_strings")
	}
	return line, nil
}

func (p *psqlSafeReader) finish() error {
	if p.on.inCopy || p.off.inCopy {
		return fmt.Errorf("refusing unterminated COPY data in restore input")
	}
	if !p.on.state.compatible(p.off.state) || p.on.stmt != p.off.stmt {
		return fmt.Errorf("refusing SQL whose quoting depends on standard_conforming_strings")
	}
	if p.on.state.unterminated() {
		return fmt.Errorf("refusing unterminated quote or comment in restore input")
	}
	return nil
}

func (s psqlLexState) unterminated() bool {
	return s.singleQuote || s.doubleQuote || s.dollarTag != "" || s.blockDepth > 0
}

func (s *psqlScanner) scanLine(line string) error {
	s.tokenErr = nil
	for i := 0; i < len(line); i++ {
		c := line[i]
		if s.state.blockDepth > 0 {
			if c == '/' && i+1 < len(line) && line[i+1] == '*' {
				s.state.blockDepth++
				i++
				continue
			}
			if c == '*' && i+1 < len(line) && line[i+1] == '/' {
				s.state.blockDepth--
				i++
				continue
			}
			continue
		}
		if s.state.dollarTag != "" {
			if c == '$' && strings.HasPrefix(line[i:], s.state.dollarTag) {
				i += len(s.state.dollarTag) - 1
				s.state.dollarTag = ""
			}
			continue
		}
		if s.state.singleQuote {
			if s.state.rawQuote {
				if c == '\'' {
					s.state.singleQuote = false
					s.state.rawQuote = false
				}
				continue
			}
			if s.state.escapeString && c == '\\' {
				i++
				continue
			}
			if c == '\'' {
				if i+1 < len(line) && line[i+1] == '\'' {
					i++
					continue
				}
				s.state.singleQuote = false
				s.state.escapeString = false
			}
			continue
		}
		if s.state.doubleQuote {
			if c == '"' {
				if i+1 < len(line) && line[i+1] == '"' {
					i++
					continue
				}
				s.state.doubleQuote = false
			}
			continue
		}
		switch {
		case c == '-' && i+1 < len(line) && line[i+1] == '-':
			// psql ends a line comment at either \n or \r; the rest of a
			// CR-containing buffer may still hold SQL or a meta-command.
			i += 2
			for i < len(line) && line[i] != '\n' && line[i] != '\r' {
				i++
			}
		case c == '/' && i+1 < len(line) && line[i+1] == '*':
			s.state.blockDepth = 1
			i++
		case c == '\'':
			s.otherToken()
			s.state.singleQuote = true
			s.state.escapeString = s.escapeOrdinary
		case (c == 'e' || c == 'E') && i+1 < len(line) && line[i+1] == '\'':
			// E'...' always permits backslash escapes in every mode.
			s.otherToken()
			s.state.singleQuote = true
			s.state.escapeString = true
			i++
		case (c == 'b' || c == 'B' || c == 'x' || c == 'X') && i+1 < len(line) && line[i+1] == '\'':
			// Bit/hex string literals never treat backslash as an escape and
			// end at the first quote (no doubled-quote rule).
			s.otherToken()
			s.state.singleQuote = true
			s.state.escapeString = false
			s.state.rawQuote = true
			i++
		case (c == 'n' || c == 'N') && i+1 < len(line) && line[i+1] == '\'':
			// psql eats only the N; the quote starts an ordinary string.
			s.otherToken()
			s.state.singleQuote = true
			s.state.escapeString = s.escapeOrdinary
			i++
		case (c == 'u' || c == 'U') && i+2 < len(line) && line[i+1] == '&' && line[i+2] == '\'':
			// U&'...' does not treat backslash as a quote escape either.
			s.otherToken()
			s.state.singleQuote = true
			s.state.escapeString = false
			i += 2
		case (c == 'u' || c == 'U') && i+2 < len(line) && line[i+1] == '&' && line[i+2] == '"':
			s.otherToken()
			s.state.doubleQuote = true
			i += 2
		case c == '"':
			s.otherToken()
			s.state.doubleQuote = true
		case c == '$':
			if tag, ok := dollarQuoteTagAt(line, i); ok {
				s.otherToken()
				s.state.dollarTag = tag
				i += len(tag) - 1
			} else {
				s.otherToken()
			}
		case c == ':':
			if i+1 < len(line) && line[i+1] == ':' {
				// SQL type cast; consume the pair so the second colon is not
				// mistaken for a psql variable reference.
				i++
				s.otherToken()
			} else if i+1 < len(line) && isPSQLVariableChar(line[i+1]) {
				// psql expands a plain :name outside SQL quotes by pushing the
				// variable's value back into the SQL scanner. LAST_ERROR_MESSAGE
				// is attacker-influenced by a failing statement, so type-cast
				// syntax aside, reject every plain variable reference; quoted
				// forms (:'name', :"name", :{?name}) do not rescan SQL.
				return fmt.Errorf("refusing psql variable reference in restore input: %q", strings.TrimSpace(line))
			} else {
				s.otherToken()
			}
		case c == '\\':
			return fmt.Errorf("refusing psql meta-command in restore input: %q", strings.TrimSpace(line))
		case isSQLWordStart(c):
			start := i
			for i+1 < len(line) && isSQLIdentByte(line[i+1]) {
				i++
			}
			s.wordToken(asciiUpper(line[start : i+1]))
			if s.tokenErr != nil {
				return s.tokenErr
			}
		case c >= '0' && c <= '9':
			for i+1 < len(line) && (isSQLIdentByte(line[i+1]) || line[i+1] == '.') {
				i++
			}
			s.otherToken()
		case c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' || c == '\v':
			// Whitespace separates tokens.
		default:
			s.punctToken(c)
		}
	}
	return s.tokenErr
}

func isSQLWordStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
}

// isPSQLVariableChar matches psqlscan.l's variable_char: [A-Za-z\200-\377_0-9].
func isPSQLVariableChar(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c >= 0x80
}

// asciiUpper folds only ASCII letters, matching PostgreSQL's identifier
// keyword comparison. Non-ASCII identifier bytes are left untouched.
func asciiUpper(s string) string {
	b := []byte(s)
	for i := range b {
		if b[i] >= 'a' && b[i] <= 'z' {
			b[i] -= 'a' - 'A'
		}
	}
	return string(b)
}

func (s *psqlScanner) copyStatement() bool {
	return s.stmt.identCount > 0 && s.stmt.idents[0] == 'C'
}

func (s *psqlScanner) clearCopyExpect() {
	if s.copyStatement() && s.stmt.depth == 0 {
		s.stmt.copyExpect = ""
	}
}

func (s *psqlScanner) otherToken() {
	s.clearCopyExpect()
}

func (s *psqlScanner) punctToken(c byte) {
	switch c {
	case '(':
		s.clearCopyExpect()
		s.stmt.depth++
	case ')':
		s.clearCopyExpect()
		if s.stmt.depth > 0 {
			s.stmt.depth--
		}
	case ';':
		if s.stmt.depth == 0 && s.stmt.beginDepth == 0 {
			if isCopyFromStdinIdents(s.stmt.idents) {
				s.inCopy = true
			}
			s.stmt = psqlStmtState{}
		} else {
			s.clearCopyExpect()
		}
	default:
		s.clearCopyExpect()
	}
}

func (s *psqlScanner) wordToken(word string) {
	if s.stmt.depth != 0 {
		return
	}
	if s.copyStatement() && s.stmt.copyExpect != "" {
		expect := s.stmt.copyExpect
		s.stmt.copyExpect = ""
		if word == "PROGRAM" {
			s.tokenErr = fmt.Errorf("refusing COPY %s PROGRAM in restore input", expect)
			return
		}
	}
	s.recordIdent(word)
	if isCreateRoutine(s.stmt.idents) {
		switch word {
		case "BEGIN":
			s.stmt.beginDepth++
		case "CASE":
			if s.stmt.beginDepth >= 1 {
				s.stmt.beginDepth++
			}
		case "END":
			if s.stmt.beginDepth > 0 {
				s.stmt.beginDepth--
			}
		}
	}
	if s.copyStatement() {
		switch word {
		case "FROM":
			s.stmt.copyExpect = "FROM"
		case "TO":
			s.stmt.copyExpect = "TO"
		}
	}
}

// recordIdent mirrors psqlscan_record_initial_keyword: the first eight
// identifiers of a statement are recorded by a one-byte marker; other
// identifiers still consume an array slot.
func (s *psqlScanner) recordIdent(word string) {
	if s.stmt.identCount >= len(s.stmt.idents) {
		return
	}
	if s.stmt.identCount == 0 {
		s.stmt.idents = [8]byte{}
	}
	var marker byte
	switch word {
	case "CREATE":
		marker = 'c'
	case "FUNCTION":
		marker = 'f'
	case "PROCEDURE":
		marker = 'p'
	case "OR":
		marker = 'o'
	case "REPLACE":
		marker = 'r'
	case "COPY":
		marker = 'C'
	case "FROM":
		marker = 'F'
	case "STDIN", "STDOUT":
		marker = 'S'
	}
	s.stmt.idents[s.stmt.identCount] = marker
	s.stmt.identCount++
}

func isCreateRoutine(idents [8]byte) bool {
	return idents[0] == 'c' &&
		(idents[1] == 'f' || idents[1] == 'p' ||
			(idents[1] == 'o' && idents[2] == 'r' &&
				(idents[3] == 'f' || idents[3] == 'p')))
}

// isCopyFromStdinIdents mirrors psqlscan_is_copy_from_stdin, including its
// eight-identifier window and the fact that psql records STDIN and STDOUT
// with the same marker.
func isCopyFromStdinIdents(idents [8]byte) bool {
	if idents[0] != 'C' {
		return false
	}
	for i := 1; i < len(idents)-1; i++ {
		if idents[i] != 'F' {
			continue
		}
		return idents[i+1] == 'S'
	}
	return false
}

func isSQLIdentByte(c byte) bool {
	return c == '_' || c == '$' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c >= 0x80
}

// dollarQuoteTagAt returns the full dollar-quote delimiter ($tag$) at line[i:].
// Tag bytes may include non-ASCII identifier bytes, matching psqlscan.l.
func dollarQuoteTagAt(line string, i int) (string, bool) {
	if i >= len(line) || line[i] != '$' {
		return "", false
	}
	j := i + 1
	if j < len(line) && line[j] == '$' {
		return "$$", true
	}
	if j >= len(line) || !isDollarTagStart(line[j]) {
		return "", false
	}
	j++
	for j < len(line) && isDollarTagCont(line[j]) {
		j++
	}
	if j < len(line) && line[j] == '$' {
		return line[i : j+1], true
	}
	return "", false
}

func isDollarTagStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
}

func isDollarTagCont(c byte) bool {
	return isDollarTagStart(c) || (c >= '0' && c <= '9')
}
