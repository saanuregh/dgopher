package redact

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode"
)

func TestRedactSecrets(t *testing.T) {
	t.Parallel()
	for in, secret := range map[string]string{
		"ALTER USER app WITH PASSWORD 'hunter2'":                                       "hunter2",
		"ALTER ROLE app PASSWORD = 'it''s secret'":                                     "secret",
		"create user u identified with mysql_native_password by 'pw9'":                 "pw9",
		"CREATE USER 'a'@'%' IDENTIFIED BY 's3cr''et'":                                 "s3cr",
		"CREATE USER x IDENTIFIED WITH sha256_password BY 'pw123'":                     "pw123",
		"AUTH default topsecret":                                                       "topsecret",
		"auth onlypass":                                                                "onlypass",
		"CONFIG SET requirepass newpass":                                               "newpass",
		"ACL SETUSER alice on >alicepw ~* +@all":                                       "alicepw",
		"MIGRATE host 6379 key 0 5000 AUTH2 user migratepw":                            "migratepw",
		"SET PASSWORD FOR 'app'@'%' = 'newpw1'":                                        "newpw1",
		"CREATE USER 'a'@'%' IDENTIFIED BY \"dq-secret\"":                              "dq-secret",
		"MIGRATE host 6379 \"\" 0 5000 AUTH migpw KEYS a b":                            "migpw",
		"HELLO 3 AUTH alice hellopw":                                                   "hellopw",
		"SELECT * FROM mysql('db:3306', 'shop', 'orders', 'root', 'chpw')":             "chpw",
		"SELECT * FROM s3('https://b.s3.amazonaws.com/x.csv', 'AKIAKEY', 'awssecret')": "awssecret",
		"SELECT dblink_connect('host=h user=u password=dbpw')":                         "dbpw",
		"ALTER ROLE app PASSWORD $$dollarpw$$":                                         "dollarpw",
	} {
		out := Secrets(in)
		if strings.Contains(out, secret) {
			t.Errorf("%q kept its secret: %q", in, out)
		}
	}
	if s := "SELECT 'set PASSWORD ''x''' FROM passwords WHERE id = 1"; Secrets(s) != s {
		t.Errorf("an ordinary query changed: %q", Secrets(s))
	}
}

func TestRedactRedisArgs(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		args   []string
		secret string
	}{
		{[]string{"CONFIG", "SET", "requirepass", "two words"}, "two words"},
		{[]string{"CONFIG", "SET", "maxmemory", "1gb", "requirepass", "secretA"}, "secretA"},
		{[]string{"ACL", "SETUSER", "bob", "on", ">pw with space"}, "pw with space"},
		{[]string{"HELLO", "3", "AUTH", "alice", "spaced pw"}, "spaced pw"},
		{[]string{"AUTH", "default", "pw"}, "pw"},
		{[]string{"MIGRATE", "h", "6379", "", "0", "5000", "AUTH", "migpw", "KEYS", "a"}, "migpw"},
	} {
		if out := Redis(c.args); strings.Contains(out, c.secret) {
			t.Errorf("%q kept its secret: %s", c.args, out)
		}
	}
	if out := Redis([]string{"CONFIG", "SET", "maxmemory", "1gb"}); !strings.Contains(out, "1gb") {
		t.Errorf("a setting that is no secret was hidden: %s", out)
	}
	for _, c := range []struct {
		args         []string
		secret, keep string
	}{
		{[]string{"SENTINEL", "SET", "mymaster", "auth-pass", "sentpw1"}, "sentpw1", "SENTINEL SET mymaster auth-pass"},
		{[]string{"SENTINEL", "SET", "mymaster", "quorum", "2", "auth-pass", "sentpw2"}, "sentpw2", "quorum 2 auth-pass"},
		{[]string{"SENTINEL", "CONFIG", "SET", "sentinel-pass", "sentpw3"}, "sentpw3", "SENTINEL CONFIG SET sentinel-pass"},
		{[]string{"ACL", "SETUSER", "bob", "on", "<rmpw44"}, "rmpw44", "ACL SETUSER bob on <"},
	} {
		out := Redis(c.args)
		if strings.Contains(out, c.secret) || !strings.Contains(out, c.keep) {
			t.Errorf("%q became %s", c.args, out)
		}
		text := Secrets(strings.Join(c.args, " "))
		if strings.Contains(text, c.secret) || !strings.Contains(text, c.keep) {
			t.Errorf("%q as text became %s", c.args, text)
		}
	}
	if out := Redis([]string{"SENTINEL", "SET", "mymaster", "quorum", "2"}); out != "SENTINEL SET mymaster quorum 2" {
		t.Errorf("a sentinel setting that is no secret was hidden: %s", out)
	}
	for _, c := range []struct{ line, secret string }{
		{`CONFIG SET requirepass "unclosed secret`, "unclosed secret"},
		{`CONFIG SET x requirepass "shifted secret`, "shifted secret"},
		{`SENTINEL SET mymaster x auth-pass "shifted sent`, "shifted sent"},
		{`ACL SETUSER bob on ">acl unclosed`, "acl unclosed"},
	} {
		if out := RedisLine(c.line); strings.Contains(out, c.secret) {
			t.Errorf("RedisLine(%q) kept secret: %q", c.line, out)
		}
	}
	if out := RedisError(
		"ERR invalid value mysecret42 for requirepass",
		"CONFIG SET requirepass mysecret42",
		[]string{"CONFIG", "SET", "requirepass", "mysecret42"},
	); strings.Contains(out, "mysecret42") {
		t.Errorf("RedisError kept secret: %q", out)
	}
}

