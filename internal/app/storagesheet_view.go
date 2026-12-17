package app

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"

	"dgopher/internal/cloudstorage"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// storageSheetNarrow is the window width under which the sheet's fields
// stack in one column.
const storageSheetNarrow = 600

// view mounts the credential sheet: a band of its
// environment's color, its fields, the result strip and the footer.
func (s *storageSheet) view(a *App) *ui.Signal[bool] {
	c := ui.Current()
	size := c.Size()
	narrowFn := func() bool { return size.Get().Width < storageSheetNarrow }
	title := "New Storage Credential"
	if s.id != "" {
		title = "Edit Storage Credential"
	}
	widgets.Dialog(s.open, widgets.DialogMedium, func(panel ui.Element) {
		panel.Role(ui.RoleDialog).Label(title)
		ui.Shortcut(testKey.Mods, testKey.Key, func() {
			a.testStorageSheet(s)
		})
		ui.Box().Style(style.Width(style.Fill), style.Height(3), style.NoShrink(true), style.Background(func() style.Color {
			_ = s.verSig().Get()
			return widgets.EnvironmentColor(s.credential().Env)
		}))
		ui.ScrollView().Style(style.Grow(1), style.Shrink(1)).Children(func() {
			widgets.DialogBody(func() {
				widgets.DialogTitle(title)
				s.storageFields(narrowFn)
				type shapeKey struct {
					kind   cloudstorage.Kind
					s3     int
					azure  int
					narrow bool
				}
				shape := func() shapeKey {
					_ = s.verSig().Get()
					return shapeKey{
						kind:   kindByLabel(s.kind),
						s3:     s.s3,
						azure:  s.azure,
						narrow: narrowFn(),
					}
				}
				ui.DynamicOn(shape, func(k shapeKey) {
					cred := s.credential()
					a.storageService(s, cred, k.narrow)
					a.storageSignIn(s, cred, k.narrow)
				})
			})
		})
		a.storageStrip(s)
		a.storageFooter(s)
	})
	s.dismiss.Keep(s.open, s.inputs, func() bool { return s.test != nil && s.test.state == testRunning })
	return s.open
}

// inputs are what the user entered in the sheet, which Escape or a click
// outside does not drop unasked.
func (s *storageSheet) inputs() any {
	return struct {
		cred   cloudstorage.Credential
		raw    cloudstorage.Credential
		kind   string
		s3     int
		azure  int
		host   int
		https  bool
		prof   string
		env    int
		secret string
	}{s.credential(), s.cred, s.kind, s.s3, s.azure, s.hostStyle, s.https, s.profile, s.shared.env, s.secret}
}

func (s *storageSheet) onClose(*App) {
	if s.test != nil && s.test.state == testRunning {
		s.test.stop()
	}
}

// cells lays cells out side by side, or one under another when narrow.
func cells(narrow bool, cs ...gridCell) {
	c := ui.Current()
	if !narrow {
		fieldRow(cs...)
		return
	}
	ui.Column().Style(style.Gap(func() float32 { return c.Theme().Space(3) })).Children(func() {
		for _, cell := range cs {
			cell.build()
		}
	})
}

func hintNote(text string) {
	fieldNote(text, "", widgets.MutedColor())
}

// warnNote is a warning under a field, with its mark.
func warnNote(text string) {
	ui.Row().Style(style.Gap(5), style.Align(style.Start)).Children(func() {
		ui.Icon(widgets.IconAlert).Style(style.FontSize(widgets.IconSmall), style.TextColor(style.Palette.Warning), style.Margin(2, 0, 0, 0))
		ui.Text(text).Style(style.FontSize(widgets.TextSmall), style.TextColor(style.Palette.Warning), style.Grow(1), style.Shrink(1)).Selectable()
	})
}

// optional is the muted word after an optional field's label.
func optional() func() {
	return func() {
		ui.Text("optional").Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
	}
}

