package redis

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/ui/chart"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// seriesSpans are how far back from its last sample a series' chart
// goes; the last is the whole series.
var seriesSpans = []struct {
	label string
	span  time.Duration
}{{"Hour", time.Hour}, {"Day", 24 * time.Hour}, {"Week", 7 * 24 * time.Hour}, {"Month", 30 * 24 * time.Hour}, {"All", 0}}

// seriesPoints is about how many points a chart of a series shows, each
// the average of a bucket of samples.
const seriesPoints = 500

// seriesState is a time series' chart, with what it was read for.
type seriesState struct {
	span     *ui.Signal[int] // an index of seriesSpans
	readFor  string
	loading  *ui.Signal[bool]
	err      *ui.Signal[string]
	first    *ui.Signal[time.Time]
	last     *ui.Signal[time.Time]
	props    *ui.Signal[[]db.Property]
	bucket   *ui.Signal[time.Duration]
	source   *ui.Signal[*chart.Source]
	chart    chart.Chart
	newAt    *ui.Signal[string] // the new sample's time, as typed
	newValue *ui.Signal[string]
	reads    int // counts the reads: a stale one's result is dropped
}

func (s *seriesState) ensure() {
	if s.span == nil {
		s.span = ui.NewSignal(0)
	}
	if s.loading == nil {
		s.loading = ui.NewSignal(false)
	}
	if s.err == nil {
		s.err = ui.NewSignal("")
	}
	if s.first == nil {
		s.first = ui.NewSignal(time.Time{})
	}
	if s.last == nil {
		s.last = ui.NewSignal(time.Time{})
	}
	if s.props == nil {
		s.props = ui.NewSignalFunc[[]db.Property](nil, nil)
	}
	if s.bucket == nil {
		s.bucket = ui.NewSignal[time.Duration](0)
	}
	if s.source == nil {
		s.source = ui.NewSignal[*chart.Source](nil)
	}
	if s.newAt == nil {
		s.newAt = ui.NewSignal("")
	}
	if s.newValue == nil {
		s.newValue = ui.NewSignal("")
	}
}

func (s *seriesState) reset() {
	s.ensure()
	s.reads++
	s.span.Set(0)
	s.readFor = ""
	s.loading.Set(false)
	s.err.Set("")
	s.first.Set(time.Time{})
	s.last.Set(time.Time{})
	s.props.Set(nil)
	s.bucket.Set(0)
	s.source.Set(nil)
	s.newAt.Set("")
	s.newValue.Set("")
}

// loadSeries reads a series' description, then its samples over the span
// chosen, by buckets.
func (r *Tab) loadSeries() {
	s := &r.series
	s.ensure()
	s.loading.Set(true)
	s.err.Set("")
	s.reads++
	spanIdx := s.span.Peek()
	cfg, key, span, read := r.conn.Config, r.selected.Peek(), seriesSpans[spanIdx].span, s.reads
	kv := r.requireKV(s.loading, s.err)
	if kv == nil {
		return
	}
	s.readFor = key + "\x00" + seriesSpans[spanIdx].label
	r.loadLatest(func() bool { return read == s.reads }, s.loading, s.err, 30*time.Second, func(ctx context.Context) (func(), error) {
		start := time.Now()
		first, last, props, err := kv.SeriesInfo(ctx, key)
		var samples []db.Sample
		var bucket time.Duration
		if err == nil && !last.IsZero() {
			from := first
			if span > 0 && last.Add(-span).After(first) {
				from = last.Add(-span)
			}
			bucket = max(last.Sub(from)/seriesPoints, time.Millisecond).Truncate(time.Millisecond)
			samples, err = kv.SeriesRange(ctx, key, from, last, bucket)
		}
		r.recordRead(cfg, "read the samples of time series key "+key, int64(len(samples)), start, err)
		return func() {
			s.first.Set(first)
			s.last.Set(last)
			s.props.Set(props)
			s.bucket.Set(bucket)
			rows := lists.Map(samples, func(p db.Sample) []any { return []any{p.At, p.Value} })
			src := &chart.Source{Cols: []db.ColumnInfo{{Name: "time", Type: "TIMESTAMP"}, {Name: "average", Type: "DOUBLE"}}, Rows: rows}
			s.source.Set(src)
			s.chart.Refresh(src)
		}, err
	})
}