// Secrets reads a Redis command written as text by the same rules Redis
// reads its arguments by: every secret setting, at any pair.
func TestSecretsRedisConfigSet(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ in, secret, keep string }{
		{"CONFIG SET tls-key-file-pass hunter22", "hunter22", "CONFIG SET tls-key-file-pass •••"},
		{"CONFIG SET tls-client-key-file-pass hunter22", "hunter22", "CONFIG SET tls-client-key-file-pass •••"},
		{"CONFIG SET maxmemory 1 requirepass hunter22", "hunter22", "CONFIG SET maxmemory 1 requirepass •••"},
		{`CONFIG SET requirepass "two words"`, "words", "CONFIG SET requirepass •••"},
		{`config set masterauth 'it is me'`, "it is me", "config set masterauth •••"},
		{"CONFIG SET maxmemory 1gb masteruser repl masterauth hunter22", "hunter22", "maxmemory 1gb masteruser ••• masterauth •••"},
		{"ERR in CONFIG SET maxmemory 1gb requirepass hunter22", "hunter22", "ERR in CONFIG SET maxmemory 1gb requirepass •••"},
		{`SENTINEL SET "my master" auth-pass hunter22`, "hunter22", `SENTINEL SET "my master" auth-pass •••`},
		{"SENTINEL CONFIG SET resolve-hostnames yes sentinel-pass hunter22", "hunter22", "resolve-hostnames yes sentinel-pass •••"},
		{"ACL SETUSER bob on #5e884898da28047151d0e56f8dc6292773603d0d6aabbdd62a11ef721d1542d8", "5e8848", "ACL SETUSER bob on #•••"},
		// A newline inside a command is a space.
		{"CONFIG SET\nrequirepass hunter22", "hunter22", "CONFIG SET\nrequirepass •••"},
		// Fields split as redis-cli splits them: \' inside single quotes,
		// and a quote that starts mid-word.
		{`CONFIG SET requirepass 'it\'s secret'`, "secret", "CONFIG SET requirepass •••"},
		{`CONFIG SET requirepass hunter"22 x"`, `x"`, "CONFIG SET requirepass •••"},
		// A command quoted inside a hidden value is hidden with it.
		{`SENTINEL SET m auth-pass "x config set requirepass y"`, "x config", "SENTINEL SET m auth-pass •••"},
	} {
		if out := Secrets(c.in); strings.Contains(out, c.secret) || !strings.Contains(out, c.keep) {
			t.Errorf("%q became %q", c.in, out)
		}
	}
	for _, s := range []string{
		"CONFIG SET maxmemory 1gb",
		"CONFIG GET requirepass",
		"SENTINEL SET mymaster quorum 2",
		"SELECT config, requirepass FROM settings",
		"UPDATE config SET name = 'requirepass', value = 'x'",
	} {
		if out := Secrets(s); out != s {
			t.Errorf("%q became %q", s, out)
		}
	}
}

