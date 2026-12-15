// Package sqlfile reads the statements of a file of SQL as it streams,
// as a database's dump, which may be larger than memory: statements as
// the editor splits them, and the rows a PostgreSQL dump gives its COPY
// statements on the lines after them.
package sqlfile

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"dgopher/internal/sqltext"
)

// Statement is a statement of the file.
type Statement struct {
	SQL  string
	Line int // where it starts, from 1
	// Copy is set for a COPY … FROM STDIN, whose rows follow it: Data
	// reads them, until the next statement is asked for.
	Copy bool
}

// Reader reads a file's statements one at a time.
type Reader struct {
	src     *bufio.Reader
	dialect sqltext.Dialect
	pending []byte // read, not yet given as statements
	line    int    // the line pending starts on
	eof     bool
	queue   []Statement
	// delimiter is MySQL's DELIMITER in effect where pending starts.
	delimiter string
	// copying is set while the rows of a COPY statement are the file's
	// next lines.
	copying bool
	read    int64 // bytes read from the file
}

// chunk is how much is read at a time, at least: a statement longer
// than what was read makes the next read longer, up to maxChunk, for
// reading it to stay linear without huge read-chunk spikes.
const (
	chunk    = 256 << 10
	maxChunk = 4 << 20
)

// maxStatement and maxLine bound what is held to find where a statement
// or a line ends: a quote or a comment that never closes would otherwise
// read the whole file into memory. Variables for tests to lower.
var (
	maxStatement = 64 << 20
	maxLine      = 1 << 30
)

// NewReader reads the statements of src, split by d's lexing rules.
func NewReader(src io.Reader, d sqltext.Dialect) *Reader {
	return &Reader{src: bufio.NewReaderSize(src, chunk), dialect: d, line: 1}
}

// Read is how many bytes of the file were read so far, for progress.
func (r *Reader) Read() int64 { return r.read }

// more reads at least n more bytes into pending (capped at maxChunk), fewer at the end.
func (r *Reader) more(n int) error {
	if r.eof {
		return nil
	}
	n = min(n, maxChunk)
	if len(r.pending) == 0 {
		r.pending = nil
	}
	oldLen := len(r.pending)
	r.pending = slices.Grow(r.pending, n)
	buf := r.pending[oldLen : oldLen+n]
	got, err := io.ReadFull(r.src, buf)
	r.pending = r.pending[:oldLen+got]
	r.read += int64(got)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		r.eof = true
		return nil
	}
	return err
}

// copiesStdin reports whether stmt is a COPY whose rows follow it in the
// file: its words, not those of its strings and comments, start with COPY
// and hold FROM STDIN.
func copiesStdin(stmt string) bool {
	words := sqltext.Words(stmt, sqltext.Postgres, 0)
	if len(words) == 0 || words[0] != "COPY" {
		return false
	}
	for i := 1; i+1 < len(words); i++ {
		if words[i] == "FROM" && words[i+1] == "STDIN" {
			return true
		}
	}
	return false
}

// Next returns the next statement, io.EOF at the end of the file. The
// rows of a COPY statement not read by Data are skipped.
func (r *Reader) Next() (Statement, error) {
	if r.copying {
		if _, err := io.Copy(io.Discard, r.Data()); err != nil {
			return Statement{}, err
		}
	}
	for len(r.queue) == 0 {
		if err := r.fill(); err != nil {
			return Statement{}, err
		}
		if len(r.queue) == 0 && r.eof && len(bytes.TrimSpace(r.pending)) == 0 {
			return Statement{}, io.EOF
		}
	}
	st := r.queue[0]
	r.queue = r.queue[1:]
	if st.Copy {
		r.copying = true
	}
	return st, nil
}