// storageFields are the fields every kind has: Name, Kind, Scope and
// Environment.
func (s *storageSheet) storageFields(narrowFn func() bool) {
	scopeHolder := func() string {
		_ = s.verSig().Get()
		for _, k := range storageKinds {
			if k.label == s.kind {
				return k.scope
			}
		}
		return storageKinds[0].scope
	}
	ui.DynamicOn(narrowFn, func(narrow bool) {
		cells(narrow,
			span(6, func() {
				ui.Field("Name", func() {
					ui.TextInput(bindValue(&s.bind, &s.cred.Name, nil)).Placeholder("prod-lake").Label("Name").AutoFocus()
				})
			}),
			span(6, func() {
				ui.Field("Kind", func() {
					ui.Select(bindValue(&s.bind, &s.kind, func() {
						s.test = nil
					}), kindLabels()).Label("Kind")
				})
			}))
	})
	ui.Column().Style(style.Gap(4)).Children(func() {
		ui.Field("Scope", func() {
			ui.TextInput(bindValue(&s.bind, &s.cred.Scope, nil)).Placeholder(scopeHolder).Style(style.Font(widgets.MonoFont)).Label("Scope")
		})
		hintNote("Signs URLs under this bucket or prefix. Where two scopes match, the longer one signs.")
		ui.Dynamic(func() {
			_ = s.verSig().Get()
			if names := cloudstorage.Overlaps(s.others(), s.credential()); len(names) > 0 {
				warnNote("Overlaps " + strings.Join(names, ", ") + ": the longer scope signs.")
			}
		})
	})
	ui.Column().Style(style.Gap(4)).Children(func() {
		ui.Field("Environment", func() { environmentChoice(s.shared, false, "") })
		ui.Show(func() bool {
			_ = s.verSig().Get()
			return s.credential().Env == db.Production
		}, func() {
			hintNote("Writes under this scope ask you to type the name first")
		})
	})
}

// storageService are the fields of where the kind's service is, before
// the sign-in: an S3-compatible server's endpoint, an account.
func (a *App) storageService(s *storageSheet, cred cloudstorage.Credential, narrow bool) {
	switch cred.Kind {
	case cloudstorage.S3Compatible:
		cells(narrow,
			span(7, func() {
				ui.Field("Endpoint", func() {
					ui.TextInput(bindValue(&s.bind, &s.cred.Endpoint, nil)).Placeholder("minio.lab.internal:9000").Style(style.Font(widgets.MonoFont)).Label("Endpoint")
				})
			}),
			span(5, func() {
				ui.Field("URL style", func() {
					ui.Segmented(bindValue(&s.bind, &s.hostStyle, nil), "Path", "Host").Label("URL style")
				})
			}))
		cells(narrow,
			span(7, func() { s.regionField(true) }),
			span(5, func() {
				ui.Field("HTTPS", func() {
					ui.Row().Style(style.Gap(8), style.Align(style.Center), style.MinHeight(30)).Children(func() {
						httpsSig := bindValue(&s.bind, &s.https, nil)
						ui.Switch(httpsSig, "").Label("HTTPS")
						ui.Text(func() string {
							if httpsSig.Get() {
								return "On"
							}
							return "Off"
						}).Style(style.TextColor(widgets.MutedColor()))
					})
				})
			}))
		ui.Dynamic(func() {
			_ = s.verSig().Get()
			if !s.https {
				if w := httpsWarning(s.cred.Endpoint); w != "" {
					warnNote(w)
				}
			}
		})
	case cloudstorage.R2:
		ui.Column().Style(style.Gap(4)).Children(func() {
			ui.Field("Account ID", func() {
				ui.TextInput(bindValue(&s.bind, &s.cred.Account, nil)).Placeholder("Cloudflare account ID").Style(style.Font(widgets.MonoFont)).Label("Account ID")
			})
			ui.Dynamic(func() {
				_ = s.verSig().Get()
				if acc := strings.TrimSpace(s.cred.Account); acc != "" {
					hintNote("Endpoint: " + acc + ".r2.cloudflarestorage.com")
				}
			})
		})
	case cloudstorage.Azure:
		ui.Field("Storage account", func() {
			ui.TextInput(bindValue(&s.bind, &s.cred.Account, nil)).Placeholder("acmefinance").Style(style.Font(widgets.MonoFont)).Label("Storage account")
		})
	}
}

