package db

import (
	"cmp"
	"context"
	"database/sql"
	"regexp"
	"slices"
	"strings"

	"dgopher/internal/sqltext"
)

// timescaledbEngine is TimescaleDB: PostgreSQL's rules but for its name, how it is
// reached by default, and what its extension does otherwise.
type timescaledbEngine struct{ postgresEngine }

var _ SQLRules = timescaledbEngine{}

// timescaleChunk matches the name of a chunk of a hypertable, or of its
// compressed rows.
var timescaleChunk = regexp.MustCompile(`^(?:compress)?_hyper_\d+_\d+_chunk$`)

// advisePlanStep advises as PostgreSQL, but offers an index on a chunk
// only on its hypertable, which the plan does not name: indexParentsSQL
// finds it.
func (timescaledbEngine) advisePlanStep(n *PlanNode, add func(n *PlanNode, format string, args ...any) *Advice) {
	postgresAdvisePlanStep(timescaledbDialect{}, n, func(at *PlanNode, format string, args ...any) *Advice {
		a := add(at, format, args...)
		a.parentOnly = timescaleChunk.MatchString(at.Prop("Relation Name"))
		return a
	})
}

// indexParentsSQL finds a partition's table as PostgreSQL does, and a
// chunk's hypertable, which the chunk inherits from.
func (timescaledbEngine) indexParentsSQL(tables [][2]string) (string, []any) {
	return postgresIndexParentsSQL(tables, `c.relname ~ '^_hyper_[0-9]+_[0-9]+_chunk$'`)
}

func (timescaledbEngine) Engine() Engine       { return TimescaleDB }
func (timescaledbEngine) dialect() Dialect     { return timescaledbDialect{} }
func (timescaledbEngine) Label() string        { return "TimescaleDB" }
func (timescaledbEngine) Base() Engine         { return Postgres }
func (timescaledbEngine) ColorHex() string     { return "#3fa34d" }
func (timescaledbEngine) Mark() string         { return "TS" }
func (timescaledbEngine) DefaultPort() int     { return 5432 }
func (timescaledbEngine) DefaultUser() string  { return "postgres" }
func (timescaledbEngine) urlSchemes() []string { return []string{"timescaledb"} }

// containerImage: Timescale's images take the PostgreSQL image's keys
// (https://github.com/timescale/timescaledb-docker-ha).
func (t timescaledbEngine) containerImage() containerImage {
	img := t.postgresEngine.containerImage()
	img.repos = []string{"timescale/timescaledb", "timescale/timescaledb-ha"}
	return img
}

func (timescaledbEngine) CreateFile(context.Context, string) error { return noFileError(TimescaleDB) }

// identify keeps a TimescaleDB connection TimescaleDB on a database that
// has not created the extension, when the server has it to create: the
// extension belongs to each database, the server stays TimescaleDB's.
func (timescaledbEngine) identify(ctx context.Context, q *sql.DB) (Engine, string, error) {
	e, v, err := identifyPostgresFamily(ctx, q)
	if err != nil || e != Postgres {
		return e, v, err
	}
	var available sql.NullString
	_ = q.QueryRowContext(ctx, `SELECT default_version FROM pg_available_extensions WHERE name = 'timescaledb'`).Scan(&available)
	if available.Valid {
		return TimescaleDB, available.String, nil
	}
	return e, v, nil
}

// Search: PostgreSQL's, but in TimescaleDB's own schemas, where its
// chunks and views are.
func (timescaledbEngine) Search(ctx context.Context, d *DB, text string, definitions bool) ([]SearchHit, bool, error) {
	text = strings.ToLower(text)
	return searchWith(ctx, d, text, postgresSearch+timescaleOwnSchemasFilter("s"), []any{text, definitions})
}

// timescaleOutsideCalls are TimescaleDB's routines that refuse a
// transaction wherever a statement calls them; run_job for the jobs that
// commit as they go, as refresh and compression policies.
var timescaleOutsideCalls = []string{"REFRESH_CONTINUOUS_AGGREGATE", "MERGE_CHUNKS_CONCURRENTLY", "RUN_JOB", "REORDER_CHUNK", "MOVE_CHUNK"}

// OutsideTransaction: PostgreSQL's, a call of timescaleOutsideCalls, by a
// quoted name too, a continuous aggregate made with its data, which
// refreshes it, and an index made a transaction a chunk
// (timescaledb.transaction_per_chunk): TimescaleDB refuses them in a
// transaction.
func (t timescaledbEngine) OutsideTransaction(sql string) bool {
	var toks []sqltext.Token
	for _, tok := range sqltext.Tokenize(sql, sqltext.Postgres) {
		if tok.Kind != sqltext.Whitespace && tok.Kind != sqltext.Comment {
			toks = append(toks, tok)
		}
	}
	name := func(i int) string {
		if i >= len(toks) || !sqltext.IsName(toks[i]) && toks[i].Kind != sqltext.Keyword {
			return ""
		}
		return strings.ToUpper(sqltext.DecodeQuoted(toks[i].Text, sqltext.Postgres))
	}
	for i := range toks {
		if i+1 < len(toks) && toks[i+1].Text == "(" && slices.Contains(timescaleOutsideCalls, name(i)) {
			return true
		}
	}
	words := nameWords(sql, sqltext.Postgres)
	if wordAt(words, 0) == "CREATE" {
		as := slices.Index(words, "AS")
		n := len(words)
		noData := n >= 3 && words[n-3] == "WITH" && words[n-2] == "NO" && words[n-1] == "DATA"
		if wordAt(words, 1) == "MATERIALIZED" && as > 0 && slices.Contains(words[:as], "CONTINUOUS") && !noData {
			return true
		}
		if slices.Contains(words[:min(3, n)], "INDEX") {
			for i := range toks {
				option, value := name(i), i+1
				if option == "TIMESCALEDB" && i+2 < len(toks) && toks[i+1].Text == "." {
					option, value = option+"."+name(i+2), i+3
				}
				if option != "TIMESCALEDB.TRANSACTION_PER_CHUNK" {
					continue
				}
				if value+1 < len(toks) && toks[value].Text == "=" {
					return !falseWord(strings.ToLower(sqltext.DecodeQuoted(toks[value+1].Text, sqltext.Postgres)))
				}
				return true
			}
		}
	}
	return t.postgresEngine.OutsideTransaction(sql)
}

