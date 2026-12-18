package widgets

import (
	"strconv"
	"strings"

	"dgopher/internal/sqltext"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Tone is the color of a card's icon, by what the card is about.
type Tone uint8

const (
	ToneTable Tone = iota
	ToneColumn
	ToneFunction
	ToneParam
	ToneValue
)

func toneColor(c *ui.Context, tone Tone) style.Color {
	pal := PaletteFor(c)
	switch tone {
	case ToneColumn:
		return pal.Syntax[sqltext.QuotedIdent]
	case ToneFunction:
		return pal.Syntax[sqltext.Keyword]
	case ToneParam:
		return pal.Syntax[sqltext.Param]
	case ToneValue:
		return pal.Syntax[sqltext.Number]
	}
	return style.Palette.Accent
}

// Card is a card being built: its parts go down it in the order called,
// as the header, then facts, a comment, columns and actions.
type Card struct {
	st     *hoverState
	key    string
	build  func(card *Card)
	wide   bool
	pinned bool
	// onClose closes what shows the card, when not HoverCard.
	onClose func()
}

// Pinned reports whether the card is pinned, which keeps it open.
func (k *Card) Pinned() bool { return k.pinned }

// Keep returns what the card's content keeps from frame to frame while
// the card shows, init making it the first time.
func Keep[T any](k *Card, name string, init func() T) *T {
	id := k.key + "\x00" + name
	if v, ok := k.st.extra[id].(*T); ok {
		return v
	}
	v := init()
	k.st.extra[id] = &v
	return &v
}

const cardPadX, cardIndent = 12, 30

// Header names what the card is about: an icon in its tone, the name,
// and where it is, muted, as "· shop.main"; and the button pinning it,
// or closing it once pinned.
func (k *Card) Header(icon *ui.SVG, tone Tone, name, where string) {
	c := ui.Current()
	col := func() style.Color { return toneColor(c, tone) }
	bg := func() style.Color { return TintNotice(toneColor(c, tone)) }
	ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Padding(10, cardPadX, 4, cardPadX)).Children(func() {
		ui.Box().Style(style.Width(20), style.Height(20), style.Radius(RadiusMedium), style.Background(bg), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
			ui.Icon(icon).Style(style.FontSize(IconSmall), style.TextColor(col))
		})
		ui.Text(name).Style(style.FontWeight(600), style.FontSize(func() float32 { return c.Theme().FontSize }), style.SingleLine(true), style.Shrink(1))
		if where != "" {
			ui.Text(where).Style(style.TextColor(MutedColor()), style.SingleLine(true), style.Shrink(1))
		}
		ui.Box().Style(style.Grow(1))
		if k.pinned {
			IconButton(IconX, "Close the card").OnClick(func() {
				k.st.pinned.Set(nil)
				k.st.forget(k.key)
			})
		} else {
			IconButton(IconPin, "Pin the card, to keep it open").OnClick(func() {
				k.pin()
			})
		}
	})
}

// pin keeps the card open where it shows.
func (k *Card) pin() {
	c := ui.Current()
	at := ui.Point{X: 80, Y: 80}
	if sz := c.Size().Peek(); sz.Width > 0 && sz.Height > 0 {
		at = ui.Point{X: sz.Width - cardWidth(k.wide) - 24, Y: 64}
	}
	k.st.pinned.Set(&pinnedCard{
		key:   k.key,
		build: k.build,
		wide:  k.wide,
		at:    at,
		drag:  ui.NewSignal(ui.Point{}),
	})
	k.close()
}

// close closes the card, unless pinned.
func (k *Card) close() {
	c := ui.Current()
	if k.pinned {
		return
	}
	if k.onClose != nil {
		k.onClose()
		return
	}
	k.st.close(c.Now(), true)
}

// Mono adds a line in the monospaced font, as a function's signature.
func (k *Card) Mono(s string) {
	ui.Text(s).Style(style.Font(MonoFont), FontSize(TextBody), style.Padding(2, cardPadX, 8, cardIndent+cardPadX-12)).Selectable()
}

// Meta adds a muted line of facts, joined by dots; empty ones are left
// out.
func (k *Card) Meta(facts ...string) {
	var shown []string
	for _, f := range facts {
		if f != "" {
			shown = append(shown, f)
		}
	}
	if len(shown) == 0 {
		return
	}
	ui.Text(strings.Join(shown, " · ")).Style(style.TextColor(MutedColor()), style.Padding(0, cardPadX, 8, cardIndent+cardPadX-12))
}

