package host

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	sty "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type miniHost struct {
	Base
	focusWant *ui.Signal[FocusReq]
	focusSeq  uint64
	connVer   map[*connection.Conn]*ui.Signal[uint64]
	pinches   int
	scrolls   int
}

func newMiniHost() *miniHost {
	return &miniHost{
		focusWant: ui.NewSignal(FocusReq{}),
		connVer:   map[*connection.Conn]*ui.Signal[uint64]{},
	}
}

func (m *miniHost) RequestFocus(target FocusTarget) {
	m.focusSeq++
	m.focusWant.Set(FocusReq{Target: target, Seq: m.focusSeq})
}

func (m *miniHost) FocusRequest() FocusReq { return m.focusWant.Get() }

func (m *miniHost) ClearFocus(seq uint64) {
	if cur := m.focusWant.Peek(); cur.Seq == seq {
		m.focusWant.Set(FocusReq{})
	}
}

func (m *miniHost) TrackConn(cn *connection.Conn) uint64 {
	if cn == nil {
		return 0
	}
	sig, ok := m.connVer[cn]
	if !ok {
		sig = ui.NewSignal[uint64](0)
		m.connVer[cn] = sig
		cn.OnChange = func() { sig.Set(sig.Peek() + 1) }
	}
	return sig.Get()
}

func (m *miniHost) ZoomPinch(ui.Pinch) { m.pinches++ }

func (m *miniHost) ZoomScroll(ev ui.ScrollEvent) bool {
	if ev.Mods == ui.Cmd {
		m.scrolls++
		return true
	}
	return false
}

func checkClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) != 0 {
		t.Errorf("Untracked = %v", got)
	}
	if got := tt.OwnedWrites(); len(got) != 0 {
		t.Errorf("OwnedWrites = %v", got)
	}
	if got := tt.StaticEffects(); len(got) != 0 {
		t.Errorf("StaticEffects = %v", got)
	}
	if got := tt.StoreWrites(); len(got) != 0 {
		t.Errorf("StoreWrites = %v", got)
	}
	if got := tt.DisposedMemos(); len(got) != 0 {
		t.Errorf("DisposedMemos = %v", got)
	}
}

func TestOnFocusTargetAndConnStatusAndZoom(t *testing.T) {
	ui.TakeTurn(t)
	h := newMiniHost()
	cn := &connection.Conn{Config: db.Config{Name: "pg", Engine: db.Postgres}}
	var focused int
	var statuses []connection.Status

	tt := ui.NewTester(func() {
		root := ui.Box().Style(sty.Width(sty.Fill), sty.Height(sty.Fill))
		AttachZoom(h, root)
		root.Children(func() {
			OnFocusTarget(h, FocusFilter, func() bool {
				focused++
				return true
			})
			status := ConnStatus(h, cn)
			ui.Watch(status, func(v, _ connection.Status) {
				statuses = append(statuses, v)
			})
		})
	}, 200, 200)
	t.Cleanup(tt.Close)

	h.RequestFocus(FocusFilter)
	if focused != 1 || h.focusWant.Peek().Seq != 0 {
		t.Fatalf("first focus: focused=%d want=%+v", focused, h.focusWant.Peek())
	}
	// Requesting the same target twice fires again because Seq increments.
	h.RequestFocus(FocusFilter)
	if focused != 2 || h.focusWant.Peek().Seq != 0 {
		t.Fatalf("second focus: focused=%d want=%+v", focused, h.focusWant.Peek())
	}
	// Different target is not consumed.
	h.RequestFocus(FocusEditor)
	if focused != 2 || h.focusWant.Peek().Target != FocusEditor {
		t.Fatalf("other target: focused=%d want=%+v", focused, h.focusWant.Peek())
	}

	// ConnStatus tracks cn.Changed().
	cn.Status = connection.StatusConnected
	cn.Changed()
	if len(statuses) != 2 || statuses[0] != connection.StatusIdle || statuses[1] != connection.StatusConnected {
		t.Fatalf("statuses = %v", statuses)
	}

	// AttachZoom forwards pinch and Cmd+scroll.
	tt.Pinch(ui.Point{X: 50, Y: 50}, 1.2)
	tt.SendScroll(ui.Point{X: 50, Y: 50}, ui.ScrollEvent{DY: -50, Mods: ui.Cmd, Precise: true})
	if h.pinches != 1 || h.scrolls != 1 {
		t.Fatalf("zoom: pinches=%d scrolls=%d", h.pinches, h.scrolls)
	}

	checkClean(t, tt)
}