// seriesView charts a time series, with its description, and adds
// samples to it.
func (r *Tab) seriesView() {
	s := &r.series
	s.ensure()
	ui.Watch(func() string {
		return r.selected.Get() + "\x00" + seriesSpans[s.span.Get()].label
	}, func(want, _ string) {
		if s.readFor != want && !s.loading.Peek() {
			r.loadSeries()
		}
	})
	labels := make([]string, len(seriesSpans))
	for i, sp := range seriesSpans {
		labels[i] = sp.label
	}
	ui.Column().Style(style.Grow(1)).Children(func() {
		ui.Row().Style(style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceLG)), style.Gap(widgets.Space(widgets.SpaceMD)), style.Align(style.Center)).Children(func() {
			ui.Segmented(s.span, labels...).Label("Span charted")
			ui.Dynamic(func() {
				loading := s.loading.Get()
				errText := s.err.Get()
				first := s.first.Get()
				last := s.last.Get()
				bucket := s.bucket.Get()
				switch {
				case loading:
				case errText != "":
					widgets.FormError(errText).Style(style.SingleLine(true), style.Shrink(1))
				case last.IsZero():
					ui.Text("No samples yet.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
				default:
					ui.Textf("From %s to %s, averaged by %s", first.Format(time.DateTime), last.Format(time.DateTime), bucket).
						Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1))
				}
			})
		})
		ui.Row().Style(style.Grow(1), style.Align(style.Stretch)).Children(func() {
			ui.Column().Style(style.Grow(1)).Children(func() {
				ui.DynamicOn(s.source.Get, func(src *chart.Source) {
					if src != nil && len(src.Rows) > 0 {
						chart.View(&s.chart, src)
					}
				})
			})
			ui.Column().Style(style.Width(240), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 0, 1)).Children(func() {
				ui.List(s.props, func(p db.Property) string { return p.Name }, func(p db.Property, _ ui.ListRow) {
					ui.Column().Style(style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceMD))).Children(func() {
						ui.Text(p.Name).Style(widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()))
						ui.Text(p.Value).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall)).Selectable()
					})
				}).Style(style.Grow(1)).Label("Series properties")
			})
		})
		ui.Show(func() bool { return !r.isReadOnly() }, func() {
			ui.Row().Style(style.Padding(widgets.PadSectionY, widgets.PadSectionX), style.Gap(widgets.Space(widgets.SpaceSM)), style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0)).Children(func() {
				ui.TextInput(s.newAt).Placeholder("Time in ms, * for now").Style(style.Width(170), style.Font(widgets.MonoFont)).Label("Sample time")
				ui.TextInput(s.newValue).Placeholder("Value").Style(style.Width(140), style.Font(widgets.MonoFont)).Label("Sample value")
				ui.Button("Add Sample").OnClick(r.addSample)
			})
		})
	})
}

// addSample adds a sample to the series shown.
func (r *Tab) addSample() {
	s := &r.series
	s.ensure()
	at := cmp.Or(strings.TrimSpace(s.newAt.Peek()), "*")
	value := strings.TrimSpace(s.newValue.Peek())
	if _, err := strconv.ParseFloat(value, 64); err != nil {
		r.a.ShowError("Not added", fmt.Sprintf("%q is not a number.", value))
		return
	}
	if _, err := strconv.ParseInt(at, 10, 64); err != nil && at != "*" {
		r.a.ShowError("Not added", "A sample's time is milliseconds since 1970, or * for now.")
		return
	}
	r.write([]string{"TS.ADD", r.selected.Peek(), at, value}, func() {
		s.newAt.Set("")
		s.newValue.Set("")
		r.loadSeries()
	})
}
