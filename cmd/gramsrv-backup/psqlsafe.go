package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// psql interprets backslash meta-commands in script input, including \! which
// executes a shell command as the restore user. Restore input comes from an
// untrusted bundle, so the SQL stream is passed through this filter before it
// reaches psql:
//   - SQL lexical state (single/double quotes, E” escapes, dollar-quoted
//     bodies, line comments and nested block comments) is tracked across lines;
//   - COPY ... FROM stdin data blocks are passed verbatim until the \. line,
//     but copy mode is only entered for a top-level COPY ... FROM STDIN
//     statement discovered by the tokenizer (never for text inside a string or
//     comment);
//   - COPY ... FROM PROGRAM / TO PROGRAM is rejected token-wise across lines
//     and comments;
//   - the harmless pg_dump 17.6+ \restrict / \unrestrict commands are allowed;
//   - any other backslash outside SQL strings/comments/dollar-quotes is refused.
var allowedRestrictLine = regexp.MustCompile(`^\\(restrict|unrestrict)([ \t]+[^\s]+)?[ \t]*$`)

type psqlLexState struct {
	singleQuote  bool
	escapeString bool
	doubleQuote  bool
	dollarTag    string
	blockDepth   int
}

type psqlStmtState struct {
	started    bool
	firstWord  string
	depth      int
	copyExpect string // "FROM" or "TO" at top level awaiting the next token
	copyStdin  bool
}

type psqlSafeReader struct {
	r        *bufio.Reader
	out      bytes.Buffer
	inCopy   bool
	state    psqlLexState
	stmt     psqlStmtState
	tokenErr error
	done     bool
	err      error
}