// fill queues the statements complete in what was read, reading more as
// needed: a statement is complete once the next one starts, or the file
// ends.
func (r *Reader) fill() error {
	if r.dialect == sqltext.Postgres {
		if err := r.skipPsqlCommands(); err != nil {
			return err
		}
	}
	if len(bytes.TrimSpace(r.pending)) == 0 {
		if r.eof {
			r.pending = nil
			return nil
		}
		return r.more(chunk)
	}
	stmts := sqltext.SplitWith(string(r.pending), r.dialect, sqltext.SplitOptions{Mode: sqltext.SemicolonOnly, Delimiter: r.delimiter})
	complete := len(stmts)
	if !r.eof && !(len(stmts) > 0 && r.dialect == sqltext.Postgres && stmts[len(stmts)-1].Terminated && copiesStdin(stmts[len(stmts)-1].Text)) {
		complete-- // the last may go on in what is not read yet
	}
	if complete <= 0 {
		if len(stmts) == 0 && r.eof {
			r.pending = nil // only comments are left
			return nil
		}
		if len(r.pending) > maxStatement {
			return fmt.Errorf("line %d: a statement longer than %d MB; a quote or comment may never close", r.line, maxStatement>>20)
		}
		return r.more(max(chunk, len(r.pending)))
	}
	// What was given is cut where the next statement starts, the line
	// counted as it goes.
	at, line := 0, r.line
	advance := func(to int) {
		line += bytes.Count(r.pending[at:to], []byte("\n"))
		at = to
	}
	queued := 0
	for _, s := range stmts[:complete] {
		if r.dialect == sqltext.Postgres && strings.HasPrefix(s.Text, `\`) {
			if queued == 0 {
				// Not at the start, where it would have been skipped: after
				// a comment of another kind.
				advance(s.Start)
				return fmt.Errorf("line %d: %s is a command of psql, which only psql runs", line, strings.Fields(s.Text)[0])
			}
			break // a psql command: read from it on, once the statements before go
		}
		if r.dialect == sqltext.Postgres && copiesStdin(s.Text) {
			if queued > 0 {
				break
			}
			advance(s.Start)
			st := Statement{SQL: s.Text, Line: line, Copy: true}
			// Its rows start on the line after its semicolon.
			if s.Terminated {
				advance(s.TermEnd)
			} else {
				advance(s.End)
			}
			r.pending, r.line = r.pending[at:], line
			nl, err := r.readLineEnd()
			if err != nil {
				return err
			}
			var rest []byte
			if nl >= 0 {
				rest = stripComments(r.pending[:nl+1], sqltext.Postgres)
			} else {
				rest = stripComments(r.pending, sqltext.Postgres)
				if bytes.HasPrefix(rest, []byte("--")) {
					rest = nil
				}
			}
			if len(rest) > 0 {
				return fmt.Errorf("line %d: unexpected text after COPY ... FROM stdin; on the same line", r.line)
			}
			if nl >= 0 {
				r.pending = r.pending[nl+1:]
				r.line++
			} else {
				r.pending = nil
			}
			r.queue = append(r.queue, st)
			return nil
		}
		advance(s.Start)
		st := Statement{SQL: s.Text, Line: line}
		queued++
		r.queue = append(r.queue, st)
	}
	if queued < len(stmts) {
		advance(stmts[queued].Start)
		r.delimiter = stmts[queued].Delimiter
	} else {
		at, line = len(r.pending), line+bytes.Count(r.pending[at:], []byte("\n"))
	}
	r.pending, r.line = r.pending[at:], line
	return nil
}

// skipPsqlCommands reads past the psql commands that start what is
// left, with the comments before them. A dump of PostgreSQL 17.6 and
// later begins and ends with \restrict and \unrestrict, which keep psql
// from running commands a hostile dump would hide in its data; without
// psql they mean nothing. Other commands, as \connect, are psql's to
// run: the file stops there.
func (r *Reader) skipPsqlCommands() error {
	for {
		body := stripComments(r.pending, r.dialect)
		if !bytes.HasPrefix(body, []byte(`\`)) {
			return nil
		}
		r.line += bytes.Count(r.pending[:len(r.pending)-len(body)], []byte("\n"))
		r.pending = body
		nl, err := r.readLineEnd()
		if err != nil {
			return err
		}
		if nl < 0 {
			nl = len(r.pending)
		}
		cmd := strings.TrimSpace(string(r.pending[:nl]))
		if word, _, _ := strings.Cut(cmd, " "); word != `\restrict` && word != `\unrestrict` {
			return fmt.Errorf("line %d: %s is a command of psql, which only psql runs", r.line, word)
		}
		r.pending = r.pending[min(nl+1, len(r.pending)):]
		r.line++
	}
}

// readLineEnd reads until r.pending holds a '\n' or EOF, returning the
// index of the first '\n' or -1 at EOF.
func (r *Reader) readLineEnd() (int, error) {
	nl := bytes.IndexByte(r.pending, '\n')
	for nl < 0 && !r.eof {
		off := len(r.pending)
		if err := r.moreOfLine(); err != nil {
			return -1, err
		}
		if i := bytes.IndexByte(r.pending[off:], '\n'); i >= 0 {
			nl = off + i
		}
	}
	return nl, nil
}

// moreOfLine reads more of a line not ended yet, as much again as was
// read (up to maxChunk), for reading it to stay linear in its length.
func (r *Reader) moreOfLine() error {
	if len(r.pending) > maxLine {
		return fmt.Errorf("line %d: a line longer than %d MB", r.line, maxLine>>20)
	}
	return r.more(max(chunk, len(r.pending)))
}

// stripComments drops the blank lines and comments text starts with, as
// d reads them; one not read to its end yet stays.
func stripComments(text []byte, d sqltext.Dialect) []byte {
	nested := d == sqltext.Postgres || d == sqltext.ClickHouse || d == sqltext.TSQL
	for {
		t := bytes.TrimLeft(text, " \t\r\n")
		switch {
		case bytes.HasPrefix(t, []byte("--")):
			end := bytes.IndexAny(t, "\r\n")
			if end < 0 {
				return t
			}
			text = t[end+1:]
		case bytes.HasPrefix(t, []byte("/*")):
			end := scanBlockCommentEnd(t, nested)
			if end < 0 {
				return t
			}
			text = t[end:]
		default:
			return t
		}
	}
}

// scanBlockCommentEnd returns the index just past the block comment starting
// at t[0:2] ("/*"), or -1 if it never closes.
func scanBlockCommentEnd(t []byte, nested bool) int {
	depth := 1
	for i := 2; i < len(t); {
		if nested && t[i] == '/' && i+1 < len(t) && t[i+1] == '*' {
			depth++
			i += 2
			continue
		}
		if t[i] == '*' && i+1 < len(t) && t[i+1] == '/' {
			depth--
			i += 2
			if depth == 0 {
				return i
			}
			continue
		}
		i++
	}
	return -1
}

// Data reads the rows of the COPY statement last given, in the file's
// text: its lines up to the one holding \. alone, which ends them.
func (r *Reader) Data() io.Reader { return &copyData{r: r} }

type copyData struct {
	r    *Reader
	line []byte // what is left of the line read last
}

func (c *copyData) Read(p []byte) (int, error) {
	r := c.r
	for len(c.line) == 0 {
		if !r.copying {
			return 0, io.EOF
		}
		nl, err := r.readLineEnd()
		if err != nil {
			return 0, err
		}
		if nl < 0 {
			if len(r.pending) == 0 {
				return 0, fmt.Errorf("line %d: the rows of a COPY end without \\.", r.line)
			}
			nl = len(r.pending) - 1
		}
		line := r.pending[:nl+1]
		r.pending = r.pending[nl+1:]
		r.line++
		if bytes.Equal(bytes.TrimRight(line, "\r\n"), []byte(`\.`)) {
			r.copying = false
			return 0, io.EOF
		}
		c.line = line
	}
	n := copy(p, c.line)
	c.line = c.line[n:]
	return n, nil
}
