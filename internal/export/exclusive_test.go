package export

import (
	"database/sql"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/duckdb/duckdb-go/v2"
)

// No format writes over a file that is there already: the export is
// refused, and the file keeps what it held.
func TestFileFormatsRefuseExistingFile(t *testing.T) {
	for _, f := range Formats() {
		path := filepath.Join(t.TempDir(), "out."+f.Extension())
		if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		w, err := NewFileWriter(path, f, []Column{{Name: "a", DatabaseType: "INTEGER"}}, Options{})
		if err == nil {
			w.Write([]any{int64(1)})
			err = w.Close()
		}
		if err == nil {
			t.Errorf("%s: an existing file was written over", f)
		}
		if got, _ := os.ReadFile(path); string(got) != "keep" {
			t.Errorf("%s: the existing file now holds %q", f, got)
		}
	}
}

// A value needing more decimals than its DECIMAL column holds fails,
// rather than being rounded; one that fits stays exact.
func TestDecimalRefusesRounding(t *testing.T) {
	for _, c := range []struct {
		v    any
		want string // the unscaled digits, "" when it must fail
	}{
		{"1.234", ""},
		{"1.23", "123"},
		{"1.2", "120"},
		{1.005, ""},
		{0.1, "10"},
		{big.NewInt(12), "1200"},
		{"-0.5", "-50"},
		{"123456789.1", ""}, // too wide for DECIMAL(10,2)
	} {
		got, ok := toDecimal(c.v, 10, 2)
		if c.want == "" {
			if ok {
				t.Errorf("%v: %v accepted", c.v, got)
			}
			continue
		}
		if !ok {
			t.Errorf("%v: refused", c.v)
			continue
		}
		if s := got.(duckdb.Decimal).Value.String(); s != c.want {
			t.Errorf("%v: %s, want %s", c.v, s, c.want)
		}
	}
}

// A column's type follows its first value that is not NULL, not the
// first row's; a HUGEINT column stays HUGEINT.
func TestDuckTypeFromFirstNonNullValue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.duckdb")
	huge, _ := new(big.Int).SetString("123456789012345678901234567890", 10)
	cols := []Column{{"n", "integer"}, {"h", "hugeint"}}
	writeFile(t, path, DuckDBFile, cols, [][]any{{nil, nil}, {"abc", huge}, {int64(5), big.NewInt(3)}}, Options{})
	types, rows := readBack(t, path, `SELECT * FROM "export"`)
	if strings.Join(types, ",") != "VARCHAR,HUGEINT" {
		t.Errorf("types %v", types)
	}
	if len(rows) != 3 || rows[1][0] != "abc" || rows[2][0] != "5" || rows[1][1].(*big.Int).Cmp(huge) != 0 {
		t.Errorf("rows %#v", rows)
	}
}

func TestDuckAndParquetDuplicateColumns(t *testing.T) {
	cols := []Column{{"id", "INTEGER"}, {"id", "INTEGER"}, {"ID", "VARCHAR"}}
	data := [][]any{{int64(1), int64(2), "three"}}

	for _, f := range []Format{DuckDBFile, Parquet} {
		t.Run(string(f), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "dup."+f.Extension())
			writeFile(t, path, f, cols, data, Options{})

			dsn, query := path, `SELECT * FROM "export"`
			if f == Parquet {
				dsn = ""
				query = "SELECT * FROM read_parquet('" + strings.ReplaceAll(path, "'", "''") + "')"
			}
			conn, err := sql.Open("duckdb", dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			rs, err := conn.Query(query)
			if err != nil {
				t.Fatal(err)
			}
			defer rs.Close()
			gotCols, err := rs.Columns()
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(gotCols, ","); got != "id,id_2,ID_3" {
				t.Errorf("columns %q, want id,id_2,ID_3", got)
			}
			if !rs.Next() {
				t.Fatal("expected one row")
			}
			var a, b int64
			var c string
			if err := rs.Scan(&a, &b, &c); err != nil {
				t.Fatal(err)
			}
			if a != 1 || b != 2 || c != "three" {
				t.Errorf("row = (%d, %d, %q), want (1, 2, three)", a, b, c)
			}
		})
	}
}

