package app

import (
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// MariaDB's roles have no host, so its New Role form asks none; its users
// and MySQL's roles still have one.
func TestNewRoleHost(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		engine db.Engine
		kind   accountFormKind
		host   bool
	}{
		{db.MariaDB, formNewRole, false},
		{db.MariaDB, formNewUser, true},
		{db.MySQL, formNewRole, true},
	} {
		a := newTestApp(t)
		cn := addConn(a, db.Config{ID: "u", Name: "u", Engine: c.engine, Host: "h"})
		ut := &usersTab{a: a, conn: cn, sel: ui.NewSignal(-1), form: ui.NewSignal[*accountForm](nil)}
		tt := testutil.NewTester(t, func() {
			ui.DynamicOn(ut.form.Get, func(f *accountForm) {
				if f != nil {
					ut.formView(f)
				}
			})
		}, 1000, 800)
		ut.openForm(c.kind)
		tt.Frame()
		if tt.HasText("Host") != c.host {
			t.Errorf("%s form %v: Host shown %v: %q", c.engine, c.kind, !c.host, tt.Texts())
		}
	}
}

// Users are made, granted, taken back from and dropped from their tab;
// a password shows nowhere: not in the confirmation, the audit log or a
// file.
func TestUsersTab(t *testing.T) {
	testutil.Integration(t)
	testutil.SeedPostgres(t)
	a := newTestApp(t)
	cn := addConn(a, testutil.PGConfig())
	tt := testutil.NewTester(t, a.viewMain, 1300, 800)
	const secret = "Tr0ub4dor&3-it"
	cleanup := func() {
		cn.DB().SQL.Exec(`REASSIGN OWNED BY dgopher_it_grace TO CURRENT_USER; DROP OWNED BY dgopher_it_grace`)
		cn.DB().SQL.Exec(`DROP ROLE IF EXISTS dgopher_it_grace`)
	}
	a.openUsers(cn)
	testutil.WaitFor(t, tt, "the users", func() bool {
		ut, ok := a.ActiveTab().(*usersTab)
		return ok && !ut.loading.Peek() && len(ut.accounts) > 0
	})
	cleanup()
	defer cleanup()
	ut := a.ActiveTab().(*usersTab)
	agree := func(what string) {
		t.Helper()
		testutil.WaitFor(t, tt, what+" confirmation", func() bool { return a.confirm.Peek() != nil })
		if strings.Contains(a.confirm.Peek().Preview, secret) {
			t.Fatalf("the confirmation shows the password: %s", a.confirm.Peek().Preview)
		}
		a.confirm.Peek().OnConfirm()
		a.confirm.Clear()
	}
	ut.openForm(formNewUser)
	f := ut.form.Peek()
	f.name.Set("dgopher_it_grace")
	f.password.Set(secret)
	f.repeated.Set(secret)
	ut.submit(f)
	agree("create")
	testutil.WaitFor(t, tt, "the new user", func() bool {
		return !ut.loading.Peek() && ut.sel.Peek() >= 0 && ut.accounts[ut.sel.Peek()].Name == "dgopher_it_grace"
	})

	ut.openForm(formGrant)
	f = ut.form.Peek()
	f.schema.Set("shop")
	f.table.Set("orders")
	ut.submit(f)
	agree("grant")
	testutil.WaitFor(t, tt, "the privilege", func() bool { return tt.HasText("SELECT on table shop.orders") })
	if err := tt.Click("Revoke SELECT on table shop.orders"); err != nil {
		t.Fatal(err)
	}
	agree("revoke")
	testutil.WaitFor(t, tt, "the revoke", func() bool { return !ut.loading.Peek() && !tt.HasText("SELECT on table shop.orders") })
	if err := tt.Click("Drop…"); err != nil {
		t.Fatal(err)
	}
	agree("drop")
	testutil.WaitFor(t, tt, "the drop", func() bool {
		return !ut.loading.Peek() && !slices.ContainsFunc(ut.accounts, func(acc db.Account) bool { return acc.Name == "dgopher_it_grace" })
	})

	events, _ := a.projects[0].Audit.Read(0, true)
	for _, e := range events {
		if strings.Contains(e.Statement, secret) || strings.Contains(e.Detail, secret) {
			t.Fatalf("the audit log holds the password: %+v", e)
		}
	}
	files, _ := filepath.Glob(filepath.Join(a.projects[0].Queries, "*.sql"))
	if len(files) != 0 {
		t.Fatalf("query files made: %v", files)
	}
}
