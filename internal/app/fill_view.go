package app

import (
	"cmp"
	"fmt"
	"math/rand/v2"

	"dgopher/internal/datagen"
	"dgopher/internal/db"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (x *fillDialog) view(a *App) *ui.Signal[bool] {
	widgets.EnvModal(x.open, &x.conn.Config, widgets.DialogWide, func() {
		ui.Column().Style(widgets.FlexFill, style.MaxHeight(widgets.ModalMaxHeight(0)), style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle("Generate Test Data for "+x.obj.Schema+"."+x.obj.Name).Style(style.SingleLine(true), style.NoShrink(true))
			ui.ScrollView().Style(style.Shrink(1), style.MinHeight(0)).Children(func() {
				ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
					ui.Show(x.loading, func() {
						ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
							ui.Text("Reading the table…").Style(style.TextColor(widgets.MutedColor()))
						})
					})
					ui.DynamicOn(x.colsVer.Get, func(uint64) {
						if len(x.cols) == 0 {
							return
						}
						ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceMD)), style.Align(style.Center)).Children(func() {
							ui.Text("Rows to add")
							ui.TextInput(x.count).Style(style.Width(120)).Label("Rows to add").Disabled(x.running).AutoFocus()
							ui.Text("Keys continue from the highest; a column referring to another table takes the values it holds.").
								Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Shrink(1))
						})
						ui.ScrollView().Style(style.MaxHeight(340), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Radius(widgets.RadiusMedium)).Children(func() {
							ui.Column().Style(style.Padding(widgets.Pad(widgets.SpaceXS, 0))).Children(func() {
								for i := range x.cols {
									x.fillColumnRow(&x.cols[i], fillKindLabels)
								}
							})
						})
						x.fillSample()
					})
					ui.DynamicOn(x.err.Get, func(msg string) {
						if msg != "" {
							widgets.FormError(msg).Selectable()
						}
					})
				})
			})
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				ui.Show(x.running, func() {
					ui.Text(func() string { return widgets.HumanCount(x.done.Get()) + " rows written…" }).
						Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
				})
				ui.Spacer()
				widgets.DismissButton(x.running, false, func() {
					if x.cancel != nil {
						x.cancel()
					}
				}, func() { x.open.Set(false) })
				why := func() string {
					x.colsVer.Get()
					return cmp.Or(
						widgets.When(x.running.Get(), "The rows are being added"),
						widgets.When(len(x.cols) == 0, "The table's columns are not read yet"),
					)
				}
				widgets.OnClick(ui.Button("New Sample").Key("sample"), why, func() {
					x.seed.Set(rand.Uint64())
				})
				widgets.OnClick(ui.PrimaryButton("Add Rows").Key("add"), why, func() {
					a.startFill(x)
				})
			})
		})
	})
	x.dismiss.Keep(x.open, x.inputs, x.running.Peek)
	return x.open
}

func (x *fillDialog) onClose(*App) {
	if x.cancel != nil {
		x.cancel()
	}
}

func (fc *fillColumn) kindValue() datagen.Kind {
	lbl := fc.kind.Get()
	for _, k := range datagen.Kinds {
		if k.Label() == lbl {
			return k
		}
	}
	return fc.gen.Kind
}

