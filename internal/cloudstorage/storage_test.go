package cloudstorage

import (
	"slices"
	"strings"
	"testing"

	"dgopher/internal/db"
)

func TestSecretSQLPerKind(t *testing.T) {
	cases := []struct {
		name string
		c    Credential
		want string
	}{
		{"s3 chain", Credential{ID: "Prod-1", Kind: S3, SignIn: AWSChain, Scope: "s3://b'q/", Profile: "p'x", Region: "eu'1"},
			`CREATE OR REPLACE SECRET dg_prod_1 (TYPE s3, PROVIDER credential_chain, VALIDATION 'none', SCOPE 's3://b''q/', PROFILE 'p''x', REGION 'eu''1')`},
		{"s3 chain bare", Credential{ID: "a", Kind: S3, SignIn: AWSChain, Scope: "s3://b/"},
			`CREATE OR REPLACE SECRET dg_a (TYPE s3, PROVIDER credential_chain, VALIDATION 'none', SCOPE 's3://b/')`},
		{"s3 keys", Credential{ID: "a", Kind: S3, SignIn: Keys, Scope: "s3://b'/", KeyID: "k'1", Secret: "s'2", Region: "r'3"},
			`CREATE OR REPLACE SECRET dg_a (TYPE s3, KEY_ID 'k''1', SECRET 's''2', REGION 'r''3', SCOPE 's3://b''/')`},
		{"s3-compatible", Credential{ID: "a", Kind: S3Compatible, SignIn: Keys, Scope: "s3://b'/", KeyID: "k'", Secret: "s'", Endpoint: "h'st:9000", PathStyle: true, NoTLS: true, Region: "r'"},
			`CREATE OR REPLACE SECRET dg_a (TYPE s3, KEY_ID 'k''', SECRET 's''', ENDPOINT 'h''st:9000', URL_STYLE 'path', USE_SSL false, REGION 'r''', SCOPE 's3://b''/')`},
		{"s3-compatible minimal", Credential{ID: "a", Kind: S3Compatible, SignIn: Keys, Scope: "s3://b/", KeyID: "k", Secret: "s", Endpoint: "h"},
			`CREATE OR REPLACE SECRET dg_a (TYPE s3, KEY_ID 'k', SECRET 's', ENDPOINT 'h', SCOPE 's3://b/')`},
		{"r2", Credential{ID: "a", Kind: R2, SignIn: Keys, Scope: "r2://b'/", KeyID: "k'", Secret: "s'", Account: "acc'"},
			`CREATE OR REPLACE SECRET dg_a (TYPE r2, KEY_ID 'k''', SECRET 's''', ACCOUNT_ID 'acc''', SCOPE 'r2://b''/')`},
		{"gcs", Credential{ID: "a", Kind: GCS, SignIn: Keys, Scope: "gs://b'/", KeyID: "k'", Secret: "s'"},
			`CREATE OR REPLACE SECRET dg_a (TYPE gcs, KEY_ID 'k''', SECRET 's''', SCOPE 'gs://b''/')`},
		{"azure cli", Credential{ID: "a", Kind: Azure, SignIn: AzureCLI, Scope: "az://c'/", Account: "acc'"},
			`CREATE OR REPLACE SECRET dg_a (TYPE azure, PROVIDER credential_chain, CHAIN 'cli', ACCOUNT_NAME 'acc''', SCOPE 'az://c''/')`},
		{"azure managed", Credential{ID: "a", Kind: Azure, SignIn: ManagedIdentity, Scope: "az://c'/", Account: "acc'"},
			`CREATE OR REPLACE SECRET dg_a (TYPE azure, PROVIDER credential_chain, CHAIN 'managed_identity', ACCOUNT_NAME 'acc''', SCOPE 'az://c''/')`},
		{"azure connection string", Credential{ID: "a", Kind: Azure, SignIn: ConnectionString, Scope: "az://c'/", Secret: "Acc=x'y"},
			`CREATE OR REPLACE SECRET dg_a (TYPE azure, CONNECTION_STRING 'Acc=x''y', SCOPE 'az://c''/')`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.c.SecretSQL(); got != tc.want {
				t.Errorf("SecretSQL\n got %s\nwant %s", got, tc.want)
			}
		})
	}
}

