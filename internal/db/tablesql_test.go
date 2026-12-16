package db

import (
	"strings"
	"testing"
)

func TestGenerateSQL(t *testing.T) {
	cols := []ColumnInfo{{Name: "id"}, {Name: "name"}, {Name: "note"}}
	rows := [][]any{{int64(1), "O'Hara", nil}, {int64(2), "b", "x"}}
	g := TableStatements{Dialect: DialectOf(Postgres), Engine: Postgres, Schema: "s", Table: "t", Key: []string{"id"}}
	cases := map[string]string{
		"select": `SELECT * FROM "s"."t" WHERE "id" IN (1, 2);`,
		"insert": "INSERT INTO \"s\".\"t\" (\"id\", \"name\", \"note\") VALUES (1, 'O''Hara', NULL);\nINSERT INTO \"s\".\"t\" (\"id\", \"name\", \"note\") VALUES (2, 'b', 'x');",
		"update": "UPDATE \"s\".\"t\" SET \"name\" = 'O''Hara', \"note\" = NULL WHERE \"id\" = 1;\nUPDATE \"s\".\"t\" SET \"name\" = 'b', \"note\" = 'x' WHERE \"id\" = 2;",
		"delete": "DELETE FROM \"s\".\"t\" WHERE \"id\" = 1;\nDELETE FROM \"s\".\"t\" WHERE \"id\" = 2;",
	}
	for kind, want := range cases {
		if got := g.Rows(kind, cols, rows); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", kind, got, want)
		}
	}
	// Without a key, every column matches, and a comment says so.
	g.Key = nil
	got := g.Rows("delete", cols, rows[:1])
	if got != "-- No unique key: the row is matched on every column.\nDELETE FROM \"s\".\"t\" WHERE \"id\" = 1 AND \"name\" = 'O''Hara' AND \"note\" IS NULL;" {
		t.Errorf("no key: %s", got)
	}
}

func TestTableStatementsRowsMissingKeyAndNull(t *testing.T) {
	cols := []ColumnInfo{{Name: "id"}, {Name: "name"}}
	base := TableStatements{Dialect: DialectOf(Postgres), Engine: Postgres, Schema: "s", Table: "t"}

	// Key column missing from cols must not panic or emit empty WHERE ().
	missing := base
	missing.Key = []string{"absent"}
	if got, want := missing.Rows("select", cols, [][]any{{int64(1), "a"}}),
		noKeyNote+`SELECT * FROM "s"."t" WHERE ("id" = 1 AND "name" = 'a');`; got != want {
		t.Errorf("missing key select:\n%s\nwant\n%s", got, want)
	}
	if got, want := missing.Rows("delete", cols, [][]any{{int64(1), "a"}}),
		noKeyNote+`DELETE FROM "s"."t" WHERE "id" = 1 AND "name" = 'a';`; got != want {
		t.Errorf("missing key delete:\n%s\nwant\n%s", got, want)
	}

	// Composite key with one column missing also falls back to every column.
	partial := base
	partial.Key = []string{"id", "absent"}
	if got, want := partial.Rows("select", cols, [][]any{{int64(1), "a"}}),
		noKeyNote+`SELECT * FROM "s"."t" WHERE ("id" = 1 AND "name" = 'a');`; got != want {
		t.Errorf("partial composite key select:\n%s\nwant\n%s", got, want)
	}

	// Nullable single UNIQUE key must use IS NULL instead of IN (NULL).
	keyed := base
	keyed.Key = []string{"id"}
	if got, want := keyed.Rows("select", cols, [][]any{{nil, "a"}}),
		`SELECT * FROM "s"."t" WHERE "id" IS NULL;`; got != want {
		t.Errorf("all-null select:\n%s\nwant\n%s", got, want)
	}
	if got, want := keyed.Rows("select", cols, [][]any{{int64(1), "a"}, {nil, "b"}, {int64(2), "c"}}),
		`SELECT * FROM "s"."t" WHERE "id" IN (1, 2) OR "id" IS NULL;`; got != want {
		t.Errorf("mixed null select:\n%s\nwant\n%s", got, want)
	}
}

func TestGenerateTableTemplates(t *testing.T) {
	cols := []ColumnInfo{{Name: "id"}, {Name: "name"}}
	fks := []ForeignKey{{Columns: []string{"owner_id"}, RefSchema: "s", RefTable: "owners", RefColumns: []string{"id"}}}
	cases := []struct {
		engine Engine
		kind   string
		want   string
	}{
		{Postgres, "select", "SELECT \"id\", \"name\"\nFROM \"s\".\"t\";"},
		{Postgres, "insert", "INSERT INTO \"s\".\"t\" (\"id\", \"name\")\nVALUES (:id, :name);"},
		{Postgres, "update", "UPDATE \"s\".\"t\"\nSET \"name\" = :name\nWHERE \"id\" = :id;"},
		{Postgres, "delete", "DELETE FROM \"s\".\"t\"\nWHERE \"id\" = :id;"},
		{Postgres, "upsert", "INSERT INTO \"s\".\"t\" (\"id\", \"name\")\nVALUES (:id, :name)\nON CONFLICT (\"id\") DO UPDATE SET \"name\" = EXCLUDED.\"name\";"},
		{MySQL, "upsert", "INSERT INTO `s`.`t` (`id`, `name`)\nVALUES (:id, :name)\nON DUPLICATE KEY UPDATE `name` = VALUES(`name`);"},
		{Postgres, "join", "SELECT *\nFROM \"s\".\"t\" t\nJOIN \"s\".\"owners\" \"owners\" ON \"owners\".\"id\" = t.\"owner_id\";"},
	}
	for _, tc := range cases {
		g := TableStatements{Dialect: DialectOf(tc.engine), Engine: tc.engine, Schema: "s", Table: "t", Key: []string{"id"}}
		if got := g.Template(tc.kind, cols, fks); got != tc.want {
			t.Errorf("%s %s:\n%s\nwant\n%s", tc.engine, tc.kind, got, tc.want)
		}
	}
}

func TestTemplatesWithOnlyKeyColumns(t *testing.T) {
	cols := []ColumnInfo{{Name: "id"}}
	g := TableStatements{Dialect: DialectOf(Postgres), Engine: Postgres, Schema: "s", Table: "t", Key: []string{"id"}}
	if got := g.Template("upsert", cols, nil); !strings.HasSuffix(got, `ON CONFLICT ("id") DO NOTHING;`) {
		t.Errorf("upsert %s", got)
	}
	if got := g.Template("update", cols, nil); !strings.HasPrefix(got, "--") {
		t.Errorf("update %s", got)
	}
	fks := []ForeignKey{{Columns: []string{"a"}, RefTable: "user", RefColumns: []string{"id"}}, {Columns: []string{"b"}, RefTable: "user", RefColumns: []string{"id"}}}
	if got := g.Template("join", cols, fks); !strings.Contains(got, `"user" ON "user"."id"`) || !strings.Contains(got, `"user_2" ON "user_2"."id" = t."b"`) {
		t.Errorf("join %s", got)
	}
}
