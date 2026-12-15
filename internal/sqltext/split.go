package sqltext

import (
	"strings"
)

// Statement is one SQL statement; Text equals the source bytes [Start, End).
type Statement struct {
	Text       string
	Start, End int
	// Delimiter is what ends it: ';', or on MySQL the DELIMITER in effect.
	Delimiter string
	// Terminated reports whether the statement ended at an explicit ';'
	// or custom delimiter, rather than at a blank line or the end of input.
	Terminated bool
	// TermEnd is the byte offset just past the terminating delimiter when
	// Terminated is true.
	TermEnd int
}

// DelimiterMode selects what ends a statement besides ';'.
type DelimiterMode int

const (
	// BlankLineAndSemicolon matches DBeaver's default "Always" blank-line delimiter.
	BlankLineAndSemicolon DelimiterMode = iota
	SemicolonOnly
)

type SplitOptions struct {
	Mode DelimiterMode
	// Delimiter is MySQL's DELIMITER in effect where the text starts, as
	// in a text read on from the middle of a file; "" for ';'.
	Delimiter string
}

// segment is the tokens of one statement, leading whitespace dropped and
// leading comments kept, so Format can preserve them.
type segment struct {
	toks       []Token
	terminated bool
	termEnd    int
	// directive marks a MySQL DELIMITER line; it is formatted but is not a statement.
	directive bool
	// delimited means the last token is the custom DELIMITER string that ended
	// the statement; it is formatted but is not part of the statement.
	delimited bool
	// bodyEnd is the index in toks of the END that closed the first routine
	// body, or -1.
	bodyEnd int
	// delim is the delimiter in effect for the segment: after it, for a
	// directive.
	delim string
}

func splitSegments(s string, d Dialect, q quoting, o SplitOptions) []segment {
	return splitTokens(s, tokenizeQuoted(s, d, q), d, q, o, true)
}

// splitSegmentsWithoutBodies splits at every ';', routine bodies or not.
func splitSegmentsWithoutBodies(s string, d Dialect, q quoting, o SplitOptions) []segment {
	return splitTokens(s, tokenizeQuoted(s, d, q), d, q, o, false)
}

