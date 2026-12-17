package app

import (
	"fmt"
	"testing"

	"dgopher/internal/testutil"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/host/hosttest"

	"github.com/egoist/mygo/ui"
)

func TestTrackSettings(t *testing.T) {
	t.Run("App", func(t *testing.T) {
		a := newTestApp(t)
		var base host.Base = a
		var watched []int

		tt := testutil.NewTester(t, func() {
			a.viewMain()
			ui.Watch(func() int {
				base.TrackSettings()
				return base.Settings().PageSize
			}, func(v, _ int) {
				watched = append(watched, v)
			})
			ui.Text(func() string {
				base.TrackSettings()
				return fmt.Sprintf("page:%d", base.Settings().PageSize)
			})
		}, 1000, 700)
		tt.Frame()

		initial := base.Settings().PageSize
		if !tt.HasText(fmt.Sprintf("page:%d", initial)) {
			t.Fatalf("initial TrackSettings text missing: %q", tt.Texts())
		}
		if len(watched) != 1 || watched[0] != initial {
			t.Fatalf("initial watched = %v, want [%d]", watched, initial)
		}

		// Direct SaveSettings() must wake TrackSettings() subscribers.
		base.Settings().PageSize = initial + 250
		base.SaveSettings()
		tt.Frame()

		want := initial + 250
		if !tt.HasText(fmt.Sprintf("page:%d", want)) {
			t.Fatalf("TrackSettings text did not update after SaveSettings(): %q", tt.Texts())
		}
		if len(watched) != 2 || watched[1] != want {
			t.Fatalf("watched after SaveSettings = %v, want [%d %d]", watched, initial, want)
		}
	})

	t.Run("FakeHost", func(t *testing.T) {
		h := hosttest.NewFakeHost(t)
		var base host.Base = h
		var watched []int

		h.Overlay = func() {
			ui.Watch(func() int {
				base.TrackSettings()
				return base.Settings().PageSize
			}, func(v, _ int) {
				watched = append(watched, v)
			})
			ui.Text(func() string {
				base.TrackSettings()
				return fmt.Sprintf("fake-page:%d", base.Settings().PageSize)
			})
		}

		tt := testutil.NewTester(t, h.View, 600, 400)
		tt.Frame()

		initial := base.Settings().PageSize
		if !tt.HasText(fmt.Sprintf("fake-page:%d", initial)) {
			t.Fatalf("initial FakeHost TrackSettings text missing: %q", tt.Texts())
		}

		base.Settings().PageSize = initial + 100
		base.SaveSettings()
		tt.Frame()
		if !tt.HasText(fmt.Sprintf("fake-page:%d", initial+100)) {
			t.Fatalf("FakeHost TrackSettings did not update after SaveSettings(): %q", tt.Texts())
		}

		base.Settings().PageSize = initial + 200
		h.NotifySettingsChanged()
		tt.Frame()
		if !tt.HasText(fmt.Sprintf("fake-page:%d", initial+200)) {
			t.Fatalf("FakeHost TrackSettings did not update after NotifySettingsChanged(): %q", tt.Texts())
		}
		if len(watched) != 3 || watched[1] != initial+100 || watched[2] != initial+200 {
			t.Fatalf("FakeHost watched = %v", watched)
		}
	})
}