func TestRedactMoreSQL(t *testing.T) {
	t.Parallel()
	for in, secret := range map[string]string{
		"CREATE SUBSCRIPTION s CONNECTION 'host=h dbname=d password=subpw' PUBLICATION p": "subpw",
		"CREATE SECRET (TYPE s3, KEY_ID 'AKIA', SECRET 'ducksecret')":                     "ducksecret",
		"ATTACH 'host=h password=attachpw' AS p (TYPE postgres)":                          "attachpw",
		"CHANGE REPLICATION SOURCE TO SOURCE_PASSWORD='replpw'":                           "replpw",
		"CHANGE MASTER TO MASTER_PASSWORD = 'mpw'":                                        "mpw",
		"ALTER USER u IDENTIFIED BY 'x' REPLACE 'oldpw'":                                  "oldpw",
		"SET PASSWORD = PASSWORD('fnpw')":                                                 "fnpw",
		"ALTER ROLE r PASSWORD U&'unipw'":                                                 "unipw",
	} {
		if out := Secrets(in); strings.Contains(out, secret) {
			t.Errorf("%q kept its secret: %s", in, out)
		}
	}
	cases := []struct{ in, secret, keep string }{
		// MySQL and ClickHouse read \' as a quote inside the string.
		{`CREATE USER u IDENTIFIED BY 'p\'ss w0rd' PASSWORD EXPIRE`, "w0rd", "PASSWORD EXPIRE"},
		{`CREATE USER u IDENTIFIED WITH sha256_password BY 'p\'ss w0rd' SETTINGS max_threads = 4`, "w0rd", "SETTINGS max_threads = 4"},
		{`ALTER USER u IDENTIFIED BY "p\"ss w0rd" ACCOUNT LOCK`, "w0rd", "ACCOUNT LOCK"},
		{`ATTACH 'postgres://u:urlpw77@h/db' AS p (TYPE postgres)`, "urlpw77", "AS p (TYPE postgres)"},
		{`CREATE SUBSCRIPTION s CONNECTION 'postgresql://rep:subpw99@h:5432/d' PUBLICATION p`, "subpw99", "PUBLICATION p"},
		{`SELECT 1 -- postgres://u:barepw1@h/db`, "barepw1", "SELECT 1 -- postgres://u:"},
		// A URL's password may hold /, @ or a space, unencoded.
		{`SELECT 1 -- postgres://u:sl/ashpw@h/db`, "ashpw", "@h/db"},
		{`ATTACH 'postgres://u:at@signpw@h/db' AS p`, "signpw", "@h/db' AS p"},
		{`ATTACH 'postgres://u:two wordpw@h/db' AS p`, "wordpw", "@h/db' AS p"},
		{`ATTACH 'host=h user=u passwd=passwd77' AS p (TYPE postgres)`, "passwd77", "AS p (TYPE postgres)"},
		{`CREATE SECRET az (TYPE azure, CONNECTION_STRING 'DefaultEndpointsProtocol=https;AccountName=acct;AccountKey=azkey123==;')`, "azkey123", "TYPE azure"},
		{`CREATE SECRET h (TYPE http, EXTRA_HTTP_HEADERS MAP {'Authorization': 'Bearer tok999'})`, "tok999", "TYPE http"},
		{`CREATE SECRET h (TYPE http, EXTRA_HTTP_HEADERS MAP {'X-Api-Key': 'apikey777'}, SCOPE 's3://b')`, "apikey777", "SCOPE 's3://b'"},
		{`SELECT * FROM read_csv('x.csv', headers = {'Authorization': 'Bearer tok888'})`, "tok888", "read_csv('x.csv'"},
		{`ATTACH 'md:my_db?motherduck_token=mdtok55' AS md`, "mdtok55", "AS md"},
		// Pre-signed URLs carry their signature in the query string.
		{`SELECT * FROM 'https://b.s3.amazonaws.com/x.csv?X-Amz-Credential=AKIA1%2F2026&X-Amz-Signature=amzsig4242'`, "amzsig4242", "SELECT * FROM"},
		{`SELECT * FROM 'https://b.s3.amazonaws.com/x.csv?X-Amz-Security-Token=amztok4343&X-Amz-Date=1'`, "amztok4343", "SELECT * FROM"},
		{`SELECT * FROM 'https://storage.googleapis.com/b/x.csv?X-Goog-Signature=googsig44'`, "googsig44", "SELECT * FROM"},
		{`SELECT * FROM 'https://acct.blob.core.windows.net/c/x.csv?sv=2022-11-02&sig=azsas4545%3D'`, "azsas4545", "SELECT * FROM"},
		{`ALTER ROLE "日本🙂" PASSWORD 'cafépw' VALID UNTIL 'infinity' -- é`, "cafépw", `ALTER ROLE "日本🙂" PASSWORD '•••' VALID UNTIL 'infinity' -- é`},
	}
	for _, engine := range []string{"MaterializedPostgreSQL", "MaterializedMySQL", "S3Queue", "AzureQueue",
		"icebergS3", "icebergAzure", "icebergHDFS", "icebergS3Cluster", "deltaLakeCluster", "hudiCluster",
		"ExternalDistributed", "ODBC", "JDBC"} {
		cases = append(cases, struct{ in, secret, keep string }{
			"CREATE TABLE t (id UInt64) ENGINE = " + engine + "('h:5432', 'db', 'u', 'engpw42')", "engpw42", "CREATE TABLE t (id UInt64) ENGINE = " + engine + "(",
		})
	}
	for _, c := range cases {
		if out := Secrets(c.in); strings.Contains(out, c.secret) || !strings.Contains(out, c.keep) {
			t.Errorf("%q became %s", c.in, out)
		}
	}
	for _, s := range []string{
		`SELECT 'C:\' AS p, 'it''s' FROM t WHERE x = 'y'`,
		`SELECT 'https://example.com:8080/a@b' AS link`,
		`SELECT 1 -- https://example.com:8080/a@b`,
		`SELECT 'https://example.com:8080 a@b' AS link`,
		`SELECT "connection_string", url FROM t`,
		`SELECT MAP {'a': 1} AS m`,
	} {
		if out := Secrets(s); out != s {
			t.Errorf("an ordinary query changed: %q became %q", s, out)
		}
	}
}