func TestSessionTxStateUI(t *testing.T) {
	ui.TakeTurn(t)
	var st SessionTxState
	cfg := db.Config{Name: "pg", Engine: db.Postgres}
	busy := ui.NewSignal("")
	var ended []bool

	tt := ui.NewTester(func() {
		ui.Column().Style(sty.Width(sty.Fill), sty.Height(sty.Fill)).Children(func() {
			ui.Row().Children(func() {
				st.EndButtons(&cfg, busy.Get, func(commit bool) { ended = append(ended, commit) })
			})
			st.Notice("pg")
		})
	}, 500, 200)
	t.Cleanup(tt.Close)
	tt.Frame()

	if tt.HasText("Commit") {
		t.Fatal("EndButtons shown before a transaction opened")
	}

	st.KeepTx(db.TxOpen, db.TxNone, time.Now())
	tt.Frame()
	if !tt.HasText("Commit") || !tt.HasText("Roll Back") {
		t.Fatalf("EndButtons not shown: %q", tt.Texts())
	}
	if err := tt.Click("Commit"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(ended) != 1 || !ended[0] {
		t.Fatalf("commit click: ended=%v", ended)
	}

	// Failed transaction disables Commit and shows Notice bar.
	st.KeepTx(db.TxFailed, db.TxNone, time.Now())
	tt.Frame()
	if !tt.HasText("The transaction failed: roll it back to go on.") {
		t.Fatalf("failed notice missing: %q", tt.Texts())
	}
	if err := tt.Click("Commit"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(ended) != 1 {
		t.Fatalf("Commit clicked while failed: ended=%v", ended)
	}
	if err := tt.Click("Roll Back"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(ended) != 2 || ended[1] {
		t.Fatalf("Roll Back click: ended=%v", ended)
	}

	// Inside another session's transaction shows the warning notice.
	st.KeepTx(db.TxNone, db.TxOpen, time.Now())
	st.SetTxOwner("Query 1")
	tt.Frame()
	if !tt.HasText(InsideTxLabel("Query 1", "pg", db.TxOpen)) {
		t.Fatalf("inside notice missing: %q", tt.Texts())
	}

	checkClean(t, tt)
}

type shellHost struct{ reports []widgets.ErrorReport }

func (h *shellHost) Post(fn func()) { fn() }
func (h *shellHost) Background(work func() func()) {
	if apply := work(); apply != nil {
		apply()
	}
}
func (h *shellHost) ShowReport(r widgets.ErrorReport) { h.reports = append(h.reports, r) }

// Opening or showing a file says when the system could not, and nothing
// when it could.
func TestShellCallsReportFailure(t *testing.T) {
	var asked []string
	var fail error
	call := func(path string) error { asked = append(asked, path); return fail }
	revealItem, openPath = call, call
	t.Cleanup(func() { revealItem, openPath = mygo.Shell.RevealItem, mygo.Shell.OpenPath })

	h := &shellHost{}
	RevealItem(h, "/exports/orders.csv")
	OpenPath(h, "Could not open the project folder", "/projects/main")
	if len(h.reports) != 0 {
		t.Fatalf("reported calls that worked: %+v", h.reports)
	}
	fail = os.ErrNotExist
	RevealItem(h, "/exports/gone.csv")
	OpenPath(h, "Could not open the project folder", "/projects/gone")
	if !slices.Equal(asked, []string{"/exports/orders.csv", "/projects/main", "/exports/gone.csv", "/projects/gone"}) {
		t.Fatalf("asked for %q", asked)
	}
	var titles []string
	for _, r := range h.reports {
		titles = append(titles, r.Title)
		if !strings.Contains(r.Hint+r.Detail, "not exist") {
			t.Errorf("%q does not say why: %+v", r.Title, r)
		}
	}
	if !slices.Equal(titles, []string{"Could not show the file in its folder", "Could not open the project folder"}) {
		t.Fatalf("reports %q", titles)
	}
}