// splitTokens splits toks, which run contiguously to the end of s and
// were lexed with q, as any text it lexes again is. With bodies, a ';'
// inside a routine body (CREATE PROCEDURE … BEGIN … END and the like) stays
// in its statement; a body still open at the end of the text is split again
// without bodies, so an unclosed BEGIN never merges statements. In T-SQL
// and Oracle a separator line (separatorLine) ends a statement and is no
// statement itself; in T-SQL ';' ends nothing, and in Oracle it ends
// nothing inside a PL/SQL unit, whose blocks are read as blockState's
// steps say.
func splitTokens(s string, toks []Token, d Dialect, q quoting, o SplitOptions, bodies bool) []segment {
	var out []segment
	var cur []Token
	delimiter := ";"
	if d == MySQL && o.Delimiter != "" {
		delimiter = o.Delimiter
	}
	st := newBlockState()
	codeTokens := 0
	tsql, oracle := d == TSQL, d == Oracle
	reset := func() {
		cur = nil
		st.reset()
		codeTokens = 0
	}
	closeSegment := func(terminated bool, termEnd int) {
		out = append(out, segment{toks: cur, terminated: terminated, termEnd: termEnd, bodyEnd: st.bodyEnd, delim: delimiter})
		reset()
	}
	// flush ends the statement at the end of the text or at a separator
	// line.
	flush := func() {
		if st.openBodies == 0 {
			closeSegment(false, 0)
			return
		}
		again := o
		again.Delimiter = delimiter
		open := cur
		reset()
		out = append(out, splitTokens(s, open, d, q, again, false)...)
	}
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if tsql || oracle {
			if next, count, ok := separatorLine(s, toks, i, d); ok {
				if len(cur) > 0 {
					flush()
				}
				// A GO with a count stays a statement, which Classify
				// reports, rather than run its batch once silently.
				out = append(out, segment{toks: toks[i:next], directive: count == "", bodyEnd: -1, delim: delimiter})
				i = next - 1
				continue
			}
		}
		if d == MySQL && codeTokens == 0 {
			if line, lineEnd, ok := delimiterLine(s, toks, i, cur); ok {
				out = append(out, line)
				reset()
				delimiter = line.delim
				toks, i = resumeAt(s, toks[i:], lineEnd, d, q), -1
				continue
			}
		}
		if delimiter != ";" {
			if at := findDelimiter(s, toks, i, delimiter); at >= 0 {
				seg, end := delimitedSegment(s, cur, t, at, delimiter)
				out = append(out, seg)
				reset()
				toks, i = resumeAt(s, toks[i:], end, d, q), -1
				continue
			}
			if t.Kind != Whitespace || len(cur) > 0 {
				cur = append(cur, t)
			}
			if t.Significant() {
				codeTokens++
			}
			continue
		}
		// A T-SQL batch is sent whole, as SSMS sends it: ';' ends no
		// statement there, so a variable stays in scope after one.
		if isPunct(t, ";") && st.openBodies == 0 && !tsql && !st.unit {
			closeSegment(true, t.End)
			continue
		}
		if t.Kind == Whitespace {
			if o.Mode == BlankLineAndSemicolon && st.parens <= 0 && len(st.blocks) == 0 && len(cur) > 0 && lineBreaks(t.Text) >= 2 && !st.keepsTogether(toks, i, cur, d) {
				closeSegment(false, 0)
				continue
			}
			if len(cur) > 0 {
				cur = append(cur, t)
			}
			continue
		}
		cur = append(cur, t)
		if t.Kind == Comment {
			continue
		}
		codeTokens++
		switch {
		case tsql:
			st.tsqlStep(toks, i, cur, bodies)
		case oracle:
			st.oracleStep(toks, i, codeTokens == 1, bodies)
		default:
			st.genericStep(toks, i, cur, codeTokens, d, bodies)
		}
	}
	if len(cur) > 0 {
		flush()
	}
	return out
}

// lineBreaks counts line breaks in s, each "\n", "\r\n" or lone "\r".
func lineBreaks(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\n':
			n++
		case '\r':
			n++
			if i+1 < len(s) && s[i+1] == '\n' {
				i++
			}
		}
	}
	return n
}

// SplitWith splits on ';' outside strings, comments, quoted identifiers and
// dollar quotes, and in BlankLineAndSemicolon mode also at a line holding only
// whitespace, except inside parentheses and BEGIN … END (or CASE … END)
// blocks. A ';' inside the BEGIN … END body of CREATE PROCEDURE, FUNCTION,
// TRIGGER or EVENT does not split, unless the body is never closed. For MySQL,
// a "DELIMITER x" line sets what ends a statement and is not a statement
// itself. For T-SQL, ';' splits nothing, and a GO line ends a batch and is
// not a statement, but for "GO n", which is; at a blank line, every
// BEGIN … END block keeps its statements, a procedure, function or trigger
// runs to the end of its batch, and an IF, WHILE or ELSE keeps the
// statement it runs and an ELSE after it. For Oracle, a "/" line ends a
// statement and is not one, and a PL/SQL unit (an anonymous block, or
// CREATE of a procedure, function, package, trigger, type, library, Java
// source or MLE module, or a WITH FUNCTION query) runs to its "/" line or
// the end of the text, ';' and blank lines splitting nothing in it. Text
// and Start exclude leading comments; End is the end of the last
// non-whitespace token, before any ';' or delimiter. Empty and comment-only
// statements are dropped, but those of MySQL's executable comments.
func SplitWith(src string, d Dialect, o SplitOptions) []Statement {
	out, _ := splitWithComments(src, d, o)
	return out
}

