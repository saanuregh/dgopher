package safety

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"dgopher/internal/db"
)

// bucketSigner signs the URLs under each scope with its credential, as
// the app's project credentials do.
func bucketSigner(creds map[string]db.Environment) func(string) (string, db.Environment, bool) {
	return func(url string) (string, db.Environment, bool) {
		for scope, env := range creds {
			if strings.HasPrefix(url, scope) {
				return strings.TrimSuffix(strings.TrimPrefix(scope, "s3://"), "/"), env, true
			}
		}
		return "", "", false
	}
}

var buckets = bucketSigner(map[string]db.Environment{
	"s3://prod-lake/": db.Production,
	"s3://stg-lake/":  db.Staging,
	"s3://dev-lake/":  db.Development,
})

func reviewWithStorage(cfg *db.Config, sql ...string) Verdict {
	an := Analyze(cfg, sql)
	v := ReviewSQL(cfg, an)
	v.Add(ReviewStorageWrites(cfg, an, buckets))
	return v
}

func TestCopyToProductionBucketTypesCredential(t *testing.T) {
	t.Parallel()
	dev := &db.Config{Name: "files", Engine: db.DuckDB, Env: db.Development}
	prod := &db.Config{Name: "warehouse", Engine: db.DuckDB, Env: db.Production}
	const copyOut = "COPY (SELECT * FROM orders) TO 's3://prod-lake/exports/orders.parquet'"
	cases := []struct {
		name     string
		cfg      *db.Config
		sql      []string
		typeWhat string
		reasons  []string
	}{
		{"on a development connection", dev, []string{copyOut}, "prod-lake",
			[]string{"COPY writes to s3://prod-lake/exports/orders.parquet, signed by prod-lake (Production)"}},
		// The connection's own write asks without a typed name: the
		// bucket's asks for the credential's.
		{"on a production connection", prod, []string{copyOut}, "prod-lake",
			[]string{"COPY on production", "COPY writes to s3://prod-lake/exports/orders.parquet, signed by prod-lake (Production)"}},
		// Both ask for a name: one question, for the connection's, which
		// lists the bucket too.
		{"with a destructive statement on production", prod, []string{"DELETE FROM orders", copyOut}, "",
			[]string{"DELETE without WHERE affects every row", "COPY writes to s3://prod-lake/exports/orders.parquet, signed by prod-lake (Production)"}},
		// A signature in the query string stays out of the question.
		{"a pre-signed URL", dev, []string{"COPY t TO 's3://prod-lake/x.csv?X-Amz-Signature=abc'"}, "prod-lake",
			[]string{"COPY writes to s3://prod-lake/x.csv, signed by prod-lake (Production)"}},
		// EXPORT DATABASE writes every table under the directory.
		{"an export of the database", dev, []string{"EXPORT DATABASE 's3://prod-lake/backup/' (FORMAT parquet)"}, "prod-lake",
			[]string{"EXPORT DATABASE writes to s3://prod-lake/backup/, signed by prod-lake (Production)"}},
		{"dollar-quoted target", dev, []string{"COPY t TO $$s3://prod-lake/out.parquet$$"}, "prod-lake",
			[]string{"COPY writes to s3://prod-lake/out.parquet, signed by prod-lake (Production)"}},
		{"newline-split target", dev, []string{"COPY t TO 's3://prod-'\n'lake/out.csv'"}, "prod-lake",
			[]string{"COPY writes to s3://prod-lake/out.csv, signed by prod-lake (Production)"}},
		{"table named to", dev, []string{"COPY to TO 's3://prod-lake/x.csv'"}, "prod-lake",
			[]string{"COPY writes to s3://prod-lake/x.csv, signed by prod-lake (Production)"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := reviewWithStorage(tc.cfg, tc.sql...)
			if !v.Confirm || !v.TypeName || v.TypeWhat != tc.typeWhat || v.Blocked != "" {
				t.Fatalf("verdict %+v, want typed %q", v, tc.typeWhat)
			}
			for _, want := range tc.reasons {
				if !slices.ContainsFunc(v.Reasons, func(r string) bool { return strings.HasPrefix(r, want) || r == want }) {
					t.Errorf("reasons %q lack %q", v.Reasons, want)
				}
			}
		})
	}
}

func TestCopyToStagingBucketAsks(t *testing.T) {
	t.Parallel()
	cfg := &db.Config{Name: "files", Engine: db.DuckDB, Env: db.Development}
	v := reviewWithStorage(cfg, "COPY orders TO 's3://stg-lake/orders.csv'")
	want := []string{"COPY writes to s3://stg-lake/orders.csv, signed by stg-lake (Staging)"}
	if !v.Confirm || v.TypeName || v.TypeWhat != "" || !slices.Equal(v.Reasons, want) {
		t.Fatalf("verdict %+v", v)
	}
}

func TestCopyToDevBucketNothing(t *testing.T) {
	t.Parallel()
	cfg := &db.Config{Name: "files", Engine: db.DuckDB, Env: db.Development}
	for _, sql := range []string{
		"COPY orders TO 's3://dev-lake/orders.csv'",
		// Signed by nothing of the project's: the AWS chain, or public.
		"COPY orders TO 's3://elsewhere/orders.csv'",
		// Read from a production bucket, written locally.
		"COPY (SELECT * FROM 's3://prod-lake/a.parquet') TO 'local.csv'",
	} {
		if v := reviewWithStorage(cfg, sql); v.Confirm || v.TypeName || len(v.Reasons) > 0 {
			t.Errorf("%s: verdict %+v", sql, v)
		}
	}
	// No signer, as for a connection without cloud access: nothing.
	an := Analyze(cfg, []string{"COPY orders TO 's3://prod-lake/orders.csv'"})
	if v := ReviewStorageWrites(cfg, an, nil); !reflect.DeepEqual(v, Verdict{}) {
		t.Errorf("without a signer: %+v", v)
	}
}