func TestDuckAndParquetStagingAndCleanup(t *testing.T) {
	for _, f := range []Format{DuckDBFile, Parquet} {
		t.Run(string(f)+"/success", func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "out."+f.Extension())
			w, err := NewFileWriter(path, f, []Column{{"n", "BIGINT"}}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if err := w.Write([]any{int64(42)}); err != nil {
				t.Fatal(err)
			}
			// Before Close, target must not exist and staging dir beside it must be 0700.
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Errorf("target exists before Close: %v", err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			var foundStage bool
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".dgopher-export-") && e.IsDir() {
					foundStage = true
					info, err := e.Info()
					if err != nil {
						t.Fatal(err)
					}
					if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
						t.Errorf("stage dir mode %o, want 0700", info.Mode().Perm())
					}
				}
			}
			if !foundStage {
				t.Errorf("no .dgopher-export-* staging dir beside target before Close; entries: %v", entries)
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
				t.Errorf("output mode %o, want 0600", info.Mode().Perm())
			}
			entries, err = os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
				t.Errorf("leftover entries after Close: %v", entries)
			}
		})

		t.Run(string(f)+"/error", func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "fail."+f.Extension())
			w, err := NewFileWriter(path, f, []Column{{"n", "BIGINT"}}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if err := w.Write([]any{int64(1)}); err != nil {
				t.Fatal(err)
			}
			if err := w.Write([]any{"bad"}); err == nil {
				t.Fatal("expected write error")
			}
			if err := w.Close(); err == nil {
				t.Fatal("expected close error")
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Errorf("leftover entries after error: %v", entries)
			}
		})

		t.Run(string(f)+"/dangling-symlink", func(t *testing.T) {
			dir := t.TempDir()
			outside := filepath.Join(t.TempDir(), "should-not-exist")
			path := filepath.Join(dir, "link."+f.Extension())
			if err := os.Symlink(outside, path); err != nil {
				t.Skip(err)
			}
			if w, err := NewFileWriter(path, f, []Column{{"n", "BIGINT"}}, Options{}); err == nil {
				w.Close()
				t.Fatal("accepted dangling symlink target")
			}
			if _, err := os.Lstat(outside); !os.IsNotExist(err) {
				t.Errorf("created symlink target: %v", err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
				t.Errorf("leftover entries after symlink refusal: %v", entries)
			}
		})
	}
}

func TestDuckDBPathRefusesQueryAndFragment(t *testing.T) {
	cases := []struct {
		name string
		dir  string
		file string
		bad  string
	}{
		{name: "hash in filename", dir: "plain", file: "out#frag.duckdb", bad: "#"},
		{name: "query in filename", dir: "plain", file: "out?access_mode=read_only.duckdb", bad: "?"},
		{name: "hash in directory", dir: "dir#frag", file: "out.duckdb", bad: "#"},
		{name: "query in directory", dir: "dir?opt=1", file: "out.duckdb", bad: "?"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parent := filepath.Join(t.TempDir(), tc.dir)
			if err := os.MkdirAll(parent, 0o700); err != nil {
				t.Skipf("filesystem refused directory %q: %v", tc.dir, err)
			}
			path := filepath.Join(parent, tc.file)
			w, err := NewFileWriter(path, DuckDBFile, []Column{{"n", "BIGINT"}}, Options{})
			if err == nil {
				w.Close()
				t.Fatalf("accepted DuckDB path %q containing %q", path, tc.bad)
			}
			if !strings.Contains(err.Error(), tc.bad) {
				t.Errorf("err=%q, want mention of %q", err, tc.bad)
			}
			entries, err := os.ReadDir(parent)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Errorf("leftover entries after path refusal: %v", entries)
			}
		})
	}
}

func TestDuckAndParquetAtomicPublishRefusesRaceTarget(t *testing.T) {
	for _, f := range []Format{DuckDBFile, Parquet} {
		t.Run(string(f)+"/file-created-before-close", func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "raced."+f.Extension())
			w, err := NewFileWriter(path, f, []Column{{"n", "BIGINT"}}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if err := w.Write([]any{int64(7)}); err != nil {
				t.Fatal(err)
			}
			// Simulate another process creating the destination after NewFileWriter opened.
			if err := os.WriteFile(path, []byte("keep-raced"), 0o600); err != nil {
				t.Fatal(err)
			}
			err = w.Close()
			if err == nil {
				t.Fatal("Close succeeded over file created after NewFileWriter")
			}
			if !errors.Is(err, os.ErrExist) {
				t.Errorf("Close err=%v, want errors.Is(_, os.ErrExist)", err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != "keep-raced" {
				t.Errorf("destination corrupted: got %q, err=%v", got, err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
				t.Errorf("leftover entries after race refusal: %v", entries)
			}
		})

		t.Run(string(f)+"/dangling-symlink-created-before-close", func(t *testing.T) {
			dir := t.TempDir()
			outside := filepath.Join(t.TempDir(), "should-not-be-created")
			path := filepath.Join(dir, "raced-link."+f.Extension())
			w, err := NewFileWriter(path, f, []Column{{"n", "BIGINT"}}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if err := w.Write([]any{int64(7)}); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, path); err != nil {
				w.Close()
				t.Skip(err)
			}
			err = w.Close()
			if err == nil {
				t.Fatal("Close succeeded over dangling symlink created after NewFileWriter")
			}
			if !errors.Is(err, os.ErrExist) {
				t.Errorf("Close err=%v, want errors.Is(_, os.ErrExist)", err)
			}
			if _, err := os.Lstat(outside); !os.IsNotExist(err) {
				t.Errorf("symlink target was created: %v", err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
				t.Errorf("leftover entries after symlink race refusal: %v", entries)
			}
		})
	}
}