func TestSignsWithAndExtensions(t *testing.T) {
	cases := []struct {
		c    Credential
		sign string
		ext  []string
	}{
		{Credential{Kind: S3, SignIn: AWSChain}, "AWS chain", []string{"httpfs", "aws"}},
		{Credential{Kind: S3, SignIn: Keys}, "keys", []string{"httpfs"}},
		{Credential{Kind: R2, SignIn: Keys}, "keys", []string{"httpfs"}},
		{Credential{Kind: GCS, SignIn: Keys}, "HMAC keys", []string{"httpfs"}},
		{Credential{Kind: Azure, SignIn: AzureCLI}, "Azure CLI", []string{"azure"}},
		{Credential{Kind: Azure, SignIn: ManagedIdentity}, "managed identity", []string{"azure"}},
		{Credential{Kind: Azure, SignIn: ConnectionString}, "connection string", []string{"azure"}},
	}
	for _, tc := range cases {
		if got := tc.c.SignsWith(); got != tc.sign {
			t.Errorf("%v SignsWith = %q, want %q", tc.c.SignIn, got, tc.sign)
		}
		if got := tc.c.Extensions(); !slices.Equal(got, tc.ext) {
			t.Errorf("%v %v Extensions = %v, want %v", tc.c.Kind, tc.c.SignIn, got, tc.ext)
		}
	}
}

func TestValidate(t *testing.T) {
	ok := []Credential{
		{ID: "a", Name: "n", Kind: S3, SignIn: AWSChain, Scope: "s3://b/"},
		{ID: "a", Name: "n", Kind: S3, SignIn: Keys, Scope: "s3a://b/", KeyID: "k", Secret: "s", Env: db.Production},
		{ID: "a", Name: "n", Kind: S3Compatible, SignIn: Keys, Scope: "s3://b/", KeyID: "k", Secret: "s", Endpoint: "h"},
		{ID: "a", Name: "n", Kind: R2, SignIn: Keys, Scope: "r2://b/", KeyID: "k", Secret: "s", Account: "x"},
		{ID: "a", Name: "n", Kind: GCS, SignIn: Keys, Scope: "gcs://b/", KeyID: "k", Secret: "s"},
		{ID: "a", Name: "n", Kind: Azure, SignIn: AzureCLI, Scope: "az://c/", Account: "x"},
		{ID: "a", Name: "n", Kind: Azure, SignIn: ConnectionString, Scope: "abfss://c/", Secret: "s"},
	}
	for _, c := range ok {
		if err := c.Validate(); err != nil {
			t.Errorf("%v %v: unexpected %v", c.Kind, c.SignIn, err)
		}
	}
	bad := []struct {
		c    Credential
		want string
	}{
		{Credential{Kind: S3, SignIn: AWSChain, Scope: "s3://b/"}, "name"},
		{Credential{Name: "n", Kind: S3, SignIn: AWSChain}, "scope"},
		{Credential{Name: "n", Kind: S3, SignIn: AWSChain, Scope: "gs://b/"}, "scope"},
		{Credential{Name: "n", Kind: S3, SignIn: Keys, Scope: "s3://b/"}, "key ID"},
		{Credential{Name: "n", Kind: S3, SignIn: Keys, Scope: "s3://b/", KeyID: "k"}, "secret"},
		{Credential{Name: "n", Kind: S3Compatible, SignIn: AWSChain, Scope: "s3://b/"}, "sign-in"},
		{Credential{Name: "n", Kind: S3Compatible, SignIn: Keys, Scope: "s3://b/", KeyID: "k", Secret: "s"}, "endpoint"},
		{Credential{Name: "n", Kind: R2, SignIn: Keys, Scope: "r2://b/", KeyID: "k", Secret: "s"}, "account"},
		{Credential{Name: "n", Kind: Azure, SignIn: AzureCLI, Scope: "az://c/"}, "account"},
		{Credential{Name: "n", Kind: Azure, SignIn: ConnectionString, Scope: "az://c/"}, "connection string"},
		{Credential{Name: "n", Kind: "ftp", SignIn: Keys, Scope: "s3://b/"}, "kind"},
		{Credential{Name: "n", Kind: S3, SignIn: AWSChain, Scope: "s3://b/", Env: "test"}, "environment"},
		{Credential{Name: "n", Kind: S3, SignIn: AWSChain, Scope: "s3://b/../prod/"}, "scope"},
		{Credential{Name: "n", Kind: S3, SignIn: AWSChain, Scope: "s3://b/.."}, "scope"},
		{Credential{Name: "n", Kind: S3, SignIn: AWSChain, Scope: `s3://b/dev\..\prod/`}, "scope"},
		{Credential{Name: "n", Kind: S3, SignIn: AWSChain, Scope: `s3://b/dev\sub/`}, "scope"},
		{Credential{Name: "n", Kind: S3, SignIn: AWSChain, Scope: "s3://b/%2e%2e/prod/"}, "scope"},
		{Credential{Name: "n", Kind: S3, SignIn: AWSChain, Scope: "s3://b/%252e%252e/prod/"}, "scope"},
		{Credential{Name: "n", Kind: S3, SignIn: AWSChain, Scope: "s3://b/dev%2f..%2fprod/"}, "scope"},
		{Credential{Name: "n", Kind: S3, SignIn: AWSChain, Scope: "s3://b/dev%5c..%5cprod/"}, "scope"},
		{Credential{Name: "n", Kind: S3, SignIn: AWSChain, Scope: "s3://b/%zz/%2e%2e/prod/"}, "scope"},
	}
	for _, tc := range bad {
		err := tc.c.Validate()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: error %v, want one naming %q", tc.c, err, tc.want)
		}
	}
}

