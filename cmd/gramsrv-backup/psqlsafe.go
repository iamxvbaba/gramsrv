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
//   - COPY ... FROM stdin data blocks are passed verbatim until the \. line;
//   - the harmless pg_dump 17.6+ \restrict / \unrestrict commands are allowed;
//   - any other backslash outside SQL strings/comments/dollar-quotes is refused.
//
// SQL string, double-quoted identifier, dollar-quoted body, line comment and
// nested block comment state is tracked across lines so legitimate backslashes
// inside string literals remain accepted.
var copyFromStdinLine = regexp.MustCompile(`(?i)^\s*COPY\b.*\bFROM\s+STDIN\s*;\s*$`)
var copyFromProgramLine = regexp.MustCompile(`(?i)\bCOPY\b.*\bFROM\s+PROGRAM\b`)
var allowedRestrictLine = regexp.MustCompile(`^\\(restrict|unrestrict)([ \t]+[^\s]+)?[ \t]*\r?\n?$`)

type psqlLexState struct {
	singleQuote  bool
	escapeString bool
	doubleQuote  bool
	dollarTag    string
	blockDepth   int
}

type psqlSafeReader struct {
	r      *bufio.Reader
	out    bytes.Buffer
	inCopy bool
	state  psqlLexState
	done   bool
	err    error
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
	trimmed := strings.TrimLeft(line, " \t")
	if strings.HasPrefix(trimmed, `\`) {
		body := strings.TrimRight(line, "\r\n")
		trimmedBody := strings.TrimLeft(body, " \t")
		if trimmedBody == `\.` || allowedRestrictLine.MatchString(trimmedBody) {
			return line, nil
		}
		return "", fmt.Errorf("refusing psql meta-command in restore input: %q", strings.TrimSpace(body))
	}
	if copyFromProgramLine.MatchString(strings.TrimRight(line, "\r\n")) {
		return "", fmt.Errorf("refusing COPY FROM PROGRAM in restore input")
	}
	if err := p.scanLine(line); err != nil {
		return "", err
	}
	if copyFromStdinLine.MatchString(strings.TrimRight(line, "\r\n")) {
		p.inCopy = true
	}
	return line, nil
}

func (p *psqlSafeReader) scanLine(line string) error {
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
			p.state.singleQuote = true
			p.state.escapeString = i > 0 && (line[i-1] == 'E' || line[i-1] == 'e') &&
				(i == 1 || !isSQLIdentByte(line[i-2]))
		case c == '"':
			p.state.doubleQuote = true
		case c == '$':
			if tag, ok := dollarQuoteTagAt(line, i); ok {
				p.state.dollarTag = tag
				i += len(tag) - 1
			}
		case c == '\\':
			return fmt.Errorf("refusing psql meta-command in restore input: %q", strings.TrimSpace(line))
		}
	}
	return nil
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