// splitWithComments is SplitWith, and where each statement's comment
// lines start: the comments right before it, with no blank line after
// them, which belong to it; its Start when there are none.
func splitWithComments(src string, d Dialect, o SplitOptions) ([]Statement, []int) {
	var out []Statement
	var comments []int
	for _, seg := range splitSegments(src, d, defaultQuoting(d), o) {
		if seg.directive {
			continue
		}
		toks := seg.toks
		if seg.delimited {
			toks = toks[:len(toks)-1]
		}
		start, lead := -1, -1
		for _, t := range toks {
			if t.Kind != Comment && t.Kind != Whitespace || executableComment(t, d) {
				start = t.Start
				break
			}
			switch {
			case t.Kind == Comment && lead < 0:
				lead = t.Start
			case t.Kind == Whitespace && lineBreaks(t.Text) >= 2:
				lead = -1
			}
		}
		if start < 0 {
			continue
		}
		if lead < 0 {
			lead = start
		}
		end := start
		for _, t := range toks {
			if t.Kind != Whitespace {
				end = t.End
			}
		}
		terminated, termEnd := seg.terminated, seg.termEnd
		if seg.delimited && len(seg.toks) > 0 {
			terminated, termEnd = true, seg.toks[len(seg.toks)-1].End
		}
		out = append(out, Statement{
			Text:       src[start:end],
			Start:      start,
			End:        end,
			Delimiter:  seg.delim,
			Terminated: terminated,
			TermEnd:    termEnd,
		})
		comments = append(comments, lead)
	}
	return out, comments
}

// StatementAt is StatementAtWith in BlankLineAndSemicolon mode.
func StatementAt(src string, caret int, d Dialect) (Statement, bool) {
	return StatementAtWith(src, caret, d, SplitOptions{Mode: BlankLineAndSemicolon})
}

// StatementAtWith returns the statement containing caret. Between statements
// a caret on the comment lines right before a statement is that
// statement's, as DBeaver reads it. Else it returns the previous statement
// when no whole blank line lies between its end and the caret's line;
// nothing when the caret's line is blank and statements lie on both
// sides; else the next statement, else the previous one.
func StatementAtWith(src string, caret int, d Dialect, o SplitOptions) (Statement, bool) {
	stmts, comments := splitWithComments(src, d, o)
	var prev, next *Statement
	nextComments := 0
	for i := range stmts {
		s := &stmts[i]
		if caret >= s.Start && caret <= s.End {
			return *s, true
		}
		if s.End < caret {
			prev = s
		} else if next == nil && s.Start > caret {
			next, nextComments = s, comments[i]
		}
	}
	line := lineStart(src, caret)
	if next != nil && line >= lineStart(src, nextComments) && (prev == nil || line > prev.End) {
		return *next, true
	}
	blankBefore := prev != nil && blankLineBetween(src, prev.End, caret)
	if prev != nil && (next == nil || !blankBefore) {
		return *prev, true
	}
	if blankBefore && blankLine(src, caret) {
		return Statement{}, false
	}
	if next != nil {
		return *next, true
	}
	return Statement{}, false
}

// lineStart returns where the line holding s[at] starts.
func lineStart(s string, at int) int {
	return strings.LastIndexAny(s[:min(at, len(s))], "\r\n") + 1
}

// blankLine reports whether the line holding s[at] holds only whitespace.
func blankLine(s string, at int) bool {
	at = min(at, len(s))
	end := strings.IndexAny(s[at:], "\r\n")
	if end < 0 {
		end = len(s) - at
	}
	return strings.TrimLeft(s[lineStart(s, at):at+end], " \t\f\v") == ""
}

// blankLineBetween reports whether a whole whitespace-only line lies between
// two newlines inside s[from:to).
func blankLineBetween(s string, from, to int) bool {
	if to > len(s) {
		to = len(s)
	}
	lastNewline, blank := -1, false
	for i := from; i < to; i++ {
		switch r := s[i]; {
		case r == '\n':
			if lastNewline >= 0 && blank {
				return true
			}
			lastNewline, blank = i, true
		case r != ' ' && r != '\t' && r != '\r':
			blank = false
		}
	}
	return false
}
