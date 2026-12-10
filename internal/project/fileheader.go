package project

import (
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// FileConnection is the connection a query file's header names, ""
// for none, as read when the file had its modification time and size.
type FileConnection struct {
	ID   string
	Mod  time.Time
	Size int64
}

// headerLines is how many lines at the top of a query file may name its
// connection.
const headerLines = 5

var (
	connHeader = regexp.MustCompile(`^\s*--\s*connection:\s*(\S+)`)
	// connHeaderTyped is a header line up to a caret in its connection.
	connHeaderTyped = regexp.MustCompile(`^\s*--\s*connection:\s*(\S*)$`)
	// viewHeader is the header line naming the view the file opens in:
	// one of the two, so that a comment of the user's starting "view:" is
	// never taken for it, and rewritten.
	viewHeader = regexp.MustCompile(`(?i)^\s*--\s*view:\s*(script|notebook)\s*$`)
)

// NotebookView is the view a header line names for a file to open as a
// notebook; any other, or none, opens it as a script.
const NotebookView = "notebook"

// notebookHeader is the header line naming the notebook view.
const notebookHeader = "-- view: " + NotebookView

// HeaderView returns the view a query file's header line names, as
// NotebookView, "" when it names none.
func HeaderView(text string) string {
	for i, line := range strings.SplitN(text, "\n", headerLines+1) {
		if i == headerLines {
			break
		}
		if m := viewHeader.FindStringSubmatch(strings.TrimRight(line, "\r")); m != nil {
			return strings.ToLower(m[1])
		}
	}
	return ""
}

// SetHeaderView has a query file's header name the notebook view, after
// the line naming its connection, or at the top without one; or, for the
// script, takes the line out. The rest of the text keeps.
func SetHeaderView(text string, notebook bool) string {
	at, after := 0, -1
	for i, line := range strings.SplitN(text, "\n", headerLines+1) {
		if i == headerLines {
			break
		}
		end := min(at+len(line)+1, len(text))
		if viewHeader.MatchString(strings.TrimRight(line, "\r")) {
			if notebook {
				return text[:at] + notebookHeader + text[at+len(strings.TrimRight(line, "\r")):]
			}
			if at == 0 && strings.HasPrefix(text[end:], "\n") {
				end++ // the blank line set the header apart, alone at the top
			}
			return text[:at] + text[end:]
		}
		if after < 0 && connHeader.MatchString(line) {
			after = end
		}
		at = end
	}
	if !notebook {
		return text
	}
	if after < 0 {
		return notebookHeader + "\n\n" + text
	}
	if after == len(text) && !strings.HasSuffix(text, "\n") {
		return text + "\n" + notebookHeader + "\n"
	}
	return text[:after] + notebookHeader + "\n" + text[after:]
}

// HeaderEnd is where a query file's header ends: past its lines naming
// the connection and the view, and the blank lines after them; 0 without
// them.
func HeaderEnd(text string) int {
	at, end := 0, 0
	for i, line := range strings.SplitN(text, "\n", headerLines+1) {
		if i == headerLines {
			break
		}
		next := min(at+len(line)+1, len(text))
		if connHeader.MatchString(line) || viewHeader.MatchString(strings.TrimRight(line, "\r")) {
			end = next
		}
		at = next
	}
	for end > 0 && end < len(text) && (text[end] == '\n' || text[end] == '\r') {
		end++
	}
	return end
}

// HeaderConnection returns the connection a query file names in one of
// its first lines, "" when it names none.
func HeaderConnection(text string) string {
	for i, line := range strings.SplitN(text, "\n", headerLines+1) {
		if i == headerLines {
			break
		}
		if m := connHeader.FindStringSubmatch(line); m != nil {
			return m[1]
		}
	}
	return ""
}

// RenameHeaderConnection points a text's header line at the connection
// new when it names old, and reports whether it did; the rest of the text
// keeps.
func RenameHeaderConnection(text, old, new string) (string, bool) {
	at := 0
	for i, line := range strings.SplitN(text, "\n", headerLines+1) {
		if i == headerLines {
			break
		}
		if m := connHeader.FindStringSubmatchIndex(line); m != nil {
			if line[m[2]:m[3]] != old {
				return text, false
			}
			return text[:at+m[2]] + new + text[at+m[3]:], true
		}
		at += len(line) + 1
	}
	return text, false
}

// HeaderAt reports whether caret, a byte offset into text, is at the end
// of the connection a header line names, as while typing it, and where
// that name starts and what of it is typed.
func HeaderAt(text string, caret int) (start int, typed string, ok bool) {
	caret = max(0, min(caret, len(text)))
	line := strings.LastIndexByte(text[:caret], '\n') + 1
	if strings.Count(text[:line], "\n") >= headerLines {
		return 0, "", false
	}
	if next, _ := utf8.DecodeRuneInString(text[caret:]); caret < len(text) && !unicode.IsSpace(next) {
		return 0, "", false
	}
	m := connHeaderTyped.FindStringSubmatch(text[line:caret])
	if m == nil {
		return 0, "", false
	}
	return caret - len(m[1]), m[1], true
}
