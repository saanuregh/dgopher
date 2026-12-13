package sqltext

import "testing"

func TestDisablesReadOnlyInClassify(t *testing.T) {
	t.Parallel()
	cases := []struct {
		sql  string
		d    Dialect
		want bool
	}{
		{"SELECT 1", Postgres, false},
		{"SELECT 'read' || 'write'", Postgres, false},
		{"SET default_transaction_read_only = off", Postgres, true},
		{"SET TRANSACTION READ WRITE", Postgres, true},
		{"SELECT set_config('default_transaction_read_only', 'off', false)", Postgres, true},
		{"SET access_mode = 'READ_WRITE'", Postgres, true},
		{`SET "access_mode" = 'read_write'`, Postgres, true},
		{"PRAGMA query_only = 0", SQLite, true},
		{"SET readonly = 0", ClickHouse, true},
		{`SELECT U&'\0072' UESCAPE '#'`, Postgres, true},
		{"SELECT /* comment */ 'café' FROM t", Postgres, false},
		// Non-ASCII identifier containing a read-only keyword still matches.
		{`SET "café_read_only" = off`, Postgres, true},
		// MySQL quoting variant hides READ WRITE behind backslash escape.
		{`SELECT 'a\' ; SET SESSION TRANSACTION READ WRITE -- '`, MySQL, true},
	}
	for _, tc := range cases {
		if got := ClassifyExecutable(tc.sql, tc.d).DisablesReadOnly; got != tc.want {
			t.Errorf("ClassifyExecutable(%q, %v).DisablesReadOnly = %v, want %v", tc.sql, tc.d, got, tc.want)
		}
	}
}

func TestUnquoteTextLeadingDoubledQuotes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in, want string
	}{
		{"''", ""},
		{"''''", "'"},
		{"'''a'", "'a"},
		{"'''''a'", "''a"},
		{"'''''''a'", "'''a"},
		{`""""`, `"`},
	} {
		if got := DecodeQuoted(tc.in, Postgres); got != tc.want {
			t.Errorf("DecodeQuoted(%s) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