// A server's error may quote the statement's secret where a lexer would
// not find it.
func TestError(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ msg, stmt string }{
		{`Error 1064: You have an error in your SQL syntax near 'IDENTIFIED BY 's3cret' WITH' at line 1`, `CREATE USER u IDENTIFIED BY 's3cret' WITH`},
		{`syntax error at or near "PASSWORD 'it's me'"`, `ALTER USER u PASSWORD 'it''s me' x`},
		{`could not connect: password=hunter22 rejected`, `SELECT dblink_connect('host=h password=hunter22')`},
	} {
		got := Error(c.msg, c.stmt)
		for _, secret := range []string{"s3cret", "it's me", "hunter22"} {
			if strings.Contains(got, secret) {
				t.Errorf("%q kept %q", got, secret)
			}
		}
	}
	if got := Error("relation \"t\" does not exist", "SELECT * FROM t"); got != "relation \"t\" does not exist" {
		t.Errorf("an error without secrets changed: %q", got)
	}
	// MySQL quotes 80 characters near the error, cutting a long secret.
	long := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	msg := "Error 1064: near 'EXIST u IDENTIFIED BY '" + long[:57] + "' at line 1"
	if got := Error(msg, "CREATE USER IF NOT EXIST u IDENTIFIED BY '"+long+"'"); strings.Contains(got, long[:20]) {
		t.Errorf("the start of the secret was kept: %q", got)
	}
	// A connection string's password, quoted inside the string.
	if got := Error("password=hunter22 rejected", "SELECT dblink_connect('host=h password=''hunter22''')"); strings.Contains(got, "hunter22") {
		t.Errorf("kept the password: %q", got)
	}
	// The other arguments of a function taking credentials are not secrets.
	for msg, stmt := range map[string]string{
		"Table 'shop.orders' doesn't exist":  "SELECT * FROM mysql('db:3306', 'shop', 'orders', 'admin', 'pw')",
		"Cannot parse input (in CSV format)": "SELECT * FROM url('https://example.com/a.csv', 'CSV')",
	} {
		if got := Error(msg, stmt); got != msg {
			t.Errorf("%q became %q", msg, got)
		}
	}
	if got := Error("value >= 10 failed", "SELECT 1"); got != "value >= 10 failed" {
		t.Errorf("an operator was taken for an ACL password: %q", got)
	}
	for _, c := range []struct{ msg, stmt, secret, keep string }{
		{`Error 1064: near 'IDENTIFIED BY 'p\'ss w0rd' WITH' at line 1`, `CREATE USER u IDENTIFIED BY 'p\'ss w0rd' WITH`, "w0rd", "Error 1064: near"},
		{`Code: 62. DB::Exception: Syntax error at 'p'ss w0rd SETTING'`, `CREATE USER u IDENTIFIED WITH plaintext_password BY 'p\'ss w0rd' SETTING`, "w0rd", "Code: 62."},
		{`could not open postgres://u:urlpw77@h/db`, `ATTACH 'postgres://u:urlpw77@h/db' AS p`, "urlpw77", "could not open postgres://u:"},
		{`password "urlpw77" rejected`, `ATTACH 'postgres://u:urlpw77@h/db' AS p`, "urlpw77", "rejected"},
		{`could not connect to postgresql://admin:barepw88@db:5432`, `SELECT 1`, "barepw88", "@db:5432"},
		{`passwd=passwd77 rejected`, `ATTACH 'host=h passwd=passwd77' AS p`, "passwd77", "rejected"},
		{`invalid key azkey123== for acct`, `CREATE SECRET az (TYPE azure, CONNECTION_STRING 'AccountName=acct;AccountKey=azkey123==;')`, "azkey123", "for acct"},
		{`HTTP 401 with Bearer tok99999`, `CREATE SECRET h (TYPE http, EXTRA_HTTP_HEADERS MAP {'Authorization': 'Bearer tok99999'})`, "tok99999", "HTTP 401"},
		{`HTTP 403 with key apikey777`, `CREATE SECRET h (TYPE http, EXTRA_HTTP_HEADERS MAP {'X-Api-Key': 'apikey777'})`, "apikey777", "HTTP 403"},
		{`invalid token mdtok5555`, `ATTACH 'md:my_db?motherduck_token=mdtok5555'`, "mdtok5555", "invalid token"},
		{`Code: 36. DB::Exception: in MaterializedPostgreSQL('h:5432', 'db', 'u', 'engpw42')`, `CREATE TABLE t ENGINE = MaterializedPostgreSQL('h:5432', 'db', 'u', 'engpw42')`, "engpw42", "Code: 36."},
		{`ERR wrong number of arguments in SENTINEL SET mymaster auth-pass sentpw1`, `SENTINEL SET mymaster auth-pass sentpw1`, "sentpw1", "auth-pass"},
		{`ERR in SENTINEL CONFIG SET sentinel-pass sentpw3`, `SENTINEL CONFIG SET sentinel-pass sentpw3`, "sentpw3", "sentinel-pass"},
		{`ERR Error in ACL SETUSER modifier '<rmpw44': Syntax error`, `ACL SETUSER bob <rmpw44`, "rmpw44", "Syntax error"},
	} {
		if got := Error(c.msg, c.stmt); strings.Contains(got, c.secret) || !strings.Contains(got, c.keep) {
			t.Errorf("%q became %q", c.msg, got)
		}
	}
}

