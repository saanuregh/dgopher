package widgets

import (
	"strconv"
	"strings"

	"dgopher/internal/sqltext"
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

func toneColor(c *ui.Context, tone Tone) ui.Color {
	pal := PaletteOf(c)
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
	return c.Theme().Accent
}

// Card is a card being built: its parts go down it in the order called,
// as the header, then facts, a comment, columns and actions.
type Card struct {
	st     *hoverState
	key    string
	build  func(c *ui.Context, card *Card)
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
func (k *Card) Header(c *ui.Context, icon *ui.SVG, tone Tone, name, where string) {
	t := c.Theme()
	col := toneColor(c, tone)
	ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(10, cardPadX, 4, cardPadX).Children(func() {
		ui.Box(c).Size(20, 20).Radius(RadiusMedium).Background(TintNotice(col)).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
			ui.Icon(c, icon).FontSize(IconSmall).TextColor(col)
		})
		ui.Text(c, name).FontWeight(600).FontSize(t.FontSize).SingleLine().Shrink(1)
		if where != "" {
			ui.Text(c, where).TextColor(PaletteOf(c).Muted).SingleLine().Shrink(1)
		}
		ui.Box(c).Grow(1)
		if k.pinned {
			if IconButton(c, IconX, "Close the card").Clicked() {
				k.st.pinned = nil
				k.st.forget(k.key)
			}
		} else if IconButton(c, IconPin, "Pin the card, to keep it open").Clicked() {
			k.pin(c)
		}
	})
}

// pin keeps the card open where it shows.
func (k *Card) pin(c *ui.Context) {
	at := ui.Point{X: 80, Y: 80}
	if w, h := c.Size(); w > 0 && h > 0 {
		at = ui.Point{X: w - cardWidth(k.wide) - 24, Y: 64}
	}
	k.st.pinned = &pinnedCard{key: k.key, build: k.build, wide: k.wide, at: at}
	k.close(c)
}