// fillColumnRow shows a column with its generator and the generator's
// settings.
func (x *fillDialog) fillColumnRow(fc *fillColumn, labels []string) {
	ui.Row().Key("fill-"+fc.col.Name).Style(style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceMD)), style.Gap(widgets.Space(widgets.SpaceMD)), style.Align(style.Center)).Children(func() {
		ui.Column().Style(style.Width(200)).Children(func() {
			ui.Text(fc.col.Name).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody), style.SingleLine(true))
			ui.Text(fc.col.Type).Style(widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()), style.SingleLine(true))
		})
		ui.Select(fc.kind, labels).Style(style.Width(170)).Label(fc.col.Name + " generator").Disabled(x.running)
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Grow(1), style.Shrink(1), style.Align(style.Center)).Children(func() {
			input := func(value *ui.Signal[string], label string, width float32) {
				ui.TextInput(value).Placeholder(label).Label(fc.col.Name + " " + label).Style(style.Width(width)).Disabled(x.running)
			}
			ui.DynamicOn(fc.kindValue, func(kind datagen.Kind) {
				switch {
				case kind == datagen.Sequence:
					input(fc.from, "from", 120)
				case kind.Ranged():
					input(fc.from, "from", 150)
					ui.Text("to").Style(style.TextColor(widgets.MutedColor()))
					input(fc.to, "to", 150)
				case kind == datagen.OneOf:
					ui.TextInput(fc.values).Placeholder("values, by commas").Label(fc.col.Name + " values").Style(style.Grow(1)).Disabled(x.running)
				case kind == datagen.Reference:
					ui.Textf("%s values of %s", widgets.HumanCount(int64(len(fc.gen.Values))), fc.refTo).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
				case kind == datagen.Default:
					ui.Text("Left out: the database fills it.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
				case fc.unique && (kind.Textual() || kind == datagen.UUID):
					ui.Text("Each unique.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
				case fc.unique:
					ui.Text("Values may repeat, which the column refuses.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(style.Palette.Warning))
				}
			})
			ui.DynamicOn(func() string {
				fc.kind.Get()
				fc.from.Get()
				fc.to.Get()
				fc.values.Get()
				fc.nulls.Get()
				g, err := fc.generator()
				if err == nil && g.Kind != datagen.Default {
					_, err = g.Prepare(x.run)
				}
				if err != nil {
					return err.Error()
				}
				return ""
			}, func(errMsg string) {
				if errMsg != "" {
					widgets.FormError(errMsg).Style(style.Shrink(1))
				} else if fc.note != "" {
					ui.Text(fc.note).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(style.Palette.Warning), style.Shrink(1))
				}
			})
		})
		ui.Show(func() bool {
			k := fc.kindValue()
			return fc.col.Nullable && k != datagen.Default && k != datagen.Null
		}, func() {
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceXS)), style.Align(style.Center)).Children(func() {
				ui.TextInput(fc.nulls).Style(style.Width(56)).Label(fc.col.Name + " NULL percent").Disabled(x.running)
				ui.Text("% NULL").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			})
		})
	})
}

// fillSample shows a few rows as the fill would make them.
func (x *fillDialog) fillSample() {
	sampleKey := func() string {
		var b []byte
		b = fmt.Appendf(b, "%d:", x.seed.Get())
		for _, fc := range x.cols {
			b = fmt.Appendf(b, "%s|%s|%s|%s|%s;", fc.kind.Get(), fc.from.Get(), fc.to.Get(), fc.values.Get(), fc.nulls.Get())
		}
		return string(b)
	}
	ui.DynamicOn(sampleKey, func(string) {
		p, err := x.plan()
		if err != nil {
			return
		}
		seed := x.seed.Peek()
		r := rand.New(rand.NewPCG(seed, seed))
		rows := make([][]any, fillPreviewRows)
		for i := range rows {
			rows[i] = make([]any, len(p.values))
			for j, values := range p.values {
				rows[i][j] = values(r, i)
			}
		}
		const cellW = 150
		ui.Text("Sample").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
		ui.ScrollView().Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Radius(widgets.RadiusMedium)).Children(func() {
			ui.Column().Style(style.Padding(widgets.Pad(widgets.SpaceXS, 0))).Children(func() {
				ui.Row().Style(style.Padding(widgets.Pad(widgets.SpaceXXS, widgets.SpaceMD)), style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
					for _, col := range p.cols {
						ui.Text(col.Name).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextMeta), style.FontWeight(style.Bold), style.Width(cellW), style.SingleLine(true))
					}
				})
				for _, row := range rows {
					ui.Row().Style(style.Padding(widgets.Pad(widgets.SpaceXXS, widgets.SpaceMD)), style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
						for j, v := range row {
							text := "NULL"
							if v != nil {
								text = db.Display(db.ValueText(v, p.canonical[j]))
							}
							ui.Text(text).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextMeta), style.Width(cellW), style.SingleLine(true))
						}
					})
				}
			})
		})
	})
}