func newPSQLSafeReader(r io.Reader) *psqlSafeReader {
	return &psqlSafeReader{r: bufio.NewReader(r)}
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
			p.err = io.EOF
			if p.out.Len() == 0 {
				return 0, io.EOF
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
	if p.inCopy {
		if strings.TrimRight(line, "\r\n") == `\.` {
			p.inCopy = false
		}
		return line, nil
	}
	if err := p.scanLine(line); err != nil {
		return "", err
	}
	return line, nil
}

func (p *psqlSafeReader) scanLine(line string) error {
	p.tokenErr = nil
	for i := 0; i < len(line); i++ {
		c := line[i]
		if p.state.blockDepth > 0 {
			if c == '/' && i+1 < len(line) && line[i+1] == '*' {
				p.state.blockDepth++
				i++
				continue
			}
			if c == '*' && i+1 < len(line) && line[i+1] == '/' {
				p.state.blockDepth--
				i++
				continue
			}
			continue
		}
		if p.state.dollarTag != "" {
			if c == '$' && strings.HasPrefix(line[i:], p.state.dollarTag) {
				i += len(p.state.dollarTag) - 1
				p.state.dollarTag = ""
			}
			continue
		}
		if p.state.singleQuote {
			if p.state.escapeString && c == '\\' {
				i++
				continue
			}
			if c == '\'' {
				if i+1 < len(line) && line[i+1] == '\'' {
					i++
					continue
				}
				p.state.singleQuote = false
				p.state.escapeString = false
			}
			continue
		}
		if p.state.doubleQuote {
			if c == '"' {
				if i+1 < len(line) && line[i+1] == '"' {
					i++
					continue
				}
				p.state.doubleQuote = false
			}
			continue
		}
		switch {
		case c == '-' && i+1 < len(line) && line[i+1] == '-':
			return nil
		case c == '/' && i+1 < len(line) && line[i+1] == '*':
			p.state.blockDepth = 1
			i++
		case c == '\'':
			p.otherToken()
			p.state.singleQuote = true
			p.state.escapeString = i > 0 && (line[i-1] == 'E' || line[i-1] == 'e') &&
				(i == 1 || !isSQLIdentByte(line[i-2]))
		case c == '"':
			p.otherToken()
			p.state.doubleQuote = true
		case c == '$':
			if tag, ok := dollarQuoteTagAt(line, i); ok {
				p.otherToken()
				p.state.dollarTag = tag
				i += len(tag) - 1
			} else {
				p.otherToken()
			}
		case c == '\\':
			body := strings.TrimRight(line, "\r\n")
			trimmedBody := strings.TrimLeft(body, " \t")
			if i == len(body)-len(trimmedBody) && onlySpacesOrTabs(line[:i]) &&
				!p.stmt.started && allowedRestrictLine.MatchString(trimmedBody) {
				return nil
			}
			return fmt.Errorf("refusing psql meta-command in restore input: %q", strings.TrimSpace(body))
		case isSQLWordStart(c):
			start := i
			for i+1 < len(line) && isSQLIdentByte(line[i+1]) {
				i++
			}
			p.wordToken(strings.ToUpper(line[start : i+1]))
			if p.tokenErr != nil {
				return p.tokenErr
			}
		case c >= '0' && c <= '9':
			for i+1 < len(line) && (isSQLIdentByte(line[i+1]) || line[i+1] == '.') {
				i++
			}
			p.otherToken()
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			// Whitespace separates tokens.
		default:
			p.punctToken(c)
		}
	}
	return p.tokenErr
}

func onlySpacesOrTabs(b string) bool {
	for i := 0; i < len(b); i++ {
		if b[i] != ' ' && b[i] != '\t' {
			return false
		}
	}
	return true
}

func isSQLWordStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func (p *psqlSafeReader) beginToken(word string) {
	if p.stmt.started {
		return
	}
	p.stmt.started = true
	p.stmt.firstWord = word
}

func (p *psqlSafeReader) clearCopyExpect() {
	if p.stmt.firstWord == "COPY" && p.stmt.depth == 0 {
		p.stmt.copyExpect = ""
	}
}

func (p *psqlSafeReader) otherToken() {
	p.beginToken("")
	p.clearCopyExpect()
}

func (p *psqlSafeReader) punctToken(c byte) {
	p.beginToken("")
	switch c {
	case '(':
		p.clearCopyExpect()
		p.stmt.depth++
	case ')':
		p.clearCopyExpect()
		if p.stmt.depth > 0 {
			p.stmt.depth--
		}
	case ';':
		if p.stmt.depth == 0 {
			if p.stmt.firstWord == "COPY" && p.stmt.copyStdin {
				p.inCopy = true
			}
			p.stmt = psqlStmtState{}
		} else {
			p.clearCopyExpect()
		}
	default:
		p.clearCopyExpect()
	}
}

func (p *psqlSafeReader) wordToken(word string) {
	p.beginToken(word)
	if p.stmt.firstWord != "COPY" || p.stmt.depth != 0 {
		return
	}
	if p.stmt.copyExpect != "" {
		expect := p.stmt.copyExpect
		p.stmt.copyExpect = ""
		if word == "PROGRAM" {
			p.tokenErr = fmt.Errorf("refusing COPY %s PROGRAM in restore input", expect)
			return
		}
		if expect == "FROM" && word == "STDIN" {
			p.stmt.copyStdin = true
			return
		}
	}
	switch word {
	case "FROM":
		p.stmt.copyExpect = "FROM"
	case "TO":
		p.stmt.copyExpect = "TO"
	}
}

func isSQLIdentByte(c byte) bool {
	return c == '_' || c == '$' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// dollarQuoteTagAt returns the full dollar-quote delimiter ($tag$) at line[i:].
func dollarQuoteTagAt(line string, i int) (string, bool) {
	if i >= len(line) || line[i] != '$' {
		return "", false
	}
	j := i + 1
	if j < len(line) && line[j] == '$' {
		return "$$", true
	}
	if j >= len(line) || !(line[j] == '_' || (line[j] >= 'a' && line[j] <= 'z') || (line[j] >= 'A' && line[j] <= 'Z')) {
		return "", false
	}
	j++
	for j < len(line) && (line[j] == '_' || (line[j] >= 'a' && line[j] <= 'z') || (line[j] >= 'A' && line[j] <= 'Z') || (line[j] >= '0' && line[j] <= '9')) {
		j++
	}
	if j < len(line) && line[j] == '$' {
		return line[i : j+1], true
	}
	return "", false
}