// close closes the card, unless pinned.
func (k *Card) close(c *ui.Context) {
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
func (k *Card) Mono(c *ui.Context, s string) {
	ui.Text(c, s).Font(MonoFont).FontSize(TextBody).Padding(2, cardPadX, 8, cardIndent+cardPadX-12).Selectable()
}

// Meta adds a muted line of facts, joined by dots; empty ones are left
// out.
func (k *Card) Meta(c *ui.Context, facts ...string) {
	var shown []string
	for _, f := range facts {
		if f != "" {
			shown = append(shown, f)
		}
	}
	if len(shown) == 0 {
		return
	}
	ui.Text(c, strings.Join(shown, " · ")).TextColor(PaletteOf(c).Muted).Padding(0, cardPadX, 8, cardIndent+cardPadX-12)
}

// Comment adds what a comment of the database says of the thing.
func (k *Card) Comment(c *ui.Context, s string) {
	if s = strings.TrimSpace(s); s == "" {
		return
	}
	ui.Text(c, s).Padding(0, cardPadX, 10, cardIndent+cardPadX-12).Selectable()
}

// Note adds a sentence about the card's state, as why it shows less; a
// tooltip can carry what it leaves out.
func (k *Card) Note(c *ui.Context, s string) ui.Element {
	return ui.Text(c, s).TextColor(PaletteOf(c).Muted).Italic().Padding(0, cardPadX, 10, cardIndent+cardPadX-12)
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
func (k *Card) Pills(c *ui.Context, pills ...CardPill) { k.LabeledPills(c, "", pills...) }

// LabeledPills adds a row of pills after a muted label, as "Joins".
func (k *Card) LabeledPills(c *ui.Context, label string, pills ...CardPill) {
	t := c.Theme()
	pal := PaletteOf(c)
	ui.Row(c).Wrap().Gap(5).AlignItems(ui.Center).Padding(0, cardPadX, 10, cardIndent+cardPadX-12).Children(func() {
		if label != "" {
			ui.Text(c, label).FontSize(TextMeta).TextColor(pal.Muted).Margin(0, 3, 0, 0)
		}
		for i, p := range pills {
			ink, line := pal.Muted, t.Border
			switch p.Tone {
			case PillKey:
				ink, line = t.Warning, t.Warning.Alpha(0.35)
			case PillLink:
				ink, line = t.Accent, t.Accent.Alpha(0.35)
			}
			var el ui.Element
			if p.Open != nil {
				el = ui.ButtonBase(c.Key(i)).Label(p.Text).Cursor(ui.CursorPointer)
				if el.Clicked() {
					p.Open()
				}
			} else {
				el = ui.Box(c.Key(i))
			}
			el.Padding(1, 7).Radius(RadiusLarge).Border(1, line)
			if p.Mono {
				el.Background(t.Text.Alpha(0.05))
				ink = t.Text
			}
			el.Children(func() {
				txt := ui.Text(c, p.Text).FontSize(TextMeta).TextColor(ink).SingleLine()
				if p.Mono {
					txt.Font(MonoFont)
				}
			})
		}
	})
}

// Section adds a part below a line, which fn builds.
func (k *Card) Section(c *ui.Context, fn func()) {
	t := c.Theme()
	ui.Column(c).Gap(3).Padding(8, cardPadX).BorderWidth(1, 0, 0, 0).BorderColor(t.Border).Children(fn)
}

// Placeholder adds bars where content is being read, as it will lie,
// so the card does not jump when it comes.
func (k *Card) Placeholder(c *ui.Context, lines int) {
	k.Section(c, func() {
		for i := range lines {
			w := float32(220 - 50*(i%3))
			ui.Box(c.Key(i)).Height(9).Width(w).Radius(RadiusSmall).Background(c.Theme().Text.Alpha(0.08)).Margin(3, 0)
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
// o.Max, "+ N more" shows the rest, and a long list can be filtered.
func (k *Card) Columns(c *ui.Context, cols []CardColumn, o ColumnsOptions) {
	t := c.Theme()
	pal := PaletteOf(c)
	limit := cardColumns
	cols = orderColumns(cols)
	k.Section(c, func() {
		if len(cols) >= filterColumnsFrom && k.st.expanded[k.key] {
			f := k.st.filters[k.key]
			if f == nil {
				f = new(string)
				k.st.filters[k.key] = f
			}
			ui.SearchField(c, f).Placeholder("Filter columns").FontSize(TextSmall).Margin(0, 0, 4, 0)
			if *f != "" {
				var kept []CardColumn
				for _, col := range cols {
					if strings.Contains(strings.ToLower(col.Name), strings.ToLower(*f)) {
						kept = append(kept, col)
					}
				}
				cols = kept
			}
		}
		shown := cols
		if !k.st.expanded[k.key] && len(cols) > limit {
			shown = cols[:limit]
		}
		for i, col := range shown {
			// A column the card inserts is a button, else a plain row.
			var row ui.Element
			if o.Insert != nil {
				row = ui.ButtonBase(c.Key(insertKey{i})).Label("Insert " + col.Name).Tooltip("Insert " + col.Name + " at the caret").
					Cursor(ui.CursorPointer).Justify(ui.Start)
				if row.Hovered() {
					row.Background(pal.Hover)
				}
				if row.Clicked() {
					o.Insert(col.Name)
				}
			} else {
				row = ui.Row(c.Key(col.Name))
			}
			row.Gap(8).AlignItems(ui.Center).Padding(1, 4).Margin(0, -4).Radius(RadiusSmall)
			row.Children(func() {
				mark := ui.Box(c).Width(12).Shrink(0).AlignItems(ui.Center)
				mark.Children(func() {
					switch {
					case col.Key:
						ui.Icon(c, IconKey).FontSize(IconSmall).TextColor(t.Warning)
					case col.Used:
						ui.Box(c).Size(5, 5).Radius(3).Background(t.Accent)
					}
				})
				name := ui.Text(c, col.Name).SingleLine().Shrink(1)
				if col.Used {
					name.FontWeight(600)
				}
				if col.Ref != "" {
					ui.Text(c, "→ "+col.Ref).FontSize(TextMeta).TextColor(t.Accent).SingleLine().Shrink(1)
				}
				ui.Box(c).Grow(1)
				ui.Text(c, col.Type).Font(MonoFont).FontSize(TextMeta).TextColor(pal.Muted).SingleLine().Shrink(0)
			})
		}
		if more := len(cols) - len(shown); more > 0 {
			if ui.ButtonBase(c.Key("more")).Label("Show every column").Cursor(ui.CursorPointer).Children(func() {
				ui.Text(c, "+ "+Count(more, "more column")).FontSize(TextMeta).TextColor(pal.Muted)
			}).Clicked() {
				k.st.expanded[k.key] = true
			}
		}
	})
}

// Rows adds labels and values, the labels right-aligned in a column, as
// a record shows; a value Masked shows dots.
func (k *Card) Rows(c *ui.Context, rows [][2]string) {
	pal := PaletteOf(c)
	width := float32(0)
	for _, r := range rows {
		w, _ := c.MeasureText(0, ui.Span{Text: r[0], Size: 12})
		width = max(width, w)
	}
	width = min(width+2, 140)
	k.Section(c, func() {
		for i, r := range rows {
			ui.Row(c.Key(i)).Gap(12).Children(func() {
				ui.Text(c, r[0]).FontSize(TextSmall).TextColor(pal.Muted).Width(width).TextAlign(ui.End).SingleLine().Shrink(0)
				ui.Text(c, r[1]).Font(MonoFont).FontSize(TextMeta).SingleLine().Shrink(1).Selectable()
			})
		}
	})
}

// Pages adds "‹ 2 of 3 ›" to step through n pages, as a function's
// overloads, and returns the page shown, from 0.
func (k *Card) Pages(c *ui.Context, n int) int {
	page := min(k.st.pages[k.key], n-1)
	if n < 2 {
		return 0
	}
	pal := PaletteOf(c)
	ui.Row(c).Gap(4).AlignItems(ui.Center).Padding(0, cardPadX, 6, cardIndent+cardPadX-12).Children(func() {
		if Clicked(IconButton(c, IconPrev, "The one before"), When(page == 0, "This is the first")) {
			page--
		}
		ui.Text(c, strconv.Itoa(page+1)+" of "+strconv.Itoa(n)).FontSize(TextMeta).TextColor(pal.Muted)
		if Clicked(IconButton(c, IconNext, "The next one"), When(page == n-1, "This is the last")) {
			page++
		}
	})
	k.st.pages[k.key] = page
	return page
}

// Actions adds the card's buttons, in a row below a line.
func (k *Card) Actions(c *ui.Context, fn func(a *CardActions)) {
	t := c.Theme()
	ui.Row(c).Wrap().Gap(2).Padding(PadBarY, PadBarX).BorderWidth(1, 0, 0, 0).BorderColor(t.Border).Children(func() {
		fn(&CardActions{k: k})
	})
}

// CardActions adds a card's buttons.
type CardActions struct {
	k *Card
	n int
}

// Button adds a button with the keys that do the same, "" for none, and
// reports whether it was clicked; a click closes the card, unless pinned.
func (a *CardActions) Button(c *ui.Context, label, keys string) bool {
	if !a.button(c, label, keys) {
		return false
	}
	a.k.close(c)
	return true
}

// AnchoredButton is Button for an action on the place the card is of, as
// a range of the text or a row of a grid, which may hold something else
// by the time a pinned card is clicked: a pinned card leaves it out.
func (a *CardActions) AnchoredButton(c *ui.Context, label string) bool {
	return !a.k.pinned && a.Button(c, label, "")
}

// KeepOpen adds a button that changes the card rather than leaving it,
// as one reading more into it: a click keeps the card open.
func (a *CardActions) KeepOpen(c *ui.Context, label string) bool { return a.button(c, label, "") }

func (a *CardActions) button(c *ui.Context, label, keys string) bool {
	b := a.actionButton(c, label)
	b.Gap(6).Children(func() {
		ui.Text(c, label).FontSize(TextSmall)
		if keys != "" {
			Keycap(c, keys)
		}
	})
	return b.Clicked()
}

// actionButton is an action's button, without its content.
func (a *CardActions) actionButton(c *ui.Context, label string) ui.Element {
	a.n++
	b := ui.ButtonBase(c.Key(actionKey{a.n})).Label(label).Padding(4, 8).Radius(RadiusMedium).Cursor(ui.CursorPointer)
	if b.Hovered() {
		b.Background(PaletteOf(c).Hover)
	}
	return b
}

// Copy adds a button copying text, which says "Copied" for a moment.
func (a *CardActions) Copy(c *ui.Context, label, text string) {
	a.CopyFunc(c, label, func() string { return text })
}

// CopyFunc is Copy for text made only as it is copied, as a long value
// indented.
func (a *CardActions) CopyFunc(c *ui.Context, label string, text func() string) {
	id := a.k.key + "\x00" + label
	at, ok := a.k.st.copied[id]
	copied := ok && c.Now().Sub(at) < copiedFor
	b := a.actionButton(c, label)
	b.Gap(5).Children(func() {
		if copied {
			ui.Icon(c, IconCheck).FontSize(IconSmall).TextColor(c.Theme().Success)
			ui.Text(c, "Copied").FontSize(TextSmall)
		} else {
			ui.Text(c, label).FontSize(TextSmall)
		}
	})
	if copied {
		c.After(copiedFor - c.Now().Sub(at))
	}
	if b.Clicked() {
		c.WriteClipboard(text())
		a.k.st.copied[id] = c.Now()
		c.Announce("Copied")
	}
}

// insertKey and actionKey key a card's column and action buttons.
type insertKey struct{ i int }

type actionKey struct{ i int }
