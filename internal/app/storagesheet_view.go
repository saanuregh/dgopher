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

	"github.com/egoist/mygo/ui"
)

// storageSheetNarrow is the window width under which the sheet's fields
// stack in one column.
const storageSheetNarrow = 600

// storageSheetView draws the credential sheet: a band of its
// environment's color, its fields, the result strip and the footer.
func (a *App) storageSheetView(c *ui.Context) {
	s := a.storageSheet
	if s == nil {
		return
	}
	winW, _ := c.Size()
	narrow := winW < storageSheetNarrow
	title := "New Storage Credential"
	if s.id != "" {
		title = "Edit Storage Credential"
	}
	cred := s.credential()
	if cred != s.shown {
		s.err, s.shown = "", cred // a refusal is about what was typed then
	}
	widgets.Dialog(c, &s.open, widgets.DialogMedium, func(panel ui.Element) {
		panel.Role(ui.RoleDialog).Label(title)
		if pressed(panel, testKey) {
			a.testStorageSheet(s)
		}
		ui.Box(c).Height(3).Shrink(0).Background(widgets.EnvironmentColor(cred.Env))
		ui.Scroll(c).Grow(1).Shrink(1).Children(func() {
			widgets.DialogBody(c, func() {
				widgets.DialogTitle(c, title)
				a.storageFields(c, s, cred, narrow)
				a.storageService(c, s, cred, narrow)
				a.storageSignIn(c, s, cred, narrow)
			})
		})
		a.storageStrip(c, s)
		a.storageFooter(c, s)
	})
	if !s.open {
		if s.test != nil && s.test.state == testRunning {
			s.test.stop()
		}
		if a.storageSheet == s {
			a.storageSheet = nil
		}
	}
}

// cells lays cells out side by side, or one under another when narrow.
func cells(c *ui.Context, narrow bool, cs ...gridCell) {
	if !narrow {
		fieldRow(c, cs...)
		return
	}
	ui.Column(c).Gap(c.Theme().Space(3)).Children(func() {
		for _, cell := range cs {
			cell.build()
		}
	})
}

func hintNote(c *ui.Context, text string) {
	fieldNote(c, text, "", widgets.PaletteOf(c).Muted)
}

// warnNote is a warning under a field, with its mark.
func warnNote(c *ui.Context, text string) {
	ui.Row(c).Gap(5).AlignItems(ui.Start).Children(func() {
		ui.Icon(c, widgets.IconAlert).FontSize(widgets.IconSmall).TextColor(c.Theme().Warning).Margin(2, 0, 0, 0)
		ui.Text(c, text).FontSize(widgets.TextSmall).TextColor(c.Theme().Warning).Selectable().Grow(1).Shrink(1)
	})
}

// optional is the muted word after an optional field's label.
func optional(c *ui.Context) func() {
	return func() { ui.Text(c, "optional").FontSize(widgets.TextSmall).TextColor(widgets.PaletteOf(c).Muted) }
}

// storageFields are the fields every kind has: Name, Kind, Scope and
// Environment.
func (a *App) storageFields(c *ui.Context, s *storageSheet, cred cloudstorage.Credential, narrow bool) {
	scopeHolder := storageKinds[0].scope
	for _, k := range storageKinds {
		if k.label == s.kind {
			scopeHolder = k.scope
		}
	}
	cells(c, narrow,
		span(6, func() {
			ui.Field(c, "Name", func() {
				ui.TextInput(c, &s.cred.Name).Placeholder("prod-lake").Label("Name").AutoFocus()
			})
		}),
		span(6, func() {
			ui.Field(c, "Kind", func() {
				if ui.Select(c, &s.kind, kindLabels()).Label("Kind").Changed() {
					s.test = nil
				}
			})
		}))
	ui.Column(c).Gap(4).Children(func() {
		ui.Field(c, "Scope", func() {
			ui.TextInput(c, &s.cred.Scope).Placeholder(scopeHolder).Font(widgets.MonoFont).Label("Scope")
		})
		hintNote(c, "Signs URLs under this bucket or prefix. Where two scopes match, the longer one signs.")
		if names := cloudstorage.Overlaps(s.others(), cred); len(names) > 0 {
			warnNote(c, "Overlaps "+strings.Join(names, ", ")+": the longer scope signs.")
		}
	})
	ui.Column(c).Gap(4).Children(func() {
		ui.Field(c, "Environment", func() { environmentChoice(c, s.shared, false, "") })
		if cred.Env == db.Production {
			hintNote(c, "Writes under this scope ask you to type the name first")
		}
	})
}

