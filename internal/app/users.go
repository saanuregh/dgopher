package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// usersTab manages the users and roles of a server, and what they may do.
type usersTab struct {
	a    *App
	conn *connection.Conn

	accounts    []db.Account
	accountsVer *ui.Signal[uint64]
	sel         *ui.Signal[int] // the account chosen, -1 for none
	selName     string
	privs       []db.Privilege
	privsVer    *ui.Signal[uint64]
	loading     *ui.Signal[bool]
	err         *ui.Signal[string]
	// form is the dialog making or changing an account, nil when none.
	form *ui.Signal[*accountForm]
}

// accountForm is a dialog of the Users tab, by what it does.
type accountForm struct {
	open    *ui.Signal[bool]
	kind    accountFormKind
	account db.Account // the account it changes

	name, host         *ui.Signal[string]
	password, repeated *ui.Signal[string]
	createDB, create   *ui.Signal[bool] // a new user may create databases, roles
	privileges         map[string]*ui.Signal[bool]
	schema, table      *ui.Signal[string]
	role               *ui.Signal[string]
	err                *ui.Signal[string]
	dismiss            widgets.DismissGuard
}

// inputs are what the user entered in the form (widgets.DismissGuard): of
// the privileges, those ticked, a box ticked then unticked as never.
func (f *accountForm) inputs() any {
	var granted []string
	for p, on := range f.privileges {
		if on.Peek() {
			granted = append(granted, p)
		}
	}
	slices.Sort(granted)
	return struct {
		name, host, password, repeated, schema, table, role string
		createDB, create                                    bool
		granted                                             []string
	}{f.name.Peek(), f.host.Peek(), f.password.Peek(), f.repeated.Peek(), f.schema.Peek(), f.table.Peek(), f.role.Peek(), f.createDB.Peek(), f.create.Peek(), granted}
}

type accountFormKind int

const (
	formNewUser accountFormKind = iota
	formNewRole
	formPassword
	formGrant
	formJoinRole
)

func newUsersTab(a *App, cn *connection.Conn) *usersTab {
	t := &usersTab{
		a:           a,
		conn:        cn,
		accountsVer: ui.NewSignal[uint64](0),
		sel:         ui.NewSignal(-1),
		privsVer:    ui.NewSignal[uint64](0),
		loading:     ui.NewSignal(false),
		err:         ui.NewSignal(""),
		form:        ui.NewSignal[*accountForm](nil),
	}
	t.refresh()
	return t
}

func (t *usersTab) Title() string                { return t.conn.Config.Name + " · users" }
func (t *usersTab) Connection() *connection.Conn { return t.conn }
func (t *usersTab) Icon() *ui.SVG                { return widgets.IconUsers }
func (t *usersTab) CloseReason() string          { return "" }
func (t *usersTab) Close()                       {}

// usersSupported reports whether the app manages the engine's users.
func usersSupported(e db.Engine) bool {
	r, ok := db.SQL(e)
	return ok && r.ManagesAccounts()
}

// openUsers opens the users of a server, or brings their tab forward.
func (a *App) openUsers(cn *connection.Conn) {
	if !usersSupported(cn.Config.Engine) {
		a.ShowError("No users to manage", cn.Config.Engine.Label()+" has no users DGopher manages.")
		return
	}
	if a.ActivateTab(func(t widgets.Tab) bool { ut, ok := t.(*usersTab); return ok && ut.conn == cn }) {
		return
	}
	a.Connect(cn, func() { a.AddTab(newUsersTab(a, cn)) })
}

// refresh reads the accounts again, and the chosen one's privileges.
func (t *usersTab) refresh() {
	pool := t.conn.DB()
	if pool == nil || t.loading.Peek() {
		return
	}
	t.loading.Set(true)
	host.BackgroundResetOnPanic(t.a, func() { t.loading.Set(false) }, func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		accounts, err := db.ListAccounts(ctx, pool.Dialect, pool.SQL)
		return func() {
			t.loading.Set(false)
			if err != nil {
				t.err.Set(err.Error())
				return
			}
			t.err.Set("")
			t.accounts = accounts
			t.accountsVer.Set(t.accountsVer.Peek() + 1)
			t.sel.Set(slices.IndexFunc(accounts, func(a db.Account) bool { return a.Label() == t.selName }))
			t.loadPrivileges()
		}
	})
}

