package safety

import (
	"fmt"
	"strings"
	"testing"

	"dgopher/internal/db"
)

func BenchmarkReviewSQLReadOnly(b *testing.B) {
	shortSQL := "SELECT id, name, email, status, created_at FROM orders WHERE customer_id = 42 AND status = 'paid' ORDER BY created_at DESC LIMIT 100"
	var sb strings.Builder
	sb.WriteString("SELECT id, name FROM orders WHERE id IN (")
	for i := range 2000 {
		if i > 0 {
			sb.WriteString(", ")
		}
		fmt.Fprintf(&sb, "%d", i)
	}
	sb.WriteString(") AND note <> 'escaped \\' quote'")
	largeSQL := sb.String()

	cases := []struct {
		name string
		cfg  db.Config
		sql  string
	}{
		{"Postgres/short", db.Config{Name: "ro", Engine: db.Postgres, Env: db.Production, ReadOnly: true}, shortSQL},
		{"Postgres/large_escaped", db.Config{Name: "ro", Engine: db.Postgres, Env: db.Production, ReadOnly: true}, largeSQL},
		{"MySQL/large_escaped", db.Config{Name: "ro", Engine: db.MySQL, Env: db.Production, ReadOnly: true}, largeSQL},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			stmts := []string{tc.sql}
			for b.Loop() {
				v := ReviewSQL(&tc.cfg, Analyze(&tc.cfg, stmts))
				if v.Blocked != "" {
					b.Fatal(v.Blocked)
				}
			}
		})
	}
}
