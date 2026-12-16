package widgets

import (
	"fmt"
	"hash/maphash"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"dgopher/internal/settings"
	"dgopher/internal/sqltext"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// KeyLabel writes a shortcut as the platform does: ⌘ on macOS, Ctrl
// elsewhere.
func KeyLabel(k string) string {
	if runtime.GOOS == "darwin" {
		return k
	}
	r := strings.NewReplacer("⌘", "Ctrl+", "⌥", "Alt+", "⇧", "Shift+", "↵", "Enter")
	return r.Replace(k)
}

func FirstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func HumanCount(n int64) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.1fB", float64(n)/1e9)
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 10_000:
		return fmt.Sprintf("%dk", n/1000)
	}
	return fmt.Sprint(n)
}

func HumanBytes(n int64) string {
	switch {
	case n < 0:
		return "—"
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// Count is a number of things, the noun in the plural unless one: "1
// row", "3 rows".
func Count[N ~int | ~int64](n N, noun string) string {
	return fmt.Sprintf("%d %s%s", n, noun, Plural(int(n)))
}

// GroupedCount is Count with the thousands apart: "4,182 files".
func GroupedCount[N ~int | ~int64](n N, noun string) string {
	return settings.GroupDigits(strconv.FormatInt(int64(n), 10)) + " " + noun + Plural(int(n))
}

func Plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func FormatDuration(d time.Duration) string {
	switch {
	case d < time.Millisecond:
		return fmt.Sprintf("%dµs", d.Microseconds())
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	case d < time.Minute:
		return fmt.Sprintf("%.2fs", d.Seconds())
	}
	return d.Round(time.Second).String()
}

// ShortDuration writes d as "1m" or "30s", not "1m0s".
func ShortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// EventTime is when an event of a live list happened, to the
// millisecond, as a log's lines show it.
func EventTime(t time.Time) ui.Element {
	return ui.Text(t.Format("15:04:05.000")).Style(style.Font(MonoFont), style.FontSize(TextMeta), style.TextColor(MutedColor()))
}

// Clock writes how long something has run as a clock does, in minutes and
// seconds, with hours once there are any: as wide from one second to the
// next, so that what is beside it keeps its place.
func Clock(d time.Duration) string {
	s := int(d / time.Second)
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// RelativeTime says how long ago d was, or how far ahead, roughly.
func RelativeTime(d time.Duration) string {
	ago := d >= 0
	if !ago {
		d = -d
	}
	var s string
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		s = Count(int(d/time.Minute), "minute")
	case d < 48*time.Hour:
		s = Count(int(d/time.Hour), "hour")
	case d < 60*24*time.Hour:
		s = Count(int(d/(24*time.Hour)), "day")
	case d < 730*24*time.Hour:
		s = Count(int(d/(30*24*time.Hour)), "month")
	default:
		s = Count(int(d/(365*24*time.Hour)), "year")
	}
	if ago {
		return s + " ago"
	}
	return "in " + s
}

func OneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// Cut cuts text to at most n characters, the last an ellipsis when it is
// cut.
func Cut(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// SQLLine is a statement on one line, as OneLine writes it, in the
// editor's colors for d: for lists of statements, as query history's.
func SQLLine(sql string, d sqltext.Dialect, n int) ui.Element {
	c := ui.Current()
	label := OneLine(sql, n)
	spans := func() []ui.Span {
		return sqlLineCached(sql, d, PaletteFor(c), n, label).spans
	}
	return ui.Spans(spans).Style(style.Font(MonoFont)).Label(label)
}

func sqlLineCached(sql string, d sqltext.Dialect, pal *Palette, n int, text string) sqlLineDrawn {
	key := sqlLineKey{dialect: d, n: n, palette: pal}
	if len(sql) <= sqlLineKeyMax {
		key.sql = sql
	} else {
		// A large script is kept by its hash, not held whole.
		key.sum, key.size = maphash.String(sqlLineSeed, sql), len(sql)
	}
	sqlLinesMu.Lock()
	line, ok := sqlLines[key]
	if !ok {
		if len(sqlLines) >= sqlLinesMax {
			clear(sqlLines)
		}
		line = sqlLineDrawn{spans: sqlLineSpans(sql, d, pal.Syntax, n), text: text}
		sqlLines[key] = line
	}
	sqlLinesMu.Unlock()
	return line
}

// sqlLines keeps the runs of the lines SQLLine drew, as tokenizing a
// thousand statements every frame takes tens of milliseconds; it is
// emptied once it holds sqlLinesMax.
var (
	sqlLinesMu sync.Mutex
	sqlLines   = map[sqlLineKey]sqlLineDrawn{}
)

type sqlLineDrawn struct {
	spans []ui.Span
	text  string
}

const sqlLinesMax = 4096

type sqlLineKey struct {
	sql     string
	sum     uint64
	size    int
	dialect sqltext.Dialect
	n       int
	palette *Palette
}

// sqlLineKeyMax is the longest statement sqlLines holds as its key.
const sqlLineKeyMax = 4096

var sqlLineSeed = maphash.MakeSeed()

// sqlLineSpans are the runs of SQLLine, each token in its kind's color;
// identifiers, punctuation and what has no color take the text's. The
// statement is read in its lines, so that a line comment ends where its
// line did, then put on one, cut at n characters as OneLine cuts it.
func sqlLineSpans(sql string, d sqltext.Dialect, syntax map[sqltext.Kind]style.Color, n int) []ui.Span {
	var spans []ui.Span
	var lastCol, noColor style.Color
	left, space := n, false
	add := func(text string, col style.Color) {
		if last := len(spans) - 1; last >= 0 && lastCol == col {
			spans[last].Text += text
			return
		}
		var st style.Attr
		if col.IsSet() {
			st = style.TextColor(col)
		}
		spans = append(spans, ui.Span{Text: text, Style: st})
		lastCol = col
	}
	for _, tok := range sqltext.Tokenize(sqlLinePrefix(sql, n), d) {
		text := strings.Join(strings.Fields(tok.Text), " ")
		if text == "" {
			space = len(spans) > 0
			continue
		}
		if space {
			if left <= 0 {
				add("…", noColor)
				return spans
			}
			add(" ", noColor)
			left--
			space = false
		}
		r := []rune(text)
		if len(r) > left {
			if left > 0 {
				add(string(r[:left]), syntax[tok.Kind])
			}
			add("…", noColor)
			return spans
		}
		add(text, syntax[tok.Kind])
		left -= len(r)
	}
	return spans
}

// sqlLinePrefix returns a UTF-8-safe prefix of sql (past leading whitespace)
// long enough to produce the same first n collapsed runes as tokenizing the
// full script, plus a small margin so a token straddling n stays intact.
func sqlLinePrefix(sql string, n int) string {
	limit := max(n, 0) + 64
	if len(sql) <= limit {
		return sql
	}
	sql = strings.TrimLeftFunc(sql, unicode.IsSpace)
	collapsed, inSpace := 0, false
	maxBytes := max(16<<10, limit*4)
	for i, r := range sql {
		if collapsed >= limit || i >= maxBytes {
			return sql[:i]
		}
		space := unicode.IsSpace(r)
		if !space || !inSpace {
			collapsed++
		}
		inSpace = space
	}
	return sql
}

// TextStart is a text's first n bytes, then an ellipsis: a text area lays
// a larger text out slowly.
func TextStart(text string, n int) string {
	if len(text) <= n {
		return text
	}
	return strings.ToValidUTF8(text[:n], "") + "\n…"
}

// Sentence makes an error's text a sentence: a capital first, a stop
// last, unless it ends in one.
func Sentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return s
	}
	r, n := utf8.DecodeRuneInString(s)
	s = string(unicode.ToUpper(r)) + s[n:]
	if strings.ContainsAny(s[len(s)-1:], ".!?") {
		return s
	}
	return s + "."
}