func TestSignerLongestScope(t *testing.T) {
	creds := []Credential{
		{Name: "bucket", Scope: "s3://b/"},
		{Name: "deep", Scope: "s3://b/raw/2026/"},
		{Name: "raw", Scope: "s3://b/raw/"},
		{Name: "gcs", Scope: "gcs://g/"},
		{Name: "gs", Scope: "gs://gs-b/"},
		{Name: "az", Scope: "az://c/"},
		{Name: "https", Scope: "https://h/"},
		{Name: "mixed-scope", Scope: "S3://Mixed/"},
	}
	// DuckDB matches a secret's scope as a prefix of the URL, case-insensitively
	// on the scheme only: s3a:// and gs:// URLs are not signed by s3:// and gcs://
	// scopes, and bucket/path casing still matters.
	cases := []struct{ url, want string }{
		{"s3://b/raw/2026/x.parquet", "deep"},
		{"s3://b/raw/x.csv", "raw"},
		{"S3://b/raw/2026/x.parquet", "deep"},
		{"s3://Mixed/x.parquet", "mixed-scope"},
		{"S3://B/raw/x.csv", ""},
		{"s3a://b/raw/x.csv", ""},
		{"s3n://b/other.csv", ""},
		{"gcs://g/x.json", "gcs"},
		{"gs://g/x.json", ""},
		{"GS://gs-b/x.json", "gs"},
		{"Gs://gs-b/x.json", "gs"},
		{"AZ://c/x.parquet", "az"},
		{"Az://c/x.parquet", "az"},
		{"HTTPS://h/x.csv", "https"},
		{"HtTpS://h/x.csv", "https"},
		{"s3://other/x", ""},
		{"https://b/raw/x", ""},
	}
	for _, tc := range cases {
		c, ok := Signer(creds, tc.url)
		got := ""
		if ok {
			got = c.Name
		}
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("Signer(%q) = %q, %v; want %q", tc.url, got, ok, tc.want)
		}
	}
}

