package db

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
)

// postgresSessionsQuery lists the client sessions but the app's own.
const postgresSessionsQuery = `SELECT pid, usename AS "user", datname AS database, application_name AS application, client_addr::text AS client,
  state, date_trunc('second', now() - query_start)::text AS running_for, wait_event_type AS waiting_on, left(query, 400) AS query
FROM pg_stat_activity WHERE pid <> pg_backend_pid() AND backend_type = 'client backend'
ORDER BY state = 'active' DESC, query_start NULLS LAST`

func (postgresEngine) ActivityPages() []ActivityPage {
	return []ActivityPage{{
		Name: "Sessions", Live: true, Stop: sessionStatement(postgresStopQuery), Kill: sessionStatement(postgresEndSession),
		Query: postgresSessionsQuery,
	}, {
		Name: "Locks", Live: true, Stop: sessionStatement(postgresStopQuery), Kill: sessionStatement(postgresEndSession),
		Query: `SELECT l.pid, a.usename AS "user", l.locktype AS lock_type,
  coalesce(l.relation::regclass::text, l.transactionid::text, l.virtualxid) AS object, l.mode, l.granted,
  array_to_string(pg_blocking_pids(l.pid), ', ') AS waits_for, date_trunc('second', now() - a.xact_start)::text AS transaction_for,
  left(a.query, 300) AS query
FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
WHERE l.pid <> pg_backend_pid() AND a.backend_type = 'client backend' AND l.locktype <> 'virtualxid'
ORDER BY l.granted, a.xact_start`,
	}, {
		Name: "Statistics",
		Query: `SELECT left(query, 400) AS query, calls, round(total_exec_time::numeric, 1) AS total_ms, round(mean_exec_time::numeric, 2) AS mean_ms,
  round(max_exec_time::numeric, 1) AS max_ms, rows, shared_blks_hit + shared_blks_read AS blocks
FROM pg_stat_statements ORDER BY total_exec_time DESC LIMIT 500`,
		Hint: "These come from the pg_stat_statements extension: add it to shared_preload_libraries, restart the server, and run CREATE EXTENSION pg_stat_statements.",
	}}
}

func (postgresEngine) ListAccounts(ctx context.Context, q Querier) ([]Account, error) {
	return listPostgresAccounts(ctx, q, "r.rolname !~ '^pg_'")
}

// listPostgresAccounts lists the roles of pg_roles that which keeps.
func listPostgresAccounts(ctx context.Context, q Querier, which string) ([]Account, error) {
	return scanAll(ctx, q, `SELECT r.rolname, r.rolcanlogin, r.rolsuper, r.rolcreatedb, r.rolcreaterole, r.rolreplication, r.rolbypassrls,
  r.rolconnlimit, coalesce(r.rolvaliduntil::text, ''),
  coalesce((SELECT string_agg(b.rolname, chr(31) ORDER BY b.rolname) FROM pg_auth_members m JOIN pg_roles b ON b.oid = m.roleid WHERE m.member = r.oid), '')
FROM pg_roles r WHERE `+which+` ORDER BY r.rolname`, nil, func(scan func(...any) error) (Account, error) {
		var a Account
		var login, super, createDB, createRole, replication, bypass bool
		var limit int
		var until, member string
		if err := scan(&a.Name, &login, &super, &createDB, &createRole, &replication, &bypass, &limit, &until, &member); err != nil {
			return a, err
		}
		a.Role = !login
		for _, f := range []struct {
			on   bool
			what string
		}{{login, "can log in"}, {super, "superuser"}, {createDB, "creates databases"}, {createRole, "creates roles"},
			{replication, "replication"}, {bypass, "bypasses row security"}} {
			if f.on {
				a.Attributes = append(a.Attributes, f.what)
			}
		}
		if limit >= 0 {
			a.Attributes = append(a.Attributes, fmt.Sprintf("at most %d connections", limit))
		}
		if until != "" {
			a.Attributes = append(a.Attributes, "password valid until "+until)
		}
		a.MemberOf = splitList(member)
		return a, nil
	})
}

func (postgresEngine) AccountPrivileges(ctx context.Context, q Querier, a Account) ([]Privilege, error) {
	d := postgresDialect{}
	account := d.Quote(a.Name)
	out, err := scanAll(ctx, q, `SELECT kind, name, string_agg(privilege_type, ', ' ORDER BY privilege_type) FROM (
  SELECT 'TABLE' AS kind, quote_ident(n.nspname) || '.' || quote_ident(c.relname) AS name, x.privilege_type, x.grantee
  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace CROSS JOIN LATERAL aclexplode(c.relacl) x
  WHERE c.relkind IN ('r', 'v', 'm', 'p', 'f')
  UNION ALL
  SELECT 'SCHEMA', quote_ident(n.nspname), x.privilege_type, x.grantee FROM pg_namespace n CROSS JOIN LATERAL aclexplode(n.nspacl) x
  UNION ALL
  SELECT 'DATABASE', quote_ident(d.datname), x.privilege_type, x.grantee FROM pg_database d CROSS JOIN LATERAL aclexplode(d.datacl) x
) p JOIN pg_roles r ON r.oid = p.grantee WHERE r.rolname = $1
GROUP BY kind, name ORDER BY kind = 'TABLE', kind, name`, []any{a.Name}, func(scan func(...any) error) (Privilege, error) {
		var kind, name, privs string
		if err := scan(&kind, &name, &privs); err != nil {
			return Privilege{}, err
		}
		return Privilege{Text: privs + " on " + strings.ToLower(kind) + " " + name,
			Revoke: "REVOKE " + privs + " ON " + kind + " " + name + " FROM " + account}, nil
	})
	if err != nil {
		return nil, err
	}
	return append(out, roleMemberships(d, a)...), nil
}