// A successful statement has no error to hide secrets in.
func TestErrorEmpty(t *testing.T) {
	t.Parallel()
	if got := Error("", "ALTER USER app WITH PASSWORD 'hunter2'"); got != "" {
		t.Errorf("an empty error became %q", got)
	}
}

// (?i) folds ſ to s and K (Kelvin) to k: the word checks before the
// expressions must not skip them.
func TestSecretsFoldedLetters(t *testing.T) {
	t.Parallel()
	for in, secret := range map[string]string{
		"SELECT 'host=h paſsword=foldpw1'":             "foldpw1",
		"SELECT 'md:db?motherducK_token=foldpw2'":      "foldpw2",
		"SELECT 'postgres://u:foldpw4@h/db' -- paſswd": "foldpw4",
	} {
		if out := Secrets(in); strings.Contains(out, secret) {
			t.Errorf("%q kept %q: %q", in, secret, out)
		}
	}
}

func largeInsert() string {
	var b strings.Builder
	b.WriteString("INSERT INTO customers (id, name, email, note) VALUES ")
	for i := 0; b.Len() < 600_000; i++ {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "(%d, 'Customer %d', 'customer%d@example.com', 'a note about customer %d that is long enough')", i, i, i, i)
	}
	return b.String()
}

func BenchmarkSecretsLargeInsert(b *testing.B) {
	s := largeInsert()
	b.ReportAllocs()
	for b.Loop() {
		Secrets(s)
	}
}

