package safety

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"dgopher/internal/db"
)

func refusalKind(t *testing.T, err error) ReadRefusalKind {
	t.Helper()
	var r *ReadRefusal
	if !errors.As(err, &r) {
		t.Fatalf("got %v, want a *ReadRefusal", err)
	}
	return r.Kind
}

func TestCheckReadAllowsPlainSelect(t *testing.T) {
	for _, cfg := range []*db.Config{
		{Name: "prod", Engine: db.Postgres, Env: db.Production},
		{Name: "replica", Engine: db.MySQL, ReadOnly: true},
	} {
		s, err := CheckRead(cfg, "SELECT * FROM t WHERE id = 1")
		if err != nil {
			t.Fatalf("%s: %v", cfg.Name, err)
		}
		if s.SQL != "SELECT * FROM t WHERE id = 1" || !s.analyzed {
			t.Errorf("%s: got %+v", cfg.Name, s)
		}
	}
}

func TestCheckReadRefusesDangerousRead(t *testing.T) {
	// Too many executable-comment versions to read them all: the
	// classifier calls the SELECT dangerous.
	var many strings.Builder
	many.WriteString("SELECT 1")
	for v := range 9 {
		fmt.Fprintf(&many, " /*!%d , %d */", 50000+v, v)
	}
	_, err := CheckRead(&db.Config{Name: "my", Engine: db.MySQL}, many.String())
	if k := refusalKind(t, err); k != DangerousRead {
		t.Fatalf("got %v (%v), want DangerousRead", k, err)
	}
}

func TestCheckReadRefusesReadOnlyDisabler(t *testing.T) {
	cfg := &db.Config{Name: "pg-replica", Engine: db.Postgres, ReadOnly: true}
	_, err := CheckRead(cfg, "SELECT current_setting('transaction_read_only')")
	if k := refusalKind(t, err); k != PolicyBlocks {
		t.Fatalf("got %v (%v), want PolicyBlocks", k, err)
	}
	if want := "pg-replica is read-only: the session's read-only setting cannot be changed."; err.Error() != want {
		t.Errorf("got %q, want %q", err, want)
	}
}

func TestCheckReadRefusesTwoStatements(t *testing.T) {
	_, err := CheckRead(&db.Config{Name: "pg", Engine: db.Postgres}, "SELECT 1; SELECT 2")
	var r *ReadRefusal
	if !errors.As(err, &r) || r.Kind != NotOneStatement || r.Statements != 2 {
		t.Fatalf("got %+v (%v)", r, err)
	}
	// A MySQL executable comment hides the second statement from a plain split.
	_, err = CheckRead(&db.Config{Name: "my", Engine: db.MySQL}, "SELECT 1 /*!; SELECT 2 */")
	if k := refusalKind(t, err); k != NotOneStatement {
		t.Fatalf("executable comment: got %v (%v)", k, err)
	}
}

func TestCheckReadRefusesWrite(t *testing.T) {
	_, err := CheckRead(&db.Config{Name: "pg", Engine: db.Postgres}, "DELETE FROM t WHERE id = 1")
	var r *ReadRefusal
	if !errors.As(err, &r) || r.Kind != NotARead || r.Analysis.Verb != "DELETE" {
		t.Fatalf("got %+v (%v)", r, err)
	}
}