// storageSignIn is the Sign in section, as the kind asks.
func (a *App) storageSignIn(s *storageSheet, cred cloudstorage.Credential, narrow bool) {
	if cred.Kind == cloudstorage.GCS {
		sectionHeading("Sign in · HMAC keys", nil)
		a.keyFields(s, cred, narrow, "Access ID", "Secret")
		hintNote("Make them in Cloud Storage → Settings → Interoperability.")
		return
	}
	sectionHeading("Sign in", nil)
	switch cred.Kind {
	case cloudstorage.S3:
		ui.Column().Style(style.Gap(4)).Children(func() {
			ui.Segmented(bindValue(&s.bind, &s.s3, nil), "AWS chain", "Access keys").Label("Sign in")
			if cred.SignIn == cloudstorage.AWSChain {
				hintNote("Profile, environment, SSO or instance role, in the AWS CLI's order. No key is kept.")
			}
		})
		if cred.SignIn == cloudstorage.AWSChain {
			cells(narrow,
				span(6, func() {
					sheetField("Profile", "", optional(), func() {
						ui.Select(bindValue(&s.bind, &s.profile, nil), s.profiles).Label("Profile")
					})
				}),
				span(6, func() { s.regionField(false) }))
			return
		}
		cells(narrow, span(6, func() { s.regionField(false) }))
		a.keyFields(s, cred, narrow, "Access key ID", "Secret access key")
	case cloudstorage.S3Compatible:
		a.keyFields(s, cred, narrow, "Access key ID", "Secret key")
	case cloudstorage.R2:
		a.keyFields(s, cred, narrow, "Access key ID", "Secret access key")
	case cloudstorage.Azure:
		ui.Column().Style(style.Gap(4)).Children(func() {
			ui.Segmented(bindValue(&s.bind, &s.azure, nil), "Azure CLI", "Managed identity", "Connection string").Label("Sign in")
			switch cred.SignIn {
			case cloudstorage.AzureCLI:
				hintNote("Uses the account you signed in to with az login. No key is kept.")
			case cloudstorage.ManagedIdentity:
				hintNote("Uses this computer's managed identity in Azure. No key is kept.")
			}
		})
		if cred.SignIn == cloudstorage.ConnectionString {
			a.secretField(s, cred, "Connection string", "connection string")
		}
	}
}

// regionField is the Region field; optional on S3-compatible servers.
func (s *storageSheet) regionField(opt bool) {
	var trailing func()
	if opt {
		trailing = optional()
	}
	sheetField("Region", "", trailing, func() {
		ui.TextInput(bindValue(&s.bind, &s.cred.Region, nil)).Placeholder("us-east-1").Label("Region")
	})
}

// keyFields are a key ID and its secret, side by side.
func (a *App) keyFields(s *storageSheet, cred cloudstorage.Credential, narrow bool, idLabel, secretLabel string) {
	cells(narrow,
		span(6, func() {
			ui.Field(idLabel, func() {
				ui.TextInput(bindValue(&s.bind, &s.cred.KeyID, nil)).Style(style.Font(widgets.MonoFont)).Label(idLabel)
			})
		}),
		span(6, func() { a.secretField(s, cred, secretLabel, strings.ToLower(secretLabel)) }))
}

// secretField is the credential's secret, kept in the keychain: empty on
// an edit, it keeps the saved one; its notes say when the keychain has
// none or could not be read.
func (a *App) secretField(s *storageSheet, cred cloudstorage.Credential, label, what string) {
	ui.Column().Style(style.Gap(4)).Children(func() {
		ui.Field(label, func() {
			placeholder := ""
			if s.saved != "" {
				placeholder = "Saved in the keychain"
			}
			a.keychainInput(&s.bind, &s.secret, label, placeholder, "Kept in the system keychain")
		})
		ui.Dynamic(func() {
			_ = s.verSig().Get()
			s.shared.secretFieldNotes(a, "secret", s.secret, what)
			if s.missing && s.secret == "" {
				warnNote("Not in this computer's keychain. Enter it to use " + s.credential().Name + " here.")
			}
		})
	})
}

// strip is the result strip's band, in the tint of col, as the
// connection sheet's.
func strip(col style.Color, fn func()) {
	ui.Row().Style(style.NoShrink(true), style.Padding(10, widgets.DialogPad), style.Gap(8), style.Align(style.Start), style.Background(widgets.TintNotice(col))).Children(fn)
}