// repeatedConfigWord is a one-line INSERT of about size bytes whose rows
// each hold the word config.
func repeatedConfigWord(size int) string {
	var b strings.Builder
	b.WriteString("INSERT INTO settings (name, value) VALUES ")
	for i := 0; b.Len() < size; i++ {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString("('config','v')")
	}
	return b.String()
}

func BenchmarkSecretsRepeatedConfigWord(b *testing.B) {
	for _, size := range []int{68 << 10, 136 << 10} {
		s := repeatedConfigWord(size)
		b.Run(fmt.Sprintf("%dKB", size>>10), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				Secrets(s)
			}
		})
	}
}

// The text is read once, not once per word config: a quadratic walk took
// seconds here, far over the bound even on a slow runner.
func TestSecretsRepeatedConfigWordIsFast(t *testing.T) {
	t.Parallel()
	s := repeatedConfigWord(136 << 10)
	start := time.Now()
	Secrets(s)
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("Secrets took %v on %d bytes", took, len(s))
	}
}

// SQL Server's procedures that take a password among their strings have
// all their strings cut, to the end of the statement.
func TestRedactSQLServerProcedures(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ in, secret, keep string }{
		{"EXEC sp_addlinkedsrvlogin @rmtsrvname = N'srv', @useself = 'FALSE', @locallogin = NULL, @rmtuser = N'u', @rmtpassword = N'linkpw1'", "linkpw1", "EXEC sp_addlinkedsrvlogin @rmtsrvname = "},
		{"EXEC sp_password 'oldpw22', 'newpw33', 'sa'", "newpw33", "EXEC sp_password"},
		{"exec sys.sp_password @old = NULL, @new = N'newpw44', @loginame = N'u'", "newpw44", "exec sys.sp_password @old = NULL"},
		{"EXECUTE master.dbo.sp_addlogin N'u', N'loginpw5'; SELECT 'kept'", "loginpw5", "SELECT 'kept'"},
		{"EXEC sp_setapprole 'app', 'rolepw66'", "rolepw66", "EXEC sp_setapprole"},
		{"EXEC sp_addapprole 'app', 'rolepw77'", "rolepw77", "EXEC sp_addapprole"},
		{"EXEC sp_change_users_login 'Auto_Fix', 'u', NULL, 'fixpw88'", "fixpw88", "EXEC sp_change_users_login"},
		{"sp_password NULL, 'barepw99'", "barepw99", "sp_password NULL"},
		{"CREATE CREDENTIAL c WITH IDENTITY = 'u', SECRET = 'credpw12'", "credpw12", "CREATE CREDENTIAL c"},
	} {
		if out := Secrets(c.in); strings.Contains(out, c.secret) || !strings.Contains(out, c.keep) {
			t.Errorf("%q became %s", c.in, out)
		}
	}
	if s := "EXEC sp_helplogins 'sa'"; Secrets(s) != s {
		t.Errorf("an ordinary call changed: %s", Secrets(s))
	}
}

