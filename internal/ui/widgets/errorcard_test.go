package widgets_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
	"github.com/go-sql-driver/mysql"
)

const cardDetail = "dial tcp 10.0.0.5:5432: connect: connection refused\nis the server running?"

// Copy hands over the full text, every line of it, not the first.
func TestErrorCardCopiesFullText(t *testing.T) {
	r := widgets.ErrorReport{Title: "Could not connect", Hint: "The server refused the connection.", Detail: cardDetail}
	open := ui.NewSignal(false)
	tt := testutil.NewTester(t, func() {
		c := ui.Current()
		widgets.ErrorCard(r, open, c.WriteClipboard, nil)
	}, 600, 400)
	testutil.Settled(t, tt, "Copy")
	if err := tt.Click("Copy"); err != nil {
		t.Fatal(err)
	}
	if got := tt.Clipboard(); got != cardDetail {
		t.Fatalf("clipboard: %q", got)
	}
}

// Clicking an action runs it and reports which one it was.
func TestErrorCardRunsAction(t *testing.T) {
	retries, edits := 0, 0
	r := widgets.ErrorReport{Title: "Could not connect", Detail: cardDetail, Actions: []widgets.ErrorAction{
		{Label: "Edit connection", Run: func() { edits++ }},
		{Label: "Retry", Run: func() { retries++ }},
	}}
	open := ui.NewSignal(false)
	clicked := false
	tt := testutil.NewTester(t, func() {
		widgets.ErrorCard(r, open, nil, func() { clicked = true })
	}, 600, 400)
	testutil.Settled(t, tt, "Retry")
	if err := tt.Click("Retry"); err != nil {
		t.Fatal(err)
	}
	if !clicked || retries != 1 || edits != 0 {
		t.Fatalf("Retry: clicked %v, %d retries, %d edits", clicked, retries, edits)
	}
}

// Without a hint the full text shows at once; with one it waits behind a
// closed Details disclosure.
func TestErrorCardOpensDetailsWithoutHint(t *testing.T) {
	hint := ui.NewSignal("")
	open := ui.NewSignal(false)
	tt := testutil.NewTester(t, func() {
		ui.DynamicOn(hint.Get, func(h string) {
			r := widgets.ErrorReport{Title: "Could not connect", Hint: h, Detail: cardDetail}
			widgets.ErrorCard(r, open, nil, nil)
		})
	}, 600, 400)
	tt.Frame()
	if !testutil.HasTextContaining(tt, "connection refused") {
		t.Fatalf("no hint: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "errorcard-no-hint")

	hint.Set("The server refused the connection.")
	tt.Frame()
	if testutil.HasTextContaining(tt, "connection refused") || !tt.HasText("Details") {
		t.Fatalf("hint, closed: %q", tt.Texts())
	}
	if err := tt.Click("Details"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the details", func() bool { return testutil.HasTextContaining(tt, "connection refused") })
	if !open.Peek() {
		t.Fatal("Details did not open the caller's disclosure")
	}
	testutil.Snapshot(t, tt, "errorcard-hint-open")
}

// A database error's report and text carry the hint DescribeError finds,
// as for a transaction that clashed; another error's carry none.
func TestErrorReportOfDatabaseError(t *testing.T) {
	clash := fmt.Errorf("commit: %w", &mysql.MySQLError{Number: 9007, Message: "Write conflict"})
	hint := db.DescribeError(clash).Hint
	if r := widgets.ErrorReportOf("Could not commit", clash); hint == "" || r.Hint != hint || r.Title != "Could not commit" || r.Detail != clash.Error() {
		t.Fatalf("report %+v", r)
	}
	if got := widgets.ErrorText(clash); got != clash.Error()+"\n\n"+hint {
		t.Fatalf("text %q", got)
	}
	plain := errors.New("plain")
	if r := widgets.ErrorReportOf("x", plain); r.Hint != "" || widgets.ErrorText(plain) != "plain" {
		t.Fatalf("report %+v, text %q", r, widgets.ErrorText(plain))
	}
}

// A banner shows the title and the first line of the text, redacted, with
// the report's actions and a Details button that hands the report over.
func TestErrorBanner(t *testing.T) {
	retries := 0
	var shown *widgets.ErrorReport
	r := widgets.ErrorReport{Title: "Could not count the rows", Detail: "ALTER USER app WITH PASSWORD 'hunter2'\nsecond line",
		Actions: []widgets.ErrorAction{{Label: "Retry", Run: func() { retries++ }}}}
	tt := testutil.NewTester(t, func() {
		widgets.ErrorBanner(r, func(r widgets.ErrorReport) { shown = &r })
	}, 800, 200)
	testutil.Settled(t, tt, "Retry")
	for _, s := range tt.Texts() {
		if strings.Contains(s, "hunter2") || strings.Contains(s, "second line") {
			t.Fatalf("the banner shows %q", s)
		}
	}
	if !tt.HasText("Details") {
		t.Fatalf("no Details: %q", tt.Texts())
	}
	if err := tt.Click("Retry"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Details"); err != nil {
		t.Fatal(err)
	}
	if retries != 1 || shown == nil || shown.Title != r.Title {
		t.Fatalf("retries %d, shown %+v", retries, shown)
	}
}

// With a hint, the banner leads with it rather than the raw text.
func TestErrorBannerPrefersHint(t *testing.T) {
	r := widgets.ErrorReport{Title: "Could not connect", Hint: "The server refused the connection.", Detail: cardDetail}
	tt := testutil.NewTester(t, func() { widgets.ErrorBanner(r, nil) }, 800, 200)
	testutil.Settled(t, tt, "Details")
	found := false
	for _, s := range tt.Texts() {
		if strings.Contains(s, "refused the connection") {
			found = true
		}
		if strings.Contains(s, "10.0.0.5") {
			t.Fatalf("the raw text shows: %q", s)
		}
	}
	if !found {
		t.Fatalf("no hint: %q", tt.Texts())
	}
}