// storageStrip is the line over the buttons: why Save or Test refused,
// else how Test goes.
func (a *App) storageStrip(s *storageSheet) {
	icon := func(ic *ui.SVG, col style.Color) {
		ui.Icon(ic).Style(style.TextColor(col), style.FontSize(widgets.IconMedium), style.Margin(2, 0, 0, 0))
	}
	message := func(title, detail, tip string) {
		ui.Column().Style(style.Gap(2), style.Grow(1), style.Shrink(1), style.MinWidth(0)).Children(func() {
			ui.Text(title).Style(style.FontWeight(600))
			if detail != "" {
				d := ui.Text(detail).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor())).Selectable()
				if tip != "" {
					d.Tooltip(tip)
				}
			}
		})
	}
	ui.Dynamic(func() {
		_ = s.verSig().Get()
		if s.err != "" {
			strip(style.Palette.Danger, func() {
				icon(widgets.IconAlert, style.Palette.Danger)
				ui.Text(s.err).Selectable().Style(style.Grow(1), style.Shrink(1))
			})
			return
		}
		x := s.test
		if x == nil {
			return
		}
		switch x.state {
		case testRunning:
			strip(style.Palette.Accent, func() {
				ui.Box().Style(style.Width(widgets.IconMedium), style.Height(widgets.IconMedium), style.Align(style.Center), style.Justify(style.Center)).Children(func() { ui.Spinner().Style(style.FontSize(widgets.TextMeta)) })
				message("Listing "+x.scope+" …", "", "")
				ui.Button("Stop").OnClick(func() {
					a.testStorageSheet(s)
				})
			})
		case testListed:
			strip(style.Palette.Success, func() {
				icon(widgets.IconCheck, style.Palette.Success)
				if len(x.listed.names) == 0 {
					message("Listed "+x.scope+": empty", "", "")
					return
				}
				detail := strings.Join(x.listed.names, " · ")
				if x.listed.more > 0 {
					more := strconv.Itoa(x.listed.more)
					if x.listed.capped {
						more += "+"
					}
					detail += " … and " + more + " more"
				}
				message(fmt.Sprintf("Listed %s in %d ms", x.scope, x.took.Milliseconds()), detail, "")
			})
		case testFailed:
			strip(style.Palette.Danger, func() {
				icon(widgets.IconAlert, style.Palette.Danger)
				message(x.title, cmp.Or(x.hint, widgets.FirstLine(x.raw)), x.raw)
				ui.Button("Copy").Tooltip("Copy the error").OnClick(func() {
					a.WriteClipboard(x.raw)
				})
			})
		case testNeedsExtensions:
			strip(style.Palette.Accent, func() {
				ui.Icon(widgets.IconDownload).Style(style.TextColor(widgets.MutedColor()), style.FontSize(widgets.IconMedium), style.Margin(2, 0, 0, 0))
				names := strings.Join(x.missing, " and ")
				title := "Testing needs DuckDB's " + names + " extension"
				if len(x.missing) > 1 {
					title += "s"
				}
				if size := total(x.missing, ""); size != "" {
					title += " (" + size + ")"
				}
				message(title, "Not built into DGopher. Downloaded once from extensions.duckdb.org.", "")
				ui.Button("Download and Test").OnClick(func() {
					a.downloadAndTest(s)
				})
			})
		}
	})
}

// storageFooter is the sheet's last bar: Test at its left, Cancel and
// Save.
func (a *App) storageFooter(s *storageSheet) {
	testLabel := func() string {
		_ = s.verSig().Get()
		switch {
		case s.test != nil && s.test.state == testRunning:
			return "Stop"
		case s.test != nil:
			return "Test Again"
		}
		return "Test"
	}
	widgets.DialogActions(func() {
		widgets.MorphButton(testLabel).Key("test").Tooltip(func() string {
			return keyHint(testLabel(), testKey)
		}).OnClick(func() {
			a.testStorageSheet(s)
		})
		ui.Spacer()
		ui.Button("Cancel").OnClick(func() {
			s.dismiss.AllowClose()
			s.open.Set(false)
		})
		save := ui.PrimaryButton("Save").Tooltip("Save (" + keymap.First(keymap.ConfirmDialog) + ")")
		save.OnClick(func() {
			a.saveStorageSheet(s)
		})
		// The extension question over the sheet takes its own Ctrl+Enter.
		keymap.OnWhen(keymap.ConfirmDialog, func() bool {
			return a.dialogSlots.extensions.Peek() == nil
		}, func() {
			a.saveStorageSheet(s)
		})
	})
}