// loadPrivileges reads what the chosen account may do.
func (t *usersTab) loadPrivileges() {
	t.privs = nil
	t.privsVer.Set(t.privsVer.Peek() + 1)
	sel := t.sel.Peek()
	if sel < 0 || sel >= len(t.accounts) {
		return
	}
	pool, acc := t.conn.DB(), t.accounts[sel]
	t.a.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		privs, err := db.AccountPrivileges(ctx, pool.Dialect, pool.SQL, acc)
		return func() {
			cur := t.sel.Peek()
			if cur < 0 || cur >= len(t.accounts) || t.accounts[cur].Label() != acc.Label() {
				return // another account is chosen now
			}
			if err != nil {
				t.err.Set(err.Error())
				return
			}
			t.privs = privs
			t.privsVer.Set(t.privsVer.Peek() + 1)
		}
	})
}

// apply runs statements changing accounts once the user agrees, always:
// they change who may do what. They run on a session of their own, never
// in an editor, whose file a password would be saved in.
func (t *usersTab) apply(title string, stmts []string) {
	t.a.applyStatements(t.conn, "", title, stmts, "This changes who may do what on "+t.conn.Config.Name+".", func(err error) {
		if err != nil {
			t.a.ShowReport(widgets.ErrorReportOf(title+" failed", err))
		} else {
			t.a.Toast("Done: "+title, "", nil)
		}
		t.refresh()
	})
}

func (t *usersTab) View() {
	ui.Column().Style(s.Grow(1)).Children(func() {
		widgets.Bar("Users", func() {
			widgets.BarTitle(func() {
				ui.Icon(widgets.IconUsers).Style(s.TextColor(widgets.MutedColor()), s.FontSize(widgets.IconMedium))
				ui.Text("Users and roles").Style(s.FontWeight(s.Bold))
				ui.Text(func() string {
					t.accountsVer.Get()
					return fmt.Sprintf("%d", len(t.accounts))
				}).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
			})
			ui.Spacer()
			ui.Button("New User…").OnClick(func() {
				t.openForm(formNewUser)
			})
			ui.Button("New Role…").OnClick(func() {
				t.openForm(formNewRole)
			})
			widgets.ToolButton(widgets.IconRefresh, "Refresh", "Read the users again").OnClick(t.refresh)
		})
		ui.DynamicOn(t.err.Get, func(msg string) {
			if msg != "" {
				ui.Text(msg).Style(s.TextColor(s.Palette.Danger), s.Padding(widgets.Pad(widgets.SpaceMD))).Selectable()
			}
		})
		ui.Row().Style(widgets.FlexFill, s.Align(s.Stretch)).Children(func() {
			ui.ScrollView().Style(s.Width(280), s.NoShrink(true), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 1, 0, 0)).Children(func() {
				ui.DynamicOn(t.accountsVer.Get, func(uint64) {
					ui.Column().Style(s.Padding(widgets.Pad(widgets.SpaceSM)), s.Gap(widgets.Space(widgets.SpaceXXS))).Children(func() {
						for i, acc := range t.accounts {
							t.accountRow(i, acc)
						}
					})
				})
			})
			ui.Column().Style(widgets.FlexFill).Children(func() {
				ui.DynamicOn(func() struct {
					sel int
					ver uint64
				} {
					return struct {
						sel int
						ver uint64
					}{t.sel.Get(), t.accountsVer.Get()}
				}, func(st struct {
					sel int
					ver uint64
				}) {
					if st.sel < 0 || st.sel >= len(t.accounts) {
						ui.Text("Choose a user or a role.").Style(s.TextColor(widgets.MutedColor()), s.Padding(widgets.Pad(widgets.SpaceLG)))
						return
					}
					t.accountView(t.accounts[st.sel])
				})
			})
		})
	})
	ui.DynamicOn(t.form.Get, func(f *accountForm) {
		if f != nil {
			t.formView(f)
		}
	})
}

func (t *usersTab) accountRow(i int, acc db.Account) {
	row := widgets.RowButton(acc.Label(), func() bool { return i == t.sel.Get() }).Key("account-" + acc.Label())
	row.Children(func() {
		icon := widgets.IconUser
		if acc.Role {
			icon = widgets.IconUsers
		}
		ui.Icon(icon).Style(s.FontSize(widgets.IconMedium), s.TextColor(widgets.MutedColor()))
		ui.Text(acc.Label()).Style(s.SingleLine(true), s.Grow(1), s.Shrink(1))
		if acc.Role {
			ui.Text("role").Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()))
		}
	})
	row.OnClick(func() {
		if i != t.sel.Peek() {
			t.selName = acc.Label()
			t.sel.Set(i)
			t.loadPrivileges()
		}
	})
}

