package chat

import (
	_ "embed"
	"math"
	"slices"
	"time"

	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// The chat's shaders, after MyGo's chat-glow example: the agent's orb,
// the message field's ring, and text shimmering while the agent works.
var (
	//go:embed shaders/orb.kage
	orbSource string
	//go:embed shaders/shimmer.kage
	shimmerSource string

	orbShader     = shader.MustCompile("package main\n" + widgets.GlowPalette + orbSource)
	shimmerShader = shader.MustCompile("package main\n" + shimmerSource)

	orbPhase, orbEnergy                    = orbShader.Uniform("Phase"), orbShader.Uniform("Energy")
	shimmerTime, shimmerBase, shimmerShine = shimmerShader.Uniform("Time"), shimmerShader.Uniform("Base"), shimmerShader.Uniform("Shine")
)

// The glow comes up over glowIn seconds and goes over glowOut; the orb's
// liveliness follows the work over liven. The ring glows ringPadding DIPs
// around the field, whose corners are fieldRadius.
const (
	glowIn, glowOut, liven = 0.35, 0.9, 0.5
	ringPadding            = 8
	fieldRadius            = 12
)

// glow is a chat's motion: its clock, how much the work glows, how lively
// the orb is and how far its colors moved, and the shaders' values.
type glow struct {
	now, glow, energy, phase float64
	last                     time.Time
	// focus is how much the ring glows for the field's focus.
	focus            float64
	working, focused bool
	still            bool
	loop             *ui.FrameLoop
	targets          []ui.Element
	orb              *shader.Values
	stillOrb         *shader.Values
	shimmer          *shader.Values
}

func newGlow() glow {
	return glow{orb: orbShader.NewValues(), stillOrb: orbShader.NewValues(), shimmer: shimmerShader.NewValues()}
}

// attach wires the glow's frame loop to reactive working and focused
// predicates for the lifetime of the mounted chat view.
func (g *glow) attach(working, focused func() bool) {
	c := ui.Current()
	loop := ui.OnFrame(func(f ui.Frame) bool {
		g.stepAt(f.Now, c.Preferences().ReduceMotion)
		g.repaintAll()
		return g.moving()
	})
	g.loop = loop
	ui.OnCleanup(func() {
		if g.loop == loop {
			g.loop = nil
		}
	})
	ui.Watch(func() [2]bool {
		return [2]bool{working(), focused()}
	}, func(v, _ [2]bool) {
		g.working, g.focused = v[0], v[1]
		g.stepAt(c.Now(), c.Preferences().ReduceMotion)
		g.repaintAll()
		if g.moving() {
			loop.Start()
		} else {
			loop.Stop()
		}
	})
}

func (g *glow) track(el ui.Element) {
	g.targets = append(g.targets, el)
	ui.OnCleanup(func() {
		if i := slices.Index(g.targets, el); i >= 0 {
			g.targets = slices.Delete(g.targets, i, i+1)
		}
	})
}

func (g *glow) repaintAll() {
	for _, el := range g.targets {
		if el.Valid() {
			el.Repaint()
		}
	}
}

func (g *glow) moving() bool {
	if g.still {
		return false
	}
	focusGoal := boolf(g.focused)
	return g.working || g.glow > 0.001 || g.energy > 0.01 || math.Abs(g.focus-focusGoal) > 0.01
}

// stepAt advances the motion to now toward g.working and g.focused.
func (g *glow) stepAt(now time.Time, reduceMotion bool) {
	g.still = reduceMotion
	dt := 0.0
	if !g.last.IsZero() {
		dt = min(max(now.Sub(g.last).Seconds(), 0), 0.25)
	}
	g.last = now
	g.now += dt
	if g.working {
		g.glow = min(1, g.glow+dt/glowIn)
	} else {
		g.glow = max(0, g.glow-dt/glowOut)
	}
	goal, focusGoal := boolf(g.working), boolf(g.focused)
	if g.still {
		g.glow, g.energy, g.focus = goal, goal, focusGoal
		return
	}
	g.energy += (goal - g.energy) * (1 - math.Exp(-dt/liven))
	g.focus += (focusGoal - g.focus) * (1 - math.Exp(-dt/0.12))
	g.phase += dt * (0.4 + 1.8*g.energy)
}

func boolf(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// ease is smoothstep's curve, slow at both ends, for the glow's fades.
func ease(x float64) float64 { return x * x * (3 - 2*x) }

// orbView draws the agent's orb in a box of size DIPs: lively while it works,
// at rest as it was otherwise.
func (g *glow) orbView(size float32, live bool) ui.Element {
	el := ui.Box().Style(style.Width(size), style.Height(size), style.NoShrink(true)).Label("Agent").Draw(func(p *ui.Painter, r ui.Rect) {
		if !widgets.Accelerated(p) {
			s := min(r.W, r.H) / 1.2
			p.Fill(ui.Rect{X: r.X + (r.W-s)/2, Y: r.Y + (r.H-s)/2, W: s, H: s}, style.Palette.Accent, s/2)
			return
		}
		if live {
			orbShader.Draw(p, r, shader.Options{Values: g.orb.Float(orbPhase, float32(g.phase)).Float(orbEnergy, float32(g.energy))})
			return
		}
		orbShader.Draw(p, r, shader.Options{Values: g.stillOrb.Float(orbPhase, 1.3).Float(orbEnergy, 0)})
	})
	if live {
		g.track(el)
	}
	return el
}

// drawRing draws the ring around the message field: faint with the
// focus, bright while the agent works.
func (g *glow) drawRing() func(p *ui.Painter, r ui.Rect) {
	return func(p *ui.Painter, r ui.Rect) {
		strength := 0.15*g.focus + 0.85*ease(g.glow)
		widgets.GlowRing(p, r, float32(strength), float32(g.now), ringPadding, fieldRadius)
	}
}

// shimmerText is a line of text with light sweeping across it while the
// agent works; plain without a GPU, or with less motion asked.
func shimmerText[V ui.StringValue](g *glow, text V, size widgets.TextSize) {
	get := stringReader(text)
	ui.Text(text).Style(widgets.FontSize(size), style.TextColor(style.Transparent)).Label(text).Draw(func(p *ui.Painter, r ui.Rect) {
		txt := ui.Untrack(get)
		pal := widgets.PaletteIn(p)
		px := widgets.FontIn(p.Theme(), size)
		l := p.ShapeText(txt, style.FontSize(px), 0)
		y := r.Y + (r.H-l.Height)/2
		if p.Preferences().ReduceMotion || !widgets.Accelerated(p) {
			p.Text(l, r.X, y, pal.Muted)
			return
		}
		p.RepaintNext()
		shimmerShader.Text(p, r.X, y, txt, px, shader.Options{Values: g.shimmer.
			Float(shimmerTime, widgets.GlowTimeAt(p.Now())).Color(shimmerBase, pal.Muted).Color(shimmerShine, p.Theme().Text)})
	})
}

func stringReader[V ui.StringValue](v V) func() string {
	switch x := any(v).(type) {
	case string:
		return func() string { return x }
	case func() string:
		return x
	case *ui.Signal[string]:
		return x.Get
	case *ui.Memo[string]:
		return x.Get
	case *ui.Async[string]:
		return x.Get
	}
	return func() string { return "" }
}
