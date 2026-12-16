package db

import (
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"slices"
	"strconv"
	"strings"
	"testing"

	"dgopher/internal/testutil/sourcetree"
)

// engineNames collects every Engine constant declared in config.go, new
// engines included.
func engineNames(t *testing.T) map[string]bool {
	t.Helper()
	f, err := parser.ParseFile(gotoken.NewFileSet(), "config.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, decl := range f.Decls {
		g, ok := decl.(*ast.GenDecl)
		if !ok || g.Tok != gotoken.CONST {
			continue
		}
		for _, spec := range g.Specs {
			v := spec.(*ast.ValueSpec)
			if typ, ok := v.Type.(*ast.Ident); ok && typ.Name == "Engine" {
				for _, n := range v.Names {
					names[n.Name] = true
				}
			}
		}
	}
	if len(names) < len(Engines()) {
		t.Fatalf("found Engine constants %v in config.go, fewer than Engines() %v", names, Engines())
	}
	return names
}

type engineSwitchHit struct {
	line int
	text string
}

// findEngineSwitches parses one Go source file and reports lines that dispatch
// on an Engine constant or type: case clauses, == / != in either operand order,
// map[db.Engine]..., composite slices []db.Engine{...}, and composite literals
// whose elements or map keys name an Engine constant. Struct field accesses
// such as cfg.Redis == ... are ignored because cfg is not the db package.
func findEngineSwitches(t *testing.T, rel string, src []byte, names map[string]bool) []engineSwitchHit {
	t.Helper()
	fset := gotoken.NewFileSet()
	f, err := parser.ParseFile(fset, rel, src, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", rel, err)
	}

	inDB := f.Name.Name == "db"
	dbAliases := map[string]bool{}
	dotImport := false
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || p != "dgopher/internal/db" {
			continue
		}
		switch {
		case imp.Name == nil:
			dbAliases["db"] = true
		case imp.Name.Name == ".":
			dotImport = true
		case imp.Name.Name != "_":
			dbAliases[imp.Name.Name] = true
		}
	}
	if !inDB && !dotImport && len(dbAliases) == 0 {
		return nil
	}

	unwrap := func(e ast.Expr) ast.Expr {
		for {
			p, ok := e.(*ast.ParenExpr)
			if !ok {
				return e
			}
			e = p.X
		}
	}
	dbName := func(e ast.Expr) (string, bool) {
		e = unwrap(e)
		if inDB || dotImport {
			if id, ok := e.(*ast.Ident); ok {
				return id.Name, true
			}
		}
		if len(dbAliases) > 0 {
			if sel, ok := e.(*ast.SelectorExpr); ok {
				if id, ok := unwrap(sel.X).(*ast.Ident); ok && dbAliases[id.Name] {
					return sel.Sel.Name, true
				}
			}
		}
		return "", false
	}
	isEngineConst := func(e ast.Expr) bool { name, ok := dbName(e); return ok && names[name] }
	isEngineType := func(e ast.Expr) bool { name, ok := dbName(e); return ok && name == "Engine" }

	lines := strings.Split(string(src), "\n")
	seen := map[int]bool{}
	var hits []engineSwitchHit
	record := func(pos gotoken.Pos) {
		line := fset.Position(pos).Line
		if line < 1 || line > len(lines) || seen[line] {
			return
		}
		seen[line] = true
		hits = append(hits, engineSwitchHit{line: line, text: strings.TrimSpace(lines[line-1])})
	}

	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CaseClause:
			for _, expr := range n.List {
				if isEngineConst(expr) {
					record(expr.Pos())
				}
			}
		case *ast.BinaryExpr:
			if n.Op == gotoken.EQL || n.Op == gotoken.NEQ {
				if isEngineConst(n.X) || isEngineConst(n.Y) {
					record(n.Pos())
				}
			}
		case *ast.MapType:
			if isEngineType(n.Key) {
				record(n.Pos())
			}
		case *ast.CompositeLit:
			switch typ := n.Type.(type) {
			case *ast.ArrayType, nil:
				if arr, ok := typ.(*ast.ArrayType); ok && isEngineType(arr.Elt) {
					record(n.Pos())
				}
				for _, elt := range n.Elts {
					if _, isKV := elt.(*ast.KeyValueExpr); !isKV && isEngineConst(elt) {
						record(elt.Pos())
					}
				}
			case *ast.MapType:
				// map[Engine]... is already reported by the MapType case above;
				// also catch map[any]... literals keyed by an Engine constant.
				if !isEngineType(typ.Key) {
					for _, elt := range n.Elts {
						if kv, ok := elt.(*ast.KeyValueExpr); ok && isEngineConst(kv.Key) {
							record(kv.Key.Pos())
						}
					}
				}
			}
		}
		return true
	})

	slices.SortFunc(hits, func(a, b engineSwitchHit) int { return a.line - b.line })
	return hits
}