// Oracle's passwords may be bare words after IDENTIFIED BY and REPLACE.
func TestRedactOracle(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ in, secret, keep string }{
		{"CREATE USER scott IDENTIFIED BY tiger", "tiger", "CREATE USER scott IDENTIFIED BY"},
		{"ALTER USER scott IDENTIFIED BY Tiger123 REPLACE oldpw", "oldpw", "ALTER USER scott IDENTIFIED BY"},
		{"ALTER USER scott IDENTIFIED BY Tiger123 REPLACE oldpw", "Tiger123", "REPLACE"},
		{"CREATE DATABASE LINK l CONNECT TO u IDENTIFIED BY secret USING 'x'", "secret", "USING 'x'"},
		{`CREATE USER scott IDENTIFIED BY "pa ss"`, "pa ss", "CREATE USER scott"},
		{"create user scott identified by tiger default tablespace users quota 10m on users", "tiger", "default tablespace users"},
		{"ALTER USER scott IDENTIFIED BY VALUES 'S:ABCDEF0123'", "ABCDEF0123", "IDENTIFIED BY VALUES"},
		{"CREATE USER u IDENTIFIED BY q'[my pw]'", "my pw", "CREATE USER u"},
		{"CREATE USER u IDENTIFIED BY PASSWORD '*hashpw1'", "hashpw1", "IDENTIFIED BY PASSWORD"},
		{"SET ROLE r IDENTIFIED BY rolepw2", "rolepw2", "SET ROLE r"},
	} {
		if out := Secrets(c.in); strings.Contains(out, c.secret) || !strings.Contains(out, c.keep) {
			t.Errorf("%q became %s", c.in, out)
		}
	}
	for _, s := range []string{
		"CREATE USER ops$scott IDENTIFIED EXTERNALLY",
		"CREATE USER g IDENTIFIED GLOBALLY AS 'CN=g,O=example'",
		"CREATE USER u IDENTIFIED BY RANDOM PASSWORD",
		"CREATE USER u IDENTIFIED WITH caching_sha2_password BY RANDOM PASSWORD",
		"CREATE USER u IDENTIFIED EXTERNALLY; SELECT * FROM t ORDER BY name",
		"SELECT name FROM t GROUP BY name ORDER BY name",
		"ADMINISTER KEY MANAGEMENT SET KEYSTORE OPEN IDENTIFIED BY EXTERNAL STORE",
	} {
		if out := Secrets(s); out != s {
			t.Errorf("%q changed: %s", s, out)
		}
	}
	if got := Error("ORA-01017: invalid credential tiger99", "CREATE USER scott IDENTIFIED BY tiger99"); strings.Contains(got, "tiger99") {
		t.Errorf("the error kept the password: %s", got)
	}
}