// falseWord reports whether PostgreSQL reads v as false, as an option's
// value: false, off, no, 0, or the start of false or no.
func falseWord(v string) bool {
	return v == "0" || v == "of" || v == "off" || v != "" && (strings.HasPrefix("false", v) || strings.HasPrefix("no", v))
}

// parsePlan reads PostgreSQL's JSON, and a filter run as chunks
// decompress the detail of a step that has no other.
func (timescaledbEngine) parsePlan(_ []string, rows [][]any) (*Plan, bool) {
	p, ok := parsePostgresPlan(planText(rows))
	if !ok {
		return p, ok
	}
	p.Root.Walk(func(n *PlanNode, _ int) {
		if v := n.Prop("Vectorized Filter"); n.Detail == "" && v != "" {
			n.Detail = "Vectorized Filter: " + v
		}
	})
	return p, true
}

// scansOf reads TimescaleDB's plan, whose chunks a hypertable's scan
// reads each are scans of their own, as PostgreSQL's.
func (timescaledbEngine) scansOf(names [][]string, rows [][][]any) []Scan {
	return planScans(TimescaleDB, names, rows, postgresScan)
}

// ActivityPages: PostgreSQL's, and the database's jobs: TimescaleDB's
// policies and those added with add_job.
func (t timescaledbEngine) ActivityPages() []ActivityPage {
	return append(t.postgresEngine.ActivityPages(), ActivityPage{
		Name: "Jobs",
		Query: `SELECT j.job_id AS job, j.application_name AS name,
  CASE WHEN j.on_name IS NULL THEN '' ELSE format('%I.%I', j.on_schema, j.on_name) END AS "on",
  j.schedule_interval::text AS every, j.scheduled, s.job_status AS status, s.last_run_status AS last_run,
  date_trunc('second', s.last_run_started_at)::text AS last_started, s.last_run_duration::text AS took,
  date_trunc('second', s.next_start)::text AS next_start, s.total_runs AS runs, s.total_failures AS failures, j.config::text AS config
FROM ` + timescaleJobs + ` LEFT JOIN timescaledb_information.job_stats s ON s.job_id = j.job_id
ORDER BY j.job_id`,
		Hint: "Jobs come from timescaledb_information.jobs and job_stats, of this database, which needs the TimescaleDB extension created. In an editor, SELECT alter_job(job, scheduled => false) pauses one and CALL run_job(job) runs it now.",
	})
}

// PlanRestore: pg_restore in one transaction, as PostgreSQL's, with
// TimescaleDB told a restore runs, between timescaledb_pre_restore(),
// which also stops the database's jobs, and timescaledb_post_restore(),
// where the database has the extension; should the latter fail, what the
// former did is undone by its parts.
func (timescaledbEngine) PlanRestore(ctx context.Context, d *DB, database, path string, _ bool) (ToolRun, error) {
	run, err := postgresTool(ctx, d, "pg_restore", database)
	if err != nil {
		return run, err
	}
	run.Argv = append(run.Argv, "--verbose", "--single-transaction", "--exit-on-error", "--", path)
	// The restore's own session restores, where the database had not
	// created the extension before.
	run.Env = append(run.Env, "PGOPTIONS=-c timescaledb.restoring=on")
	run.Before = []RunStep{{SQL: timescaleRestoreStep("timescaledb_pre_restore"),
		Needs: "Restoring into a TimescaleDB database needs a superuser: timescaledb_pre_restore() sets timescaledb.restoring on the database and stops its background workers, which TimescaleDB lets only a superuser do"}}
	run.After = []RunStep{{SQL: timescaleRestoreStep("timescaledb_post_restore")}}
	run.Undo = []RunStep{{SQL: "ALTER DATABASE " + quoteDouble(cmp.Or(database, d.Config.Database)) + " RESET timescaledb.restoring"},
		{SQL: "SELECT _timescaledb_functions.restart_background_workers()"}}
	return run, nil
}

// timescaleRestoreStep calls TimescaleDB's function fn, of the
// extension's schema, where the database has the extension.
func timescaleRestoreStep(fn string) string {
	return `DO $$DECLARE s name := (` + timescaleExtensionQuery + `); BEGIN
  IF s IS NOT NULL THEN EXECUTE format('SELECT %I.` + fn + `()', s); END IF;
END$$`
}

// BackupChoices: no Clean, which would drop the extension, refused while
// compressed chunks exist.
func (timescaledbEngine) BackupChoices() BackupChoices {
	return BackupChoices{Content: true}
}

func (timescaledbEngine) BackupNote(restore bool) string {
	return backupNoteFor(restore,
		"A .dump of pg_dump restores with pg_restore in one transaction, between timescaledb_pre_restore() and timescaledb_post_restore(), which pause the database's jobs and need a superuser; the server needs the dump's TimescaleDB version. A SQL file runs as Run SQL File runs it: put SELECT public.timescaledb_pre_restore(); before it and SELECT public.timescaledb_post_restore(); after it, naming the extension's schema.",
		"pg_dump writes it, reaching the server as the connection does; it must be installed, of the server's version or later.")
}