func TestURLCandidates(t *testing.T) {
	cases := []struct {
		raw  string
		want []string
	}{
		{"s3://bucket", []string{"s3://bucket"}},
		{"S3://bucket?sig=1#frag", []string{"s3://bucket"}},
		{"s3://b/dev/../prod/x", []string{"s3://b/dev/../prod/x", "s3://b/prod/x"}},
		{"s3://b/prod/../dev/x", []string{"s3://b/prod/../dev/x", "s3://b/dev/x"}},
		{"s3://b/dev/%2e%2e/prod/x", []string{"s3://b/dev/%2e%2e/prod/x", "s3://b/prod/x"}},
		{"s3://b/dev/%252e%252e/prod/x", []string{"s3://b/dev/%252e%252e/prod/x", "s3://b/prod/x"}},
		{"s3://b/%zz/%2e%2e/prod/x", []string{"s3://b/%zz/%2e%2e/prod/x", "s3://b/prod/x"}},
		{`s3://dev\..\prod/x`, []string{`s3://dev\..\prod/x`, "s3://dev/prod/x", "s3://prod/x"}},
		{"s3://dev%2f..%2fprod/x", []string{"s3://dev%2f..%2fprod/x", "s3://dev/prod/x", "s3://prod/x"}},
		{"s3://b/dev//../prod/x", []string{"s3://b/dev//../prod/x", "s3://b/prod/x"}},
		{"s3://dev/../prod/x", []string{"s3://dev/../prod/x", "s3://dev/prod/x", "s3://prod/x"}},
		{"s3://dev/../prod/", []string{"s3://dev/../prod/", "s3://dev/prod/", "s3://prod/"}},
		{"s3://b/prod/sub/..", []string{"s3://b/prod/sub/..", "s3://b/prod/"}},
		{"s3://b/prod/.", []string{"s3://b/prod/.", "s3://b/prod/"}},
		{"S3A://b/x", []string{"s3a://b/x"}},
		{"GCS://b/x", []string{"gcs://b/x"}},
	}
	for _, tc := range cases {
		if got := URLCandidates(tc.raw); !slices.Equal(got, tc.want) {
			t.Errorf("URLCandidates(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestSignerTraversalStrictestEnv(t *testing.T) {
	creds := []Credential{
		{Name: "dev", Scope: "s3://b/dev/", Env: db.Development},
		{Name: "dev2", Scope: "s3://b/dev2/", Env: db.Development},
		{Name: "stg", Scope: "s3://b/stg/", Env: db.Staging},
		{Name: "prod", Scope: "s3://b/prod/", Env: db.Production},
		{Name: "dev-bucket", Scope: "s3://dev/", Env: db.Development},
		{Name: "prod-bucket", Scope: "s3://prod/", Env: db.Production},
		{Name: "gs-prod", Scope: "gs://b/prod/", Env: db.Production},
	}
	cases := []struct{ url, want string }{
		{"s3://b/dev/../prod/x.csv", "prod"},
		{"s3://b/prod/../dev/x.csv", "prod"},
		{"s3://b/dev/%2e%2e/prod/x.csv", "prod"},
		{"s3://b/dev/%252e%252e/prod/x.csv", "prod"},
		{"s3://b/dev/%zz/%2e%2e/%2e%2e/prod/x.csv", "prod"},
		{`s3://b/dev\..\prod/x.csv`, "prod"},
		{"s3://b/dev//../prod/x.csv", "prod"},
		{"s3://b/prod/sub/..", "prod"},
		{"s3://dev/../prod/x.csv", "prod-bucket"},
		{`s3://dev\..\prod/x.csv`, "prod-bucket"},
		{"s3://dev%2f..%2fprod/x.csv", "prod-bucket"},
		{"s3://b/dev/../stg/x.csv", "stg"},
		{"s3://b/stg/../prod/x.csv", "prod"},
		{"s3://b/dev/../dev2/x.csv", "dev"},
		{"s3a://b/dev/../prod/x.csv", ""},
		{"gcs://b/dev/../prod/x.csv", ""},
	}
	for _, tc := range cases {
		c, ok := Signer(creds, tc.url)
		got := ""
		if ok {
			got = c.Name
		}
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("Signer(%q) = %q, %v; want %q", tc.url, got, ok, tc.want)
		}
	}
}

func TestOverlaps(t *testing.T) {
	creds := []Credential{
		{ID: "1", Name: "bucket", Scope: "s3://b/"},
		{ID: "2", Name: "raw", Scope: "s3://b/raw/"},
		{ID: "3", Name: "other", Scope: "s3://c/"},
		{ID: "4", Name: "gcs", Scope: "gs://b/"},
		{ID: "5", Name: "az", Scope: "AZ://c/"},
		{ID: "6", Name: "https", Scope: "https://h/"},
	}
	cases := []struct {
		c    Credential
		want []string
	}{
		{creds[0], []string{"raw"}},
		{creds[1], []string{"bucket"}},
		{creds[2], nil},
		{Credential{ID: "new", Scope: "s3://b/raw/x/"}, []string{"bucket", "raw"}},
		{Credential{ID: "new", Scope: "S3://b/raw/x/"}, []string{"bucket", "raw"}},
		{Credential{ID: "new", Scope: "S3://B/raw/x/"}, nil},
		// Scopes of other schemes sign other URLs, as DuckDB matches them.
		{Credential{ID: "new", Scope: "s3a://b/raw/x/"}, nil},
		{Credential{ID: "new", Scope: "gcs://b/"}, nil},
		{Credential{ID: "new", Scope: "gs://b/x/"}, []string{"gcs"}},
		{Credential{ID: "new", Scope: "GS://b/x/"}, []string{"gcs"}},
		{Credential{ID: "new", Scope: "az://c/sub/"}, []string{"az"}},
		{Credential{ID: "new", Scope: "Az://c/sub/"}, []string{"az"}},
		{Credential{ID: "new", Scope: "HTTPS://h/data/"}, []string{"https"}},
		{Credential{ID: "new", Scope: "HtTpS://h/data/"}, []string{"https"}},
	}
	for _, tc := range cases {
		if got := Overlaps(creds, tc.c); !slices.Equal(got, tc.want) {
			t.Errorf("Overlaps(%q) = %v, want %v", tc.c.Scope, got, tc.want)
		}
	}
}

func TestURLsIn(t *testing.T) {
	cases := []struct {
		sql  string
		want []string
	}{
		{`SELECT * FROM 's3://b/x.parquet'`, []string{"s3://b/x.parquet"}},
		{`SELECT * FROM read_csv('https://h/it''s.csv') UNION SELECT * FROM 's3://b/x' UNION SELECT * FROM 'https://h/it''s.csv'`,
			[]string{"https://h/it's.csv", "s3://b/x"}},
		{`SELECT 'hello', 'data/local.csv', "s3://not-a-string" -- 's3://comment'`, nil},
		{`SELECT E'gs://b/a\'b'`, []string{"gs://b/a'b"}},
		{`SELECT * FROM 'AZ://c/x', 'abfss://c/y', 'r2://b/z', 'ftp://x'`, []string{"AZ://c/x", "abfss://c/y", "r2://b/z"}},
	}
	for _, tc := range cases {
		if got := URLsIn(db.DuckDB, tc.sql); !slices.Equal(got, tc.want) {
			t.Errorf("URLsIn(%q) = %q, want %q", tc.sql, got, tc.want)
		}
	}
}

func TestWriteTargets(t *testing.T) {
	cases := []struct {
		sql  string
		want []string
	}{
		{`COPY t TO 's3://b/out.parquet' (FORMAT parquet)`, []string{"s3://b/out.parquet"}},
		{`copy (SELECT * FROM 's3://b/in.csv') to 's3://b/it''s.csv'`, []string{"s3://b/it's.csv"}},
		{`COPY t FROM 's3://b/in.csv'`, nil},
		{`SELECT 's3://b/x' AS "to"`, nil},
		{`COPY t TO 'local.csv'; COPY u TO 'gs://g/u.csv'; SELECT 'to', 's3://b/z'`, []string{"gs://g/u.csv"}},
		// EXPORT DATABASE writes every table under its directory.
		{`EXPORT DATABASE 's3://b/backup/' (FORMAT parquet)`, []string{"s3://b/backup/"}},
		{`export   database 'gs://g/dump' (FORMAT csv, DELIMITER '|'); SELECT 's3://b/x'`, []string{"gs://g/dump"}},
		{`EXPORT DATABASE 'local_dir'`, nil},
		{`SELECT 1 AS export, 's3://b/x' AS database`, nil},
	}
	for _, tc := range cases {
		if got := WriteTargets(db.DuckDB, tc.sql); !slices.Equal(got, tc.want) {
			t.Errorf("WriteTargets(%q) = %q, want %q", tc.sql, got, tc.want)
		}
	}
}

func TestCloudStorageDollarQuotedAndSplitURLs(t *testing.T) {
	urlCases := []struct {
		sql  string
		want []string
	}{
		{`SELECT * FROM $$s3://prod-lake/a.parquet$$`, []string{"s3://prod-lake/a.parquet"}},
		{`SELECT * FROM $u$gs://prod-lake/b.csv$u$`, []string{"gs://prod-lake/b.csv"}},
		{"SELECT * FROM 's3://prod-'\n'lake/out.csv'", []string{"s3://prod-lake/out.csv"}},
		{"SELECT * FROM 's3://prod-' -- split\n'lake/out.csv'", []string{"s3://prod-lake/out.csv"}},
		{"SELECT * FROM 's3://' /* line1\nline2 */ 'prod-'\r'lake/out.csv'", []string{"s3://prod-lake/out.csv"}},
		{`SELECT 's3://prod-' 'lake/no-newline.csv'`, []string{"s3://prod-"}},
		{`SELECT 's3:' '//prod-lake/no-newline.csv'`, nil},
	}
	for _, tc := range urlCases {
		if got := URLsIn(db.DuckDB, tc.sql); !slices.Equal(got, tc.want) {
			t.Errorf("URLsIn(%q) = %q, want %q", tc.sql, got, tc.want)
		}
	}

	writeCases := []struct {
		sql  string
		want []string
	}{
		{`COPY t TO $$s3://prod-lake/out.parquet$$`, []string{"s3://prod-lake/out.parquet"}},
		{`COPY t TO $u$s3://prod-lake/out.csv$u$`, []string{"s3://prod-lake/out.csv"}},
		{`EXPORT DATABASE $$s3://prod-lake/backup/$$`, []string{"s3://prod-lake/backup/"}},
		{"COPY t TO 's3://prod-'\n'lake/out.csv'", []string{"s3://prod-lake/out.csv"}},
		{"COPY t TO 's3://prod-' -- comment\n'lake/out.csv' (FORMAT csv)", []string{"s3://prod-lake/out.csv"}},
		{"EXPORT DATABASE 's3://prod-'\n'lake/backup/' (FORMAT parquet)", []string{"s3://prod-lake/backup/"}},
		{`COPY to TO 's3://prod-lake/x.csv'`, []string{"s3://prod-lake/x.csv"}},
		{`COPY s.to TO 's3://prod-lake/x.csv'`, []string{"s3://prod-lake/x.csv"}},
		{`COPY c.s.to TO 's3://prod-lake/x.csv'`, []string{"s3://prod-lake/x.csv"}},
		{`COPY to (a, b) TO 's3://prod-lake/x.csv'`, []string{"s3://prod-lake/x.csv"}},
		{`COPY to FROM 's3://prod-lake/in.csv'`, nil},
		{`COPY s.to FROM 's3://prod-lake/in.csv'`, nil},
	}
	for _, tc := range writeCases {
		if got := WriteTargets(db.DuckDB, tc.sql); !slices.Equal(got, tc.want) {
			t.Errorf("WriteTargets(%q) = %q, want %q", tc.sql, got, tc.want)
		}
	}
}

func TestDisplayNameAndWithoutQuery(t *testing.T) {
	cases := []struct{ url, name, bare string }{
		{"s3://b/2026/*.parquet", "*.parquet", "s3://b/2026/*.parquet"},
		{"https://x/y.csv?sig=1", "y.csv", "https://x/y.csv"},
		{"https://x/dir/y.json#frag", "y.json", "https://x/dir/y.json"},
		{"s3://b/dir/", "dir", "s3://b/dir/"},
		{"s3://b", "b", "s3://b"},
		{"https://x/a.csv?x=1#f", "a.csv", "https://x/a.csv"},
	}
	for _, tc := range cases {
		if got := DisplayName(tc.url); got != tc.name {
			t.Errorf("DisplayName(%q) = %q, want %q", tc.url, got, tc.name)
		}
		if got := WithoutQuery(tc.url); got != tc.bare {
			t.Errorf("WithoutQuery(%q) = %q, want %q", tc.url, got, tc.bare)
		}
	}
}

func TestIsURLAndScheme(t *testing.T) {
	for _, s := range []string{"s3://b", "S3A://b", "s3n://b", "gs://b", "gcs://b", "r2://b", "az://c", "azure://c", "abfss://c", "http://h", "https://h"} {
		if !IsURL(s) {
			t.Errorf("IsURL(%q) = false", s)
		}
	}
	for _, s := range []string{"", "file.csv", "/tmp/x", "C:\\x", "ftp://h", "s3:/b", "://x"} {
		if IsURL(s) {
			t.Errorf("IsURL(%q) = true", s)
		}
	}
	if got := Scheme("HTTPS://h/x"); got != "https" {
		t.Errorf("Scheme = %q", got)
	}
}