// accountView shows an account: what it is, the roles it belongs to, and
// what it may do, each privilege with the means to take it back.
func (t *usersTab) accountView(acc db.Account) {
	d := t.conn.DB().Dialect
	ui.Row().Style(s.Padding(widgets.PadSectionY, widgets.PadSectionX), s.Gap(widgets.Space(widgets.SpaceSM)), s.NoShrink(true), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Text(acc.Label()).Style(widgets.FontSize(widgets.TextTitle), s.FontWeight(s.Bold), s.Grow(1), s.Shrink(1))
		if !acc.Role {
			ui.Button("Change Password…").OnClick(func() {
				t.openForm(formPassword)
			})
		}
		ui.Button("Grant…").OnClick(func() {
			t.openForm(formGrant)
		})
		ui.Button("Add to Role…").OnClick(func() {
			t.openForm(formJoinRole)
		})
		ui.Button("Drop…").OnClick(func() {
			t.apply("Drop "+acc.Label(), db.DropAccountSQL(d, acc))
		})
	})
	ui.ScrollView().Style(s.Grow(1)).Children(func() {
		ui.Column().Style(s.Padding(widgets.Pad(widgets.SpaceMD, widgets.SpaceLG)), s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			if len(acc.Attributes) > 0 {
				ui.Text(strings.Join(acc.Attributes, " · ")).Style(s.TextColor(widgets.MutedColor()))
			}
			if len(acc.MemberOf) > 0 {
				ui.Text("Member of " + strings.Join(acc.MemberOf, ", "))
			}
			ui.Text("Privileges").Style(s.FontWeight(s.Bold))
			if r, ok := db.SQL(t.conn.Config.Engine); ok && r.AccountForm().PrivilegesNote != "" {
				ui.Text(r.AccountForm().PrivilegesNote).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
			}
			ui.DynamicOn(t.privsVer.Get, func(uint64) {
				if len(t.privs) == 0 {
					ui.Text("None.").Style(s.TextColor(widgets.MutedColor()))
					return
				}
				for i, p := range t.privs {
					p := p
					ui.Row().Key(fmt.Sprint("priv-", i)).Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
						ui.Text(p.Text).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), s.Grow(1), s.Shrink(1)).Selectable()
						if p.Revoke != "" {
							ui.Button("Revoke").Label("Revoke " + p.Text).OnClick(func() {
								t.apply("Revoke from "+acc.Label(), []string{p.Revoke})
							})
						}
					})
				}
			})
		})
	})
}

func (t *usersTab) openForm(kind accountFormKind) {
	f := &accountForm{
		open:       ui.NewSignal(true),
		kind:       kind,
		name:       ui.NewSignal(""),
		host:       ui.NewSignal("%"),
		password:   ui.NewSignal(""),
		repeated:   ui.NewSignal(""),
		createDB:   ui.NewSignal(false),
		create:     ui.NewSignal(false),
		privileges: map[string]*ui.Signal[bool]{"SELECT": ui.NewSignal(true)},
		schema:     ui.NewSignal(t.conn.DefaultSchema),
		table:      ui.NewSignal(""),
		role:       ui.NewSignal(""),
		err:        ui.NewSignal(""),
	}
	if sel := t.sel.Peek(); sel >= 0 && sel < len(t.accounts) {
		f.account = t.accounts[sel]
	}
	if kind == formJoinRole {
		for _, acc := range t.accounts {
			if acc.Role && acc.Label() != f.account.Label() {
				f.role.Set(acc.Label())
				break
			}
		}
	}
	t.form.Set(f)
}