// keptEngineComparisons are the comparisons with an engine that are not
// engine behavior: a field only one engine has (ClickHouse's protocol,
// DuckDB's cloud access), a file of an engine meant by name, which engine
// a server identified as, or the engine list and rule registry themselves.
// Each is a file under internal/ and its line, trimmed.
var keptEngineComparisons = []struct{ file, line string }{
	{"db/config.go", `return []Engine{Postgres, CockroachDB, YugabyteDB, TimescaleDB, MySQL, MariaDB, TiDB, ClickHouse, SQLServer, Oracle, Redis, Valkey, MongoDB, FerretDB, SQLite, DuckDB, Quack, MotherDuck}`},
	{"db/engine.go", `var registeredRules = map[Engine]engineRules{`},
	{"db/timescaledb.go", "if err != nil || e != Postgres {"},
	{"app/connform.go", `if cfg.Engine == db.ClickHouse {`},
	{"app/connform_sections.go", `if engine == db.ClickHouse {`},
	{"app/connform_engines.go", `if f.port == strconv.Itoa(old.DefaultPort()) || old == db.ClickHouse && isClickHouseDefaultPort(f.port, chProtocols...) {`},
	{"app/connform_engines.go", `if e == db.DuckDB {`},
	{"app/dropfiles.go", `if c.Config.Engine == db.DuckDB && c.Config.Database == ":memory:" {`},
	// Cloud access is a field only DuckDB has (db.CloudAccess).
	{"app/cloudaccess.go", `if cn.Config.Engine != db.DuckDB {`},
	{"app/sample.go", `if cn.Config.Engine == db.SQLite && cn.Config.Database == path {`},
	{"db/config.go", `if c.Engine != ClickHouse {`},
	{"db/config_validate.go", `case c.Engine != ClickHouse:`},
	{"db/config.go", `case c.Engine == ClickHouse:`},
	{"db/url.go", `if _, ok := q["skip_verify"]; ok && (cfg.Engine == ClickHouse || cfg.Engine.IsKeyValue()) {`},
	{"db/url.go", `if cfg.Engine == ClickHouse && q.Get("database") != "" {`},
	{"db/url.go", `if e == ClickHouse {`},
}

// Engine behavior lives in each engine's rules (rules.go), so a new
// engine that misses a hook does not compile: a comparison with an engine
// elsewhere would let it fall into another engine's answer unseen.
// internal/sqltext is left out: its Postgres, MySQL… are its own dialects.
func TestNoEngineSwitches(t *testing.T) {
	names := engineNames(t)
	kept := map[[2]string]int{}
	for _, k := range keptEngineComparisons {
		kept[[2]string{k.file, k.line}]++
	}
	sourcetree.Files(t, func(rel string, src []byte) {
		if strings.HasPrefix(rel, "sqltext/") {
			return
		}
		for _, h := range findEngineSwitches(t, rel, src, names) {
			key := [2]string{rel, h.text}
			if kept[key] == 0 {
				t.Errorf("%s:%d compares with an engine; give the engine's rules a hook instead: %s", rel, h.line, h.text)
				continue
			}
			kept[key]--
		}
	})
	for k, n := range kept {
		if n > 0 {
			t.Errorf("%s no longer has %q: drop it from keptEngineComparisons", k[0], k[1])
		}
	}
}

func TestFindEngineSwitches(t *testing.T) {
	names := engineNames(t)

	t.Run("detects switches, both operand orders, maps, and slices", func(t *testing.T) {
		src := `package sample

import "dgopher/internal/db"

func f(e db.Engine, cfg struct{ Redis db.RedisConfig }, s struct{ Redis *int }) {
	switch e {
	case db.Postgres:
	case db.MySQL, db.MariaDB:
	}
	_ = e == db.Redis
	_ = db.Redis == e
	_ = db.Valkey != e
	_ = map[db.Engine]string{}
	_ = map[any]int{db.MongoDB: 1}
	_ = []db.Engine{db.ClickHouse}
	_ = [][]db.Engine{{db.SQLite}}
	_ = []any{db.Oracle}

	// Allowed: struct field accesses, struct literal values, function args.
	_ = cfg.Redis == (db.RedisConfig{})
	_ = s.Redis != nil
	_ = db.Config{Engine: db.Postgres}
	_ = db.DialectOf(db.DuckDB)
}
`
		hits := findEngineSwitches(t, "sample/sample.go", []byte(src), names)
		var got []string
		for _, h := range hits {
			got = append(got, h.text)
		}
		want := []string{
			"case db.Postgres:",
			"case db.MySQL, db.MariaDB:",
			"_ = e == db.Redis",
			"_ = db.Redis == e",
			"_ = db.Valkey != e",
			"_ = map[db.Engine]string{}",
			"_ = map[any]int{db.MongoDB: 1}",
			"_ = []db.Engine{db.ClickHouse}",
			"_ = [][]db.Engine{{db.SQLite}}",
			"_ = []any{db.Oracle}",
		}
		if !slices.Equal(got, want) {
			t.Errorf("got hits %q, want %q", got, want)
		}
	})

	t.Run("detects aliased db import and ignores unrelated package", func(t *testing.T) {
		aliased := `package sample
import mydb "dgopher/internal/db"
func f(e mydb.Engine) bool { return mydb.Redis == e }
`
		if hits := findEngineSwitches(t, "sample/a.go", []byte(aliased), names); len(hits) != 1 {
			t.Errorf("aliased import: got %v, want 1 hit", hits)
		}

		unrelated := `package sample
func f(db struct{ Redis int }) bool { return db.Redis == 1 }
`
		if hits := findEngineSwitches(t, "sample/b.go", []byte(unrelated), names); len(hits) != 0 {
			t.Errorf("unrelated package: got %v, want 0 hits", hits)
		}
	})

	t.Run("detects bare constants inside package db without matching fields", func(t *testing.T) {
		src := `package db
func f(e Engine, cfg Config) {
	_ = Redis == e
	_ = map[Engine]int{}
	_ = []Engine{Postgres}
	_ = cfg.Redis == (RedisConfig{})
	_ = Sent{Redis: nil}
}
`
		hits := findEngineSwitches(t, "db/sample.go", []byte(src), names)
		var got []string
		for _, h := range hits {
			got = append(got, h.text)
		}
		want := []string{
			"_ = Redis == e",
			"_ = map[Engine]int{}",
			"_ = []Engine{Postgres}",
		}
		if !slices.Equal(got, want) {
			t.Errorf("got hits %q, want %q", got, want)
		}
	})
}
