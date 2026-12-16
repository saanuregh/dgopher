package panes

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// Splits put groups where they were asked; neighbours are found across
// splits; a group taken out gives its place and the focus to the one
// beside.
func TestSplitNeighborRemove(t *testing.T) {
	l := New()
	a := l.Focused()
	b := l.Split(a, Right) // a | b
	c := l.Split(b, Down)  // a | (b / c)
	d := l.Split(a, Left)  // (d | a) | (b / c)
	if got := l.Groups(); len(got) != 4 || got[0] != d || got[1] != a || got[2] != b || got[3] != c {
		t.Fatalf("groups %v", ids(got))
	}
	if l.Focused() != a {
		t.Fatal("a split took the focus")
	}
	for _, tc := range []struct {
		from *Group
		d    Direction
		want *Group
	}{
		{a, Right, b}, {a, Left, d}, {d, Left, nil}, {c, Up, b}, {b, Down, c}, {c, Left, a}, {b, Up, nil}, {d, Right, a},
	} {
		if got := l.Neighbor(tc.from, tc.d); got != tc.want {
			t.Errorf("neighbour of %d toward %d: %v, want %v", tc.from.ID, tc.d, idOf(got), idOf(tc.want))
		}
	}
	l.Focus(b)
	if next := l.Remove(b); next != c || l.Focused() != c {
		t.Fatalf("after b: focus %v", idOf(l.Focused()))
	}
	if got := l.Groups(); len(got) != 3 || l.Neighbor(a, Right) != c {
		t.Fatalf("groups %v", ids(got))
	}
	l.Focus(d)
	l.Remove(d)
	if l.Focused() != a {
		t.Fatalf("after d: focus %v", idOf(l.Focused()))
	}
	l.Remove(a)
	if l.Remove(c) != nil || l.Len() != 1 || l.Focused() != c {
		t.Fatal("the last group went")
	}
}

func TestSaveRestore(t *testing.T) {
	l := New()
	b := l.Split(l.Focused(), Right)
	l.Split(b, Down)
	l.Root().Percent.Set(30)
	r := Restore(l.Save())
	if r.Len() != 3 || r.Root().Percent.Peek() != 30 || r.Root().Then.Axis != Column {
		t.Fatalf("restored %+v", r.Save())
	}
	if Restore(&Saved{First: &Saved{}}).Len() != 1 {
		t.Error("a broken tree made more than one group")
	}
	ids := map[int]bool{}
	for _, g := range r.Groups() {
		if ids[g.ID] {
			t.Error("two groups share an ID")
		}
		ids[g.ID] = true
	}
}

func ids(groups []*Group) []int {
	out := make([]int, len(groups))
	for i, g := range groups {
		out[i] = g.ID
	}
	return out
}

func idOf(g *Group) any {
	if g == nil {
		return nil
	}
	return g.ID
}

// The group beside one is the nearest of the node it shares a split with,
// whichever has the focus.
func TestBeside(t *testing.T) {
	l := New()
	a := l.Focused()
	b := l.Split(a, Right)
	c := l.Split(b, Right)
	l.Focus(a)
	if got := l.Beside(c); got != b {
		t.Fatalf("beside c: group %d, want b", l.Index(got))
	}
	if got := l.Beside(a); got != b {
		t.Fatalf("beside a: group %d, want b (nearest of b|c from the left)", l.Index(got))
	}
}

func TestReactiveSignals(t *testing.T) {
	ui.TakeTurn(t)
	l := New()
	a := l.Focused()
	if a.TabScroll == nil || a.RevealTab == nil || a.Dropping == nil {
		t.Fatal("group signals not initialized")
	}

	verCalls, focusCalls, lenCalls := 0, 0, 0
	var lastVer, lastLen int
	var lastFocused *Group

	tt := ui.NewTester(func() {
		ui.Watch(l.Version, func(v, _ int) {
			verCalls++
			lastVer = v
		})
		ui.Watch(l.Focused, func(g, _ *Group) {
			focusCalls++
			lastFocused = g
		})
		ui.Watch(l.Len, func(n, _ int) {
			lenCalls++
			lastLen = n
		})
	}, 100, 100)
	t.Cleanup(tt.Close)

	if verCalls != 1 || lastVer != 0 || focusCalls != 1 || lastFocused != a || lenCalls != 1 || lastLen != 1 {
		t.Fatalf("initial: ver=%d(%d) focus=%d(%v) len=%d(%d)", verCalls, lastVer, focusCalls, idOf(lastFocused), lenCalls, lastLen)
	}

	// Split bumps Version and Len, does not change Focused.
	b := l.Split(a, Right)
	if verCalls != 2 || lastVer != 1 || lenCalls != 2 || lastLen != 2 || focusCalls != 1 || lastFocused != a {
		t.Fatalf("after Split: ver=%d(%d) len=%d(%d) focus=%d(%v)", verCalls, lastVer, lenCalls, lastLen, focusCalls, idOf(lastFocused))
	}

	// Changing Focus or Percent must NOT bump Version or Len.
	l.Focus(b)
	l.Root().Percent.Set(65)
	if verCalls != 2 || lenCalls != 2 || focusCalls != 2 || lastFocused != b {
		t.Fatalf("after Focus+Percent: ver=%d len=%d focus=%d(%v)", verCalls, lenCalls, focusCalls, idOf(lastFocused))
	}

	// Removing focused group bumps Version, decrements Len, and updates Focused.
	l.Remove(b)
	if verCalls != 3 || lastVer != 2 || lenCalls != 3 || lastLen != 1 || focusCalls != 3 || lastFocused != a {
		t.Fatalf("after Remove: ver=%d(%d) len=%d(%d) focus=%d(%v)", verCalls, lastVer, lenCalls, lastLen, focusCalls, idOf(lastFocused))
	}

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