// roleMemberships are the roles an account of PostgreSQL's family is a
// member of, as privileges revoked by REVOKE role FROM account.
func roleMemberships(d Dialect, a Account) []Privilege {
	var out []Privilege
	for _, role := range a.MemberOf {
		out = append(out, Privilege{Text: "member of " + role, Revoke: "REVOKE " + d.Quote(role) + " FROM " + d.Quote(a.Name)})
	}
	return out
}

func (postgresEngine) accountName(a Account) string { return postgresDialect{}.Quote(a.Name) }

func (postgresEngine) CreateAccountSQL(n NewAccount) (string, error) {
	name := postgresDialect{}.Quote(n.Name)
	if n.Role {
		return createRoleSQL(name), nil
	}
	sql := "CREATE ROLE " + name + " WITH LOGIN"
	if n.CreateDB {
		sql += " CREATEDB"
	}
	if n.CreateRole {
		sql += " CREATEROLE"
	}
	if n.Password == "" {
		return sql, nil
	}
	pw, err := postgresPassword(n.Password)
	return sql + " PASSWORD " + pw, err
}

func (postgresEngine) PasswordSQL(a Account, password string) (string, error) {
	pw, err := postgresPassword(password)
	return "ALTER ROLE " + postgresDialect{}.Quote(a.Name) + " WITH PASSWORD " + pw, err
}

// A PostgreSQL role cannot be dropped while it owns objects or holds
// privileges: what it owns in the database passes to the user dropping
// it, never dropped, then its privileges are revoked. Those of other
// databases stay, and the DROP says where.
func (postgresEngine) DropAccountSQL(a Account) []string {
	name := postgresDialect{}.Quote(a.Name)
	return []string{"REASSIGN OWNED BY " + name + " TO CURRENT_USER", "DROP OWNED BY " + name, "DROP ROLE " + name}
}

// On PostgreSQL a schema's tables are reached only through the schema,
// whose USAGE is granted too.
func (postgresEngine) GrantSQL(privileges []string, schema, table string, a Account) ([]string, error) {
	if err := grantError(privileges, schema); err != nil {
		return nil, err
	}
	d := postgresDialect{}
	privs, name := strings.Join(privileges, ", "), d.Quote(a.Name)
	on := "ALL TABLES IN SCHEMA " + d.Quote(schema)
	if table != "" {
		on = "TABLE " + QualifiedName(d, schema, table)
	}
	return []string{"GRANT USAGE ON SCHEMA " + d.Quote(schema) + " TO " + name, "GRANT " + privs + " ON " + on + " TO " + name}, nil
}

func (postgresEngine) GrantRoleSQL(d Dialect, role, a Account) string {
	return grantRoleSQL(d, role, a)
}

func (postgresEngine) Privileges() []string { return standardPrivileges() }

func (postgresEngine) AccountForm() AccountFormFields {
	return AccountFormFields{CreateOptions: true, GrantTargetLabel: "Schema",
		PrivilegesNote: "Those on the database's own tables and schemas, and on its databases."}
}

// postgresPassword writes a password for PostgreSQL's CREATE or ALTER
// ROLE: hashed here as SCRAM-SHA-256, as psql's \password does, so that
// the password itself never reaches the server or its log. PostgreSQL
// normalizes a password of other than ASCII (SASLprep) before hashing it;
// such a password goes as it is, for the server to.
func postgresPassword(password string) (string, error) {
	for i := 0; i < len(password); i++ {
		if password[i] >= 0x80 {
			return Literal(Postgres, password), nil
		}
	}
	verifier, err := scramVerifier(password, nil)
	if err != nil {
		return "", err
	}
	return Literal(Postgres, verifier), nil
}

// scramIterations is how many times PostgreSQL's SCRAM-SHA-256 hashes a
// password, as its default.
const scramIterations = 4096

// scramVerifier is the SCRAM-SHA-256 verifier PostgreSQL keeps for a
// password: SCRAM-SHA-256$iterations:salt$StoredKey:ServerKey (RFC 5802),
// with a new random salt when salt is nil.
func scramVerifier(password string, salt []byte) (string, error) {
	if salt == nil {
		salt = make([]byte, 16)
		if _, err := rand.Read(salt); err != nil {
			return "", err
		}
	}
	salted, err := pbkdf2.Key(sha256.New, password, salt, scramIterations, sha256.Size)
	if err != nil {
		return "", err
	}
	mac := func(key []byte, msg string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(msg))
		return h.Sum(nil)
	}
	stored := sha256.Sum256(mac(salted, "Client Key"))
	b64 := base64.StdEncoding.EncodeToString
	return "SCRAM-SHA-256$" + strconv.Itoa(scramIterations) + ":" + b64(salt) + "$" + b64(stored[:]) + ":" + b64(mac(salted, "Server Key")), nil
}