// Comment adds what a comment of the database says of the thing.
func (k *Card) Comment(s string) {
	if s = strings.TrimSpace(s); s == "" {
		return
	}
	ui.Text(s).Style(style.Padding(0, cardPadX, 10, cardIndent+cardPadX-12)).Selectable()
}

// Note adds a sentence about the card's state, as why it shows less; a
// tooltip can carry what it leaves out.
func (k *Card) Note(s string) ui.Element {
	return ui.Text(s).Style(style.TextColor(MutedColor()), style.Italic(true), style.Padding(0, cardPadX, 10, cardIndent+cardPadX-12))
}

// CardPill is a short fact shown as a rounded label.
type CardPill struct {
	Text string
	// Mono writes it in the monospaced font, as a type.
	Mono bool
	Tone PillTone
	// Open, when set, makes it a link that runs Open.
	Open func()
}

// PillTone is the color of a pill.
type PillTone uint8

const (
	PillPlain PillTone = iota
	PillKey
	PillLink
)

// Pills adds a row of pills.
func (k *Card) Pills(pills ...CardPill) { k.LabeledPills("", pills...) }

// LabeledPills adds a row of pills after a muted label, as "Joins".
func (k *Card) LabeledPills(label string, pills ...CardPill) {
	ui.Row().Style(style.Wrap(true), style.Gap(5), style.Align(style.Center), style.Padding(0, cardPadX, 10, cardIndent+cardPadX-12)).Children(func() {
		if label != "" {
			ui.Text(label).Style(FontSize(TextMeta), style.TextColor(MutedColor()), style.Margin(0, 3, 0, 0))
		}
		for i, p := range pills {
			p := p
			line := style.Palette.Border
			var ink func() style.Color
			switch p.Tone {
			case PillKey:
				ink = func() style.Color { return style.Palette.Warning }
				line = style.Palette.Warning.Alpha(0.35)
			case PillLink:
				ink = func() style.Color { return style.Palette.Accent }
				line = style.Palette.Accent.Alpha(0.35)
			default:
				ink = MutedColor()
			}
			var el ui.Element
			if p.Open != nil {
				el = ui.ButtonBase().Key(i).Label(p.Text).Style(style.Cursor(style.CursorPointer))
				el.OnClick(p.Open)
			} else {
				el = ui.Box().Key(i)
			}
			el.Style(style.Padding(1, 7), style.Radius(RadiusLarge), style.BorderWidth(1), style.BorderColor(line))
			if p.Mono {
				el.Style(style.Background(TintSubtle(style.Palette.Text)))
				ink = func() style.Color { return style.Palette.Text }
			}
			el.Children(func() {
				txt := ui.Text(p.Text).Style(FontSize(TextMeta), style.TextColor(ink), style.SingleLine(true))
				if p.Mono {
					txt.Style(style.Font(MonoFont))
				}
			})
		}
	})
}

// Section adds a part below a line, which fn builds.
func (k *Card) Section(fn func()) {
	ui.Column().Style(style.Gap(Space(SpaceXS)), style.Padding(Pad(SpaceSM, SpaceMD)), style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0)).Children(fn)
}

// Placeholder adds bars where content is being read, as it will lie,
// so the card does not jump when it comes.
func (k *Card) Placeholder(lines int) {
	k.Section(func() {
		for i := range lines {
			w := float32(220 - 50*(i%3))
			ui.Box().Key(i).Style(style.Height(9), style.Width(w), style.Radius(RadiusSmall), style.Background(TintSubtle(style.Palette.Text)), style.Margin(3, 0))
		}
	})
}

// CardColumn is a column as a card lists it.
type CardColumn struct {
	Name, Type string
	Key        bool
	// Ref is the table a foreign key of the column points at, "" for none.
	Ref string
	// Used marks a column the statement being written uses.
	Used bool
}

// ColumnsOptions are how a card lists columns.
type ColumnsOptions struct {
	// Insert, when set, makes each column a button that runs it.
	Insert func(name string)
}

// cardColumns is how many columns a card lists before "+ N more".
const cardColumns = 12

// filterColumnsFrom is how many columns a card lists before it offers to
// filter them.
const filterColumnsFrom = 30

// orderColumns puts keys first, then foreign keys, then the others, each
// group in the table's order.
func orderColumns(cols []CardColumn) []CardColumn {
	out := make([]CardColumn, 0, len(cols))
	for pass := range 3 {
		for _, col := range cols {
			group := 2
			switch {
			case col.Key:
				group = 0
			case col.Ref != "":
				group = 1
			}
			if group == pass {
				out = append(out, col)
			}
		}
	}
	return out
}

