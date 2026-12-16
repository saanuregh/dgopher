package app

import (
	"strings"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
)

// The Warpgate popover points the connection at Warpgate's listener for
// its protocol, with the user Warpgate reads the target from, or, where
// Warpgate has none, at its SSH listener; Undo puts the form back.
func TestWarpgatePopoverWritesSettings(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		engine db.Engine
		check  func(t *testing.T, f *connForm, cfg db.Config)
	}{
		{db.Postgres, func(t *testing.T, f *connForm, cfg db.Config) {
			if cfg.Host != "warpgate.example.com" || cfg.Port != 55432 || cfg.User != "alice#billing-prod" || cfg.TLS != db.TLSVerifyFull ||
				cfg.CancelWith != db.CancelByStatement || cfg.KeepAlive != 60 || cfg.SSH.Enabled {
				t.Errorf("PostgreSQL: %+v", cfg)
			}
		}},
		{db.MySQL, func(t *testing.T, f *connForm, cfg db.Config) {
			if cfg.Port != 33306 || cfg.User != "alice#billing-prod" || cfg.TLS != db.TLSVerifyFull || cfg.CancelWith != db.CancelByRequest {
				t.Errorf("MySQL: %+v", cfg)
			}
		}},
		{db.Valkey, func(t *testing.T, f *connForm, cfg db.Config) {
			if !cfg.SSH.Enabled || cfg.SSH.Host != "warpgate.example.com" || cfg.SSH.Port != 2222 || cfg.SSH.User != "alice:billing-prod" ||
				cfg.Host != "db.example.com" {
				t.Errorf("Valkey: %+v %+v", cfg, cfg.SSH)
			}
		}},
	} {
		t.Run(string(c.engine), func(t *testing.T) {
			_, tt, f := openOnConnectSheet(t, c.engine)
			if err := tt.Click("Warpgate…"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if !f.warpgate.open || !tt.HasText("Write Settings") {
				t.Fatalf("no popover: %q", tt.Texts())
			}
			f.warpgate.host, f.warpgate.user, f.warpgate.target = "warpgate.example.com", "alice", "billing-prod"
			f.sync()
			tt.Frame()
			if c.engine == db.Postgres {
				testutil.Snapshot(t, tt, "connection-sheet-warpgate")
				if !tt.HasText("alice#billing-prod @ warpgate.example.com:55432") || !tt.HasText(warpgateWarning(db.Postgres)) {
					t.Errorf("preview: %q", tt.Texts())
				}
			}
			f.writeWarpgate()
			cfg := f.config()
			c.check(t, f, cfg)
			if err := cfg.Validate(); err != nil && !strings.Contains(err.Error(), "environment") {
				t.Errorf("written settings do not validate: %v", err)
			}
			f.undoWarpgate()
			if cfg := f.config(); cfg.Host != "db.example.com" || cfg.SSH.Enabled || cfg.CancelWith != db.CancelByRequest {
				t.Errorf("undo left %+v", cfg)
			}
		})
	}
}