// storageService are the fields of where the kind's service is, before
// the sign-in: an S3-compatible server's endpoint, an account.
func (a *App) storageService(c *ui.Context, s *storageSheet, cred cloudstorage.Credential, narrow bool) {
	switch cred.Kind {
	case cloudstorage.S3Compatible:
		cells(c, narrow,
			span(7, func() {
				ui.Field(c, "Endpoint", func() {
					ui.TextInput(c, &s.cred.Endpoint).Placeholder("minio.lab.internal:9000").Font(widgets.MonoFont).Label("Endpoint")
				})
			}),
			span(5, func() {
				ui.Field(c, "URL style", func() { ui.Segmented(c, &s.hostStyle, "Path", "Host").Label("URL style") })
			}))
		cells(c, narrow,
			span(7, func() { a.regionField(c, s, true) }),
			span(5, func() {
				ui.Field(c, "HTTPS", func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).MinHeight(30).Children(func() {
						ui.Switch(c, &s.https).Label("HTTPS")
						ui.Text(c, map[bool]string{true: "On", false: "Off"}[s.https]).TextColor(widgets.PaletteOf(c).Muted)
					})
				})
			}))
		if !s.https {
			if w := httpsWarning(s.cred.Endpoint); w != "" {
				warnNote(c, w)
			}
		}
	case cloudstorage.R2:
		ui.Column(c).Gap(4).Children(func() {
			ui.Field(c, "Account ID", func() {
				ui.TextInput(c, &s.cred.Account).Placeholder("Cloudflare account ID").Font(widgets.MonoFont).Label("Account ID")
			})
			if acc := strings.TrimSpace(s.cred.Account); acc != "" {
				hintNote(c, "Endpoint: "+acc+".r2.cloudflarestorage.com")
			}
		})
	case cloudstorage.Azure:
		ui.Field(c, "Storage account", func() {
			ui.TextInput(c, &s.cred.Account).Placeholder("acmefinance").Font(widgets.MonoFont).Label("Storage account")
		})
	}
}

// storageSignIn is the Sign in section, as the kind asks.
func (a *App) storageSignIn(c *ui.Context, s *storageSheet, cred cloudstorage.Credential, narrow bool) {
	if cred.Kind == cloudstorage.GCS {
		sectionHeading(c, "Sign in · HMAC keys", nil)
		a.keyFields(c, s, cred, narrow, "Access ID", "Secret")
		hintNote(c, "Make them in Cloud Storage → Settings → Interoperability.")
		return
	}
	sectionHeading(c, "Sign in", nil)
	switch cred.Kind {
	case cloudstorage.S3:
		ui.Column(c).Gap(4).Children(func() {
			ui.Segmented(c, &s.s3, "AWS chain", "Access keys").Label("Sign in")
			if cred.SignIn == cloudstorage.AWSChain {
				hintNote(c, "Profile, environment, SSO or instance role, in the AWS CLI's order. No key is kept.")
			}
		})
		if cred.SignIn == cloudstorage.AWSChain {
			cells(c, narrow,
				span(6, func() {
					sheetField(c, "Profile", "", optional(c), func() { ui.Select(c, &s.profile, s.profiles).Label("Profile") })
				}),
				span(6, func() { a.regionField(c, s, false) }))
			return
		}
		cells(c, narrow, span(6, func() { a.regionField(c, s, false) }))
		a.keyFields(c, s, cred, narrow, "Access key ID", "Secret access key")
	case cloudstorage.S3Compatible:
		a.keyFields(c, s, cred, narrow, "Access key ID", "Secret key")
	case cloudstorage.R2:
		a.keyFields(c, s, cred, narrow, "Access key ID", "Secret access key")
	case cloudstorage.Azure:
		ui.Column(c).Gap(4).Children(func() {
			ui.Segmented(c, &s.azure, "Azure CLI", "Managed identity", "Connection string").Label("Sign in")
			switch cred.SignIn {
			case cloudstorage.AzureCLI:
				hintNote(c, "Uses the account you signed in to with az login. No key is kept.")
			case cloudstorage.ManagedIdentity:
				hintNote(c, "Uses this computer's managed identity in Azure. No key is kept.")
			}
		})
		if cred.SignIn == cloudstorage.ConnectionString {
			a.secretField(c, s, cred, "Connection string", "connection string")
		}
	}
}

// regionField is the Region field; optional on S3-compatible servers.
func (a *App) regionField(c *ui.Context, s *storageSheet, opt bool) {
	var trailing func()
	if opt {
		trailing = optional(c)
	}
	sheetField(c, "Region", "", trailing, func() {
		ui.TextInput(c, &s.cred.Region).Placeholder("us-east-1").Label("Region")
	})
}

// keyFields are a key ID and its secret, side by side.
func (a *App) keyFields(c *ui.Context, s *storageSheet, cred cloudstorage.Credential, narrow bool, idLabel, secretLabel string) {
	cells(c, narrow,
		span(6, func() {
			ui.Field(c, idLabel, func() {
				ui.TextInput(c, &s.cred.KeyID).Font(widgets.MonoFont).Label(idLabel)
			})
		}),
		span(6, func() { a.secretField(c, s, cred, secretLabel, strings.ToLower(secretLabel)) }))
}