// Statements that name no cloud URL get the verdict they always had,
// and the signer is not asked.
func TestNoCloudURLUnchanged(t *testing.T) {
	t.Parallel()
	asked := func(string) (string, db.Environment, bool) {
		t.Fatal("the signer was asked")
		return "", "", false
	}
	var cfgs []*db.Config
	for _, e := range []db.Engine{db.Postgres, db.MySQL, db.SQLServer, db.SQLite, db.DuckDB, db.ClickHouse} {
		for _, env := range db.Environments() {
			cfgs = append(cfgs, &db.Config{Name: "c", Engine: e, Env: env}, &db.Config{Name: "c", Engine: e, Env: env, ReadOnly: true})
		}
	}
	stmts := [][]string{
		{"SELECT 1"},
		{"DELETE FROM t"},
		{"UPDATE t SET a = 1 WHERE id = 2"},
		{"DROP TABLE t", "INSERT INTO t VALUES (1)"},
		{"CREATE TABLE x (a int)"},
		{"COPY t TO 'local.csv'"},
		{"COPY t TO '/tmp/out.parquet' (FORMAT parquet)"},
		{"COPY t FROM 's3://prod-lake/in.csv'"},
		{"SELECT * FROM 's3://prod-lake/a.parquet'"},
		{"TRUNCATE t", "VACUUM"},
	}
	for _, cfg := range cfgs {
		for _, sql := range stmts {
			an := Analyze(cfg, sql)
			want := ReviewSQL(cfg, an)
			got := ReviewSQL(cfg, an)
			got.Add(ReviewStorageWrites(cfg, an, func(url string) (string, db.Environment, bool) {
				if strings.HasPrefix(url, "s3://") {
					return "prod-lake", db.Production, true
				}
				return asked(url)
			}))
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s %s %v: %+v, was %+v", cfg.Engine, cfg.Env, sql, got, want)
			}
		}
	}
}

// Agreeing to a typed name covers a later verdict that types one too,
// as a file's survey and its run compare them.
func TestTypedNameCovers(t *testing.T) {
	t.Parallel()
	bucket := Verdict{Confirm: true, TypeName: true, TypeWhat: "prod-lake"}
	conn := Verdict{Confirm: true, TypeName: true}
	if !conn.Covers(bucket) || !bucket.Covers(conn) || !bucket.Covers(Verdict{Confirm: true}) {
		t.Fatal("a typed name does not cover another")
	}
	if (Verdict{Confirm: true}).Covers(bucket) {
		t.Fatal("a plain confirm covers a typed one")
	}
	v := Verdict{}
	v.Add(bucket)
	if v.TypeWhat != "prod-lake" {
		t.Fatalf("added to nothing: %+v", v)
	}
	other := Verdict{Confirm: true, TypeName: true, TypeWhat: "other"}
	v.Add(other)
	if v.TypeWhat != "prod-lake" {
		t.Fatalf("a second bucket changed the name: %+v", v)
	}
	v.Add(conn)
	if v.TypeWhat != "" {
		t.Fatalf("the connection's name lost: %+v", v)
	}
}

func TestCopyTraversalStrictestEnv(t *testing.T) {
	t.Parallel()
	cfg := &db.Config{Name: "files", Engine: db.DuckDB, Env: db.Development}
	scoped := bucketSigner(map[string]db.Environment{
		"s3://lake/prod/": db.Production,
		"s3://lake/stg/":  db.Staging,
		"s3://lake/dev/":  db.Development,
		"s3://prod-lake/": db.Production,
		"s3://stg-lake/":  db.Staging,
		"s3://dev-lake/":  db.Development,
	})
	cases := []struct {
		name     string
		url      string
		wantEnv  db.Environment
		wantWhat string
	}{
		{"dev to prod", "s3://lake/dev/../prod/out.csv", db.Production, "lake/prod"},
		{"prod to dev", "s3://lake/prod/../dev/out.csv", db.Production, "lake/prod"},
		{"encoded dotdot", "s3://lake/dev/%2e%2e/prod/out.csv", db.Production, "lake/prod"},
		{"double encoded dotdot", "s3://lake/dev/%252e%252e/prod/out.csv", db.Production, "lake/prod"},
		{"malformed percent before dotdot", "s3://lake/dev/%zz/%2e%2e/%2e%2e/prod/out.csv", db.Production, "lake/prod"},
		{"backslash traversal", `s3://lake/dev\..\prod/out.csv`, db.Production, "lake/prod"},
		{"double slash traversal", "s3://lake/dev//../prod/out.csv", db.Production, "lake/prod"},
		{"trailing dotdot", "s3://lake/prod/sub/..", db.Production, "lake/prod"},
		{"bucket escape", "s3://dev-lake/../prod-lake/out.csv", db.Production, "prod-lake"},
		{"bucket escape backslash", `s3://dev-lake\..\prod-lake/out.csv`, db.Production, "prod-lake"},
		{"bucket escape encoded slash", "s3://dev-lake%2f..%2fprod-lake/out.csv", db.Production, "prod-lake"},
		{"dev to staging", "s3://lake/dev/../stg/out.csv", db.Staging, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			an := Analyze(cfg, []string{"COPY t TO '" + tc.url + "'"})
			v := ReviewStorageWrites(cfg, an, scoped)
			wantTyped := tc.wantEnv == db.Production
			if !v.Confirm || v.TypeName != wantTyped || v.TypeWhat != tc.wantWhat {
				t.Fatalf("url %q: verdict %+v, want confirm=true typed=%v what=%q", tc.url, v, wantTyped, tc.wantWhat)
			}
		})
	}
}
