package app

import (
	"slices"
	"testing"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
)

// MotherDuck is listed with the hosted services, and its form asks only
// which database and a token: no host, port or network, and a new
// connection is named after the service or its database.
func TestMotherDuckForm(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 900, nil)
	tt.Type("motherduck")
	tt.Frame()
	if rows := engineRows(tt); len(rows) != 1 || rows[0] != "MotherDuck" || f.engine != "MotherDuck" {
		t.Fatalf("the search: rows %q, engine %q", rows, f.engine)
	}
	if engineGroup(db.MotherDuck) != "Hosted" {
		t.Errorf("listed under %q", engineGroup(db.MotherDuck))
	}
	tt.Advance(time.Second)
	tt.Frame()
	texts := tt.Texts()
	sheet := texts[slices.Index(texts, "New MotherDuck Connection"):]
	for _, gone := range []string{"Host", "Port", "Network", "TLS", "SSH tunnel", "User"} {
		if slices.Contains(sheet, gone) {
			t.Errorf("%q is asked: %q", gone, sheet)
		}
	}
	for _, want := range []string{"Database", "Token", "A read-scaling token is read-only on MotherDuck's side too."} {
		if !slices.Contains(sheet, want) {
			t.Errorf("no %q: %q", want, sheet)
		}
	}
	testutil.Snapshot(t, tt, "motherduck-form")

	f.cfg.Host, f.port = "leftover", "5432"
	cfg := f.config()
	if cfg.Host != "" || cfg.Port != 0 || cfg.Name != "MotherDuck" || cfg.Validate() != nil {
		t.Fatalf("config %+v: %v", cfg, cfg.Validate())
	}
	f.cfg.Database = " analytics "
	if cfg := f.config(); cfg.Database != "analytics" || cfg.Name != "analytics" || !remote(&cfg) || destination(cfg) != "MotherDuck · analytics" {
		t.Fatalf("config %+v, destination %q", cfg, destination(cfg))
	}
	// A port left from another engine, out of sight, does not hold Save.
	f.port = "99999"
	if err := f.portsProblem(db.MotherDuck); err != nil {
		t.Errorf("a hidden port refused: %v", err)
	}

	// md:name, as DuckDB names a MotherDuck database, fills the form.
	tt, f = openSheet(t, newTestApp(t), 1200, 900, nil)
	tt.Type("md:analytics")
	tt.Frame()
	if f.engine != "MotherDuck" || f.cfg.Database != "analytics" || f.query != "" {
		t.Fatalf("from md:analytics: engine %q, database %q, box %q", f.engine, f.cfg.Database, f.query)
	}
}