// secretField is the credential's secret, kept in the keychain: empty on
// an edit, it keeps the saved one; its notes say when the keychain has
// none or could not be read.
func (a *App) secretField(c *ui.Context, s *storageSheet, cred cloudstorage.Credential, label, what string) {
	ui.Column(c).Gap(4).Children(func() {
		ui.Field(c, label, func() {
			placeholder := ""
			if s.saved != "" {
				placeholder = "Saved in the keychain"
			}
			a.keychainInput(c, &s.secret, label, placeholder, "Kept in the system keychain")
		})
		a.secretFieldNotes(c, s.shared, "secret", s.secret, what)
		if s.missing && s.secret == "" {
			warnNote(c, "Not in this computer's keychain. Enter it to use "+cred.Name+" here.")
		}
	})
}

// strip is the result strip's band, in the tint of col, as the
// connection sheet's.
func strip(c *ui.Context, col ui.Color, fn func()) {
	ui.Row(c).Shrink(0).Padding(10, widgets.DialogPad).Gap(8).AlignItems(ui.Start).Background(widgets.TintNotice(col)).Children(fn)
}

// storageStrip is the line over the buttons: why Save or Test refused,
// else how Test goes.
func (a *App) storageStrip(c *ui.Context, s *storageSheet) {
	t := c.Theme()
	pal := widgets.PaletteOf(c)
	icon := func(ic *ui.SVG, col ui.Color) {
		ui.Icon(c, ic).TextColor(col).FontSize(widgets.IconMedium).Margin(2, 0, 0, 0)
	}
	if s.err != "" {
		strip(c, t.Danger, func() {
			icon(widgets.IconAlert, t.Danger)
			ui.Text(c, s.err).Selectable().Grow(1).Shrink(1)
		})
		return
	}
	x := s.test
	if x == nil {
		return
	}
	message := func(title, detail, tip string) {
		ui.Column(c).Gap(2).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, title).FontWeight(600)
			if detail != "" {
				d := ui.Text(c, detail).FontSize(widgets.TextSmall).TextColor(pal.Muted).Selectable()
				if tip != "" {
					d.Tooltip(tip)
				}
			}
		})
	}
	switch x.state {
	case testRunning:
		strip(c, t.Accent, func() {
			ui.Box(c).Size(widgets.IconMedium, widgets.IconMedium).Center().Children(func() { ui.Spinner(c).FontSize(widgets.TextMeta) })
			message("Listing "+x.scope+" …", "", "")
			if ui.Button(c, "Stop").Clicked() {
				a.testStorageSheet(s)
			}
		})
	case testListed:
		strip(c, t.Success, func() {
			icon(widgets.IconCheck, t.Success)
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
		strip(c, t.Danger, func() {
			icon(widgets.IconAlert, t.Danger)
			message(x.title, cmp.Or(x.hint, widgets.FirstLine(x.raw)), x.raw)
			if ui.Button(c, "Copy").Tooltip("Copy the error").Clicked() {
				a.WriteClipboard(x.raw)
			}
		})
	case testNeedsExtensions:
		strip(c, t.Accent, func() {
			icon(widgets.IconDownload, pal.Muted)
			names := strings.Join(x.missing, " and ")
			title := "Testing needs DuckDB's " + names + " extension"
			if len(x.missing) > 1 {
				title += "s"
			}
			if size := total(x.missing, ""); size != "" {
				title += " (" + size + ")"
			}
			message(title, "Not built into DGopher. Downloaded once from extensions.duckdb.org.", "")
			if ui.Button(c, "Download and Test").Clicked() {
				a.downloadAndTest(s)
			}
		})
	}
}

// storageFooter is the sheet's last bar: Test at its left, Cancel and
// Save.
func (a *App) storageFooter(c *ui.Context, s *storageSheet) {
	widgets.DialogActions(c, func() {
		label := "Test"
		switch {
		case s.test != nil && s.test.state == testRunning:
			label = "Stop"
		case s.test != nil:
			label = "Test Again"
		}
		b := widgets.MorphButton(c.Key("test"), label).Tooltip(keyHint(label, testKey))
		if b.Clicked() {
			a.testStorageSheet(s)
		}
		ui.Spacer(c)
		if ui.Button(c, "Cancel").Clicked() {
			s.open = false
		}
		save := ui.PrimaryButton(c, "Save").Tooltip("Save (" + keymap.First(keymap.ConfirmDialog) + ")")
		// The extension question over the sheet takes its own Ctrl+Enter.
		if save.Clicked() || a.extensions == nil && widgets.Activated(c, save) {
			a.saveStorageSheet(s)
		}
	})
}