// formView shows the form open: what it asks depends on what it does.
func (t *usersTab) formView(f *accountForm) {
	e := t.conn.Config.Engine
	fields := db.AccountFormFields{GrantTargetLabel: "Database"}
	var privileges []string
	if r, ok := db.SQL(e); ok {
		fields, privileges = r.AccountForm(), r.Privileges()
	}
	titles := map[accountFormKind]string{formNewUser: "New User", formNewRole: "New Role",
		formPassword: "Change the Password of " + f.account.Label(), formGrant: "Grant to " + f.account.Label(),
		formJoinRole: "Add " + f.account.Label() + " to a Role"}
	widgets.EnvModal(f.open, host.ConnConfig(t.a, t.conn), widgets.DialogMedium, func() {
		ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle(titles[f.kind])
			ui.Form(func() {
				switch f.kind {
				case formNewUser, formNewRole:
					ui.Field("Name", func() {
						ui.TextInput(f.name).AutoFocus()
					})
					if fields.Host && (f.kind == formNewUser || !fields.RoleWithoutHost) {
						ui.Field("Host", func() {
							ui.TextInput(f.host)
						}).Description("Where it may connect from: % for anywhere.")
					}
					if f.kind == formNewUser {
						t.passwordFields(f)
						if fields.CreateOptions {
							ui.Field("", func() {
								ui.Checkbox(f.createDB, "May create databases")
							})
							ui.Field("", func() {
								ui.Checkbox(f.create, "May create roles")
							})
						}
					}
				case formPassword:
					t.passwordFields(f)
				case formGrant:
					ui.Field("Privileges", func() {
						ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceMD)), s.Wrap(true)).Children(func() {
							for _, p := range privileges {
								sig := f.privileges[p]
								if sig == nil {
									sig = ui.NewSignal(false)
									f.privileges[p] = sig
								}
								ui.Checkbox(sig, p)
							}
						})
					})
					ui.Field(fields.GrantTargetLabel, func() {
						ui.TextInput(f.schema).Style(s.Font(widgets.MonoFont))
					})
					ui.Field("Table", func() {
						ui.TextInput(f.table).Placeholder("every table").Style(s.Font(widgets.MonoFont))
					})
				case formJoinRole:
					var roles []string
					for _, acc := range t.accounts {
						if acc.Role && acc.Label() != f.account.Label() {
							roles = append(roles, acc.Label())
						}
					}
					if len(roles) == 0 {
						ui.Text("There is no role yet: make one with New Role.")
						break
					}
					ui.Field("Role", func() {
						ui.Select(f.role, roles).Label("Role")
					})
				}
			})
			ui.DynamicOn(f.err.Get, func(msg string) {
				if msg != "" {
					widgets.FormError(msg)
				}
			})
			widgets.DialogFooter(f.open, "Continue", func() { t.submit(f) })
		})
	})
	f.dismiss.Keep(f.open, f.inputs, nil)
	ui.Watch(f.open.Get, func(open, _ bool) {
		if !open && !f.open.Peek() && t.form.Peek() == f {
			t.form.Set(nil)
		}
	})
}

func (t *usersTab) passwordFields(f *accountForm) {
	ui.Field("Password", func() {
		ui.TextInput(f.password).Password(true)
	})
	ui.Field("Again", func() {
		ui.TextInput(f.repeated).Password(true)
	})
}

// submit turns the form into statements, which apply confirms and runs.
func (t *usersTab) submit(f *accountForm) {
	d := t.conn.DB().Dialect
	r, isSQL := db.SQL(d.Engine())
	f.err.Set("")
	if (f.kind == formNewUser || f.kind == formPassword) && f.password.Peek() != f.repeated.Peek() {
		f.err.Set("The passwords differ.")
		return
	}
	var title string
	var stmts []string
	var err error
	switch f.kind {
	case formNewUser, formNewRole:
		name := strings.TrimSpace(f.name.Peek())
		if name == "" {
			f.err.Set("Name it.")
			return
		}
		acc := db.Account{Name: name, Role: f.kind == formNewRole}
		if isSQL {
			if form := r.AccountForm(); form.Host && (f.kind == formNewUser || !form.RoleWithoutHost) {
				acc.Host = strings.TrimSpace(f.host.Peek())
			}
		}
		var stmt string
		stmt, err = db.CreateAccountSQL(d, db.NewAccount{Account: acc, Password: f.password.Peek(), CreateDB: f.createDB.Peek(), CreateRole: f.create.Peek()})
		title, stmts = "Create "+acc.Label(), []string{stmt}
		t.selName = acc.Label()
	case formPassword:
		var stmt string
		stmt, err = db.PasswordSQL(d, f.account, f.password.Peek())
		title, stmts = "Change the password of "+f.account.Label(), []string{stmt}
	case formGrant:
		var privs []string
		var offered []string
		if isSQL {
			offered = r.Privileges()
		}
		for _, p := range offered {
			if sig := f.privileges[p]; sig != nil && sig.Peek() {
				privs = append(privs, p)
			}
		}
		stmts, err = db.GrantSQL(d, privs, strings.TrimSpace(f.schema.Peek()), strings.TrimSpace(f.table.Peek()), f.account)
		title = "Grant to " + f.account.Label()
	case formJoinRole:
		role := f.role.Peek()
		i := slices.IndexFunc(t.accounts, func(a db.Account) bool { return a.Label() == role })
		if i < 0 {
			f.err.Set("Choose the role.")
			return
		}
		title, stmts = "Add "+f.account.Label()+" to "+role, []string{db.GrantRoleSQL(d, t.accounts[i], f.account)}
	}
	if err != nil {
		f.err.Set(err.Error())
		return
	}
	f.dismiss.AllowClose()
	f.open.Set(false)
	t.apply(title, stmts)
}

// applyStatements runs statements the app wrote, as a rename or a grant,
// one after the other, as host.ApplyChange runs a change.
func (a *App) applyStatements(cn *connection.Conn, database, title string, stmts []string, always string, done func(error)) {
	host.ApplyChange(a, cn, database, title, db.StatementsChange(stmts), always, nil, done)
}