// Columns adds a table's columns, keys and foreign keys first; past
// cardColumns, "+ N more" shows the rest, and a long list can be filtered.
func (k *Card) Columns(cols []CardColumn, o ColumnsOptions) {
	limit := cardColumns
	ordered := orderColumns(cols)
	expanded := *Keep(k, "expanded", func() *ui.Signal[bool] { return ui.NewSignal(false) })
	filter := *Keep(k, "filter", func() *ui.Signal[string] { return ui.NewSignal("") })
	k.Section(func() {
		ui.Show(func() bool { return len(ordered) >= filterColumnsFrom && expanded.Get() }, func() {
			ui.SearchField(filter).Placeholder("Filter columns").Label("Filter columns").Style(FontSize(TextSmall), style.Margin(0, 0, 4, 0))
		})
		ui.Dynamic(func() {
			list := ordered
			exp := expanded.Get()
			if len(ordered) >= filterColumnsFrom && exp {
				if q := strings.ToLower(filter.Get()); q != "" {
					var kept []CardColumn
					for _, col := range ordered {
						if strings.Contains(strings.ToLower(col.Name), q) {
							kept = append(kept, col)
						}
					}
					list = kept
				}
			}
			shown := list
			if !exp && len(list) > limit {
				shown = list[:limit]
			}
			for i, col := range shown {
				col := col
				// A column the card inserts is a button, else a plain row.
				var row ui.Element
				if o.Insert != nil {
					row = ui.ButtonBase().Key(insertKey{i}).Label("Insert "+col.Name).Tooltip("Insert "+col.Name+" at the caret").
						Style(style.Cursor(style.CursorPointer), style.Justify(style.Start), hoverBg())
					row.OnClick(func() {
						o.Insert(col.Name)
					})
				} else {
					row = ui.Row().Key(col.Name)
				}
				row.Style(style.Gap(8), style.Align(style.Center), style.Padding(1, 4), style.Margin(0, -4), style.Radius(RadiusSmall))
				row.Children(func() {
					mark := ui.Box().Style(style.Width(12), style.NoShrink(true), style.Align(style.Center))
					mark.Children(func() {
						switch {
						case col.Key:
							ui.Icon(IconKey).Style(style.FontSize(IconSmall), style.TextColor(style.Palette.Warning))
						case col.Used:
							ui.Box().Style(style.Width(5), style.Height(5), style.Radius(3), style.Background(style.Palette.Accent))
						}
					})
					name := ui.Text(col.Name).Style(style.SingleLine(true), style.Shrink(1))
					if col.Used {
						name.Style(style.FontWeight(600))
					}
					if col.Ref != "" {
						ui.Text("→ "+col.Ref).Style(FontSize(TextSmall), style.TextColor(style.Palette.Accent), style.SingleLine(true), style.Shrink(1))
					}
					ui.Box().Style(style.Grow(1))
					ui.Text(col.Type).Style(style.Font(MonoFont), FontSize(TextSmall), style.TextColor(MutedColor()), style.SingleLine(true), style.NoShrink(true))
				})
			}
			if more := len(list) - len(shown); more > 0 {
				ui.ButtonBase().Key("more").Label("Show every column").Style(style.Cursor(style.CursorPointer)).Children(func() {
					ui.Text("+ "+Count(more, "more column")).Style(FontSize(TextSmall), style.TextColor(MutedColor()))
				}).OnClick(func() {
					expanded.Set(true)
				})
			}
		})
	})
}

// Rows adds labels and values, the labels right-aligned in a column, as
// a record shows; a value Masked shows dots.
func (k *Card) Rows(rows [][2]string) {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	width := float32(0)
	for _, r := range rows {
		w := c.ShapeText(r[0], style.FontSize(FontIn(th, TextSmall)), 0).Width
		width = max(width, w)
	}
	width = min(width+2, 140)
	k.Section(func() {
		for i, r := range rows {
			ui.Row().Key(i).Style(style.Gap(12)).Children(func() {
				ui.Text(r[0]).Style(FontSize(TextSmall), style.TextColor(MutedColor()), style.Width(width), style.TextAlign(style.End), style.SingleLine(true), style.NoShrink(true))
				ui.Text(r[1]).Style(style.Font(MonoFont), FontSize(TextSmall), style.SingleLine(true), style.Shrink(1)).Selectable()
			})
		}
	})
}