func TestRedactUnquotedSecrets(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ in, want string }{
		{"GET https://b.s3.amazonaws.com/x.csv?X-Amz-Signature=abc&foo=bar", "GET https://b.s3.amazonaws.com/x.csv?X-Amz-Signature=•••&foo=bar"},
		{"open md:my_db?motherduck_token=tok&a=1", "open md:my_db?motherduck_token=•••&a=1"},
		{"DefaultEndpointsProtocol=https;AccountKey=secret;EndpointSuffix=core.windows.net", "DefaultEndpointsProtocol=https;AccountKey=•••;EndpointSuffix=core.windows.net"},
		{"Authorization: Bearer tok123", "Authorization: Bearer •••"},
		{`host=h pwd="secret"`, `host=h pwd="•••"`},
		{"https://acct.blob.core.windows.net/c/f?sv=2020&sig=sas99&se=2026", "https://acct.blob.core.windows.net/c/f?sv=2020&sig=•••&se=2026"},
		{"SELECT * FROM events WHERE sig = 42", "SELECT * FROM events WHERE sig = 42"},
		{"the bearer of news", "the bearer of news"},
	} {
		if got := Secrets(c.in); got != c.want {
			t.Errorf("Secrets(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if got := Error("bad signature sig9", "SELECT * FROM 'https://b.s3.amazonaws.com/x.csv?X-Amz-Signature=sig9&X-Amz-Date=2026'"); strings.Contains(got, "sig9") {
		t.Errorf("Error kept short signature before &: %q", got)
	}
}

func TestMayContainSQLSecretCoversAllTriggers(t *testing.T) {
	t.Parallel()
	// Every credential function (when '(' is present) and every credential
	// procedure must pass the fast-path guard regardless of casing.
	for fn := range credentialFunctions {
		if !mayContainSQLSecret("SELECT * FROM " + strings.ToUpper(fn) + "('a', 'b')") {
			t.Errorf("mayContainSQLSecret missed credentialFunction %q", fn)
		}
	}
	for proc := range credentialProcedures {
		if !mayContainSQLSecret("EXEC " + strings.ToUpper(proc) + " 'a', 'b'") {
			t.Errorf("mayContainSQLSecret missed credentialProcedure %q", proc)
		}
	}
	for _, kw := range append([]string{
		"PASSWORD", "MY_PASSWORD", "SECRET", "CLIENT_SECRET", "TOKEN", "SESSION_TOKEN",
		"ACCESS_KEY", "AWS_ACCESS_KEY", "CONNECTION_STRING", "EXTRA_HTTP_HEADERS",
		"IDENTIFIED", "Bearer tok",
	}, connPasswordHints...) {
		if !mayContainSQLSecret("SELECT " + strings.ToUpper(kw)) {
			t.Errorf("mayContainSQLSecret missed trigger %q", kw)
		}
	}
	// Verify every non-ASCII Unicode rune whose case folding reaches ASCII is
	// caught by mayContainSQLSecret (preventing Unicode case-fold bypasses).
	for r := rune(0x80); r <= unicode.MaxRune; r++ {
		if !unicode.IsPrint(r) && !unicode.IsLetter(r) {
			continue
		}
		if unicode.ToUpper(r) < 0x80 || unicode.ToLower(r) < 0x80 {
			if !mayContainSQLSecret("SELECT " + string(r) + "x") {
				t.Errorf("mayContainSQLSecret missed ASCII-folding rune U+%04X (%q)", r, r)
			}
		}
	}
	// Ordinary clean SQL (ASCII and normal UTF-8) takes the fast path.
	for _, clean := range []string{
		"SELECT id, name, status FROM orders WHERE customer_id = 42 ORDER BY id LIMIT 100",
		"SELECT COALESCE(a, 0), COUNT(*) FROM 'café' WHERE label = '日本語'",
		"INSERT INTO items (id, title) VALUES (1, 'hello'), (2, 'world')",
	} {
		if mayContainSQLSecret(clean) {
			t.Errorf("mayContainSQLSecret false-positive on clean SQL: %q", clean)
		}
	}
}