// Pages adds "‹ 2 of 3 ›" to step through n pages, as a function's
// overloads, and returns a reactive signal of the page shown, from 0.
func (k *Card) Pages(n int) *ui.Signal[int] {
	page := *Keep(k, "page", func() *ui.Signal[int] { return ui.NewSignal(0) })
	if n < 2 {
		return page
	}
	clamped := func() int { return min(page.Get(), n-1) }
	ui.Row().Style(style.Gap(4), style.Align(style.Center), style.Padding(0, cardPadX, 6, cardIndent+cardPadX-12)).Children(func() {
		OnClick(IconButton(IconPrev, "The one before"), func() string {
			return When(clamped() == 0, "This is the first")
		}, func() {
			if p := min(page.Peek(), n-1); p > 0 {
				page.Set(p - 1)
			}
		})
		ui.Text(func() string {
			return strconv.Itoa(clamped()+1) + " of " + strconv.Itoa(n)
		}).Style(FontSize(TextMeta), style.TextColor(MutedColor()))
		OnClick(IconButton(IconNext, "The next one"), func() string {
			return When(clamped() >= n-1, "This is the last")
		}, func() {
			if p := min(page.Peek(), n-1); p < n-1 {
				page.Set(p + 1)
			}
		})
	})
	return page
}

// Actions adds the card's buttons, in a row below a line.
func (k *Card) Actions(fn func(a *CardActions)) {
	ui.Row().Style(style.Wrap(true), style.Gap(2), style.Padding(PadBarY, PadBarX), style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0)).Children(func() {
		fn(&CardActions{k: k})
	})
}

// CardActions adds a card's buttons.
type CardActions struct {
	k *Card
	n int
}

// Button adds a button with the keys that do the same, "" for none;
// a click closes the card (unless pinned) and runs onClick.
func (a *CardActions) Button(label, keys string, onClick func()) ui.Element {
	return a.button(label, keys, func() {
		a.k.close()
		if onClick != nil {
			onClick()
		}
	})
}

// AnchoredButton is Button for an action on the place the card is of, as
// a range of the text or a row of a grid, which may hold something else
// by the time a pinned card is clicked: a pinned card leaves it out.
func (a *CardActions) AnchoredButton(label string, onClick func()) ui.Element {
	if a.k.pinned {
		return ui.Element{}
	}
	return a.Button(label, "", onClick)
}

// KeepOpen adds a button that changes the card rather than leaving it,
// as one reading more into it: a click keeps the card open.
func (a *CardActions) KeepOpen(label string, onClick func()) ui.Element {
	return a.button(label, "", onClick)
}

func (a *CardActions) button(label, keys string, onClick func()) ui.Element {
	b := a.actionButton(label)
	b.Style(style.Gap(6)).Children(func() {
		ui.Text(label).Style(FontSize(TextSmall))
		if keys != "" {
			Keycap(keys)
		}
	})
	if onClick != nil {
		b.OnClick(onClick)
	}
	return b
}

// actionButton is an action's button, without its content.
func (a *CardActions) actionButton(label string) ui.Element {
	a.n++
	return ui.ButtonBase().Key(actionKey{a.n}).Label(label).Style(style.Padding(4, 8), style.Radius(RadiusMedium), style.Cursor(style.CursorPointer), hoverBg())
}

// Copy adds a button copying text, which says "Copied" for a moment.
func (a *CardActions) Copy(label, text string) {
	a.CopyFunc(label, func() string { return text })
}

// CopyFunc is Copy for text made only as it is copied, as a long value
// indented.
func (a *CardActions) CopyFunc(label string, text func() string) {
	c := ui.Current()
	copied := ui.NewSignal(false)
	var cancel func()
	stop := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	ui.OnCleanup(stop)
	b := a.actionButton(label)
	b.Style(style.Gap(5)).Children(func() {
		ui.Show(copied, func() {
			ui.Icon(IconCheck).Style(style.FontSize(IconSmall), style.TextColor(style.Palette.Success))
			ui.Text("Copied").Style(FontSize(TextSmall))
		}, func() {
			ui.Text(label).Style(FontSize(TextSmall))
		})
	})
	b.OnClick(func() {
		c.WriteClipboard(text())
		copied.Set(true)
		stop()
		cancel = c.After(copiedFor, func() {
			cancel = nil
			copied.Set(false)
		})
		c.Announce("Copied")
	})
}

// insertKey and actionKey key a card's column and action buttons.
type insertKey struct{ i int }

type actionKey struct{ i int }
