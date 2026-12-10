package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"dgopher/internal/sqltext"

	"github.com/jackc/pgx/v5/pgconn"
)

// timescaledbDialect is PostgreSQL's Dialect but for the engine it names, so that
// the rules found through it are TimescaleDB's, and for what its extension
// adds to a database: its own schemas hidden, hypertables, continuous
// aggregates, chunks and jobs.
type timescaledbDialect struct{ postgresDialect }

func (timescaledbDialect) Engine() Engine { return TimescaleDB }

// timescaleExtensionQuery reads the schema of the database's TimescaleDB
// extension, no row where it has not created it.
const timescaleExtensionQuery = `SELECT n.nspname FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'timescaledb'`

// timescaleSchema is the schema of the database's TimescaleDB extension,
// "" where it has not created it: then the database is PostgreSQL's.
func timescaleSchema(ctx context.Context, q Querier) (string, error) {
	out, err := queryStrings(ctx, q, timescaleExtensionQuery)
	if err != nil || len(out) == 0 {
		return "", err
	}
	return out[0], nil
}

// timescaleOwnSchemasFilter is a condition leaving out TimescaleDB's own
// schemas, which hold its catalog, functions, views and chunks, named by
// column.
func timescaleOwnSchemasFilter(column string) string {
	return "\n  AND " + column + ` NOT LIKE '\_timescaledb\_%' AND ` + column + " NOT IN ('timescaledb_information', 'timescaledb_experimental')"
}

// Schemas: PostgreSQL's, but TimescaleDB's own.
func (timescaledbDialect) Schemas(ctx context.Context, q Querier) ([]string, error) {
	return postgresSchemas(ctx, q, timescaleOwnSchemasFilter("nspname"))
}

// timescaleObjectsQuery reads a schema's hypertables and continuous
// aggregates: name, mark, size and rows, by the functions of the
// extension's schema; a hypertable's own table holds none of its rows.
func timescaleObjectsQuery(extension string) string {
	fn := quoteDouble(extension) + "."
	return `SELECT h.hypertable_name, 'hypertable' || CASE WHEN h.compression_enabled THEN ', compressed' ELSE '' END,
  ` + fn + `hypertable_size(format('%I.%I', h.hypertable_schema, h.hypertable_name)::regclass),
  ` + fn + `approximate_row_count(format('%I.%I', h.hypertable_schema, h.hypertable_name)::regclass)
FROM timescaledb_information.hypertables h WHERE h.hypertable_schema = $1
UNION ALL
SELECT a.view_name, 'continuous aggregate',
  ` + fn + `hypertable_size(format('%I.%I', a.materialization_hypertable_schema, a.materialization_hypertable_name)::regclass), -1
FROM timescaledb_information.continuous_aggregates a WHERE a.view_schema = $1`
}

// Objects: PostgreSQL's, a hypertable marked as one, sized and counted by
// its chunks, and a continuous aggregate a materialized view, sized by
// what it keeps; both read once a schema. Should TimescaleDB's catalog
// fail, the objects are PostgreSQL's, unmarked.
func (d timescaledbDialect) Objects(ctx context.Context, q Querier, schema string) ([]Object, error) {
	extension, err := timescaleSchema(ctx, q)
	if err != nil {
		return nil, err
	}
	objs, err := d.postgresDialect.Objects(ctx, q, schema)
	if err != nil || extension == "" {
		return objs, err
	}
	type found struct {
		mark        string
		bytes, rows sql.NullInt64
	}
	marked := map[string]found{}
	err = scanRows(ctx, q, timescaleObjectsQuery(extension), []any{schema}, func(scan func(...any) error) error {
		var name string
		var f found
		if err := scan(&name, &f.mark, &f.bytes, &f.rows); err != nil {
			return err
		}
		marked[name] = f
		return nil
	})
	if err != nil {
		return objs, nil
	}
	for i := range objs {
		f, ok := marked[objs[i].Name]
		if !ok {
			continue
		}
		o := &objs[i]
		o.Engine = f.mark
		if o.Kind == KindView {
			o.Kind = KindMaterializedView
		}
		if f.bytes.Valid {
			o.Bytes = f.bytes.Int64
		}
		if f.rows.Valid && f.rows.Int64 >= 0 {
			o.Rows = f.rows.Int64
		}
	}
	return objs, nil
}

// timescaleDimensionsQuery reads a hypertable's dimensions, in order:
// column, whether it is a time (open) one, its chunk interval, of time or
// of integers, its integer now function and its number of partitions.
const timescaleDimensionsQuery = `SELECT d.column_name, d.dimension_type = 'Time', coalesce(d.time_interval::text, ''), coalesce(d.integer_interval::text, ''),
  coalesce(d.integer_now_func, ''), coalesce(d.num_partitions::text, '')
FROM timescaledb_information.dimensions d WHERE d.hypertable_schema = $1 AND d.hypertable_name = $2
ORDER BY d.dimension_number`

// timescaleCompressionQuery reads whether a hypertable is compressed, and
// by what it segments and orders.
const timescaleCompressionQuery = `SELECT h.compression_enabled, coalesce(s.segmentby, ''), coalesce(s.orderby, '')
FROM timescaledb_information.hypertables h
LEFT JOIN timescaledb_information.hypertable_compression_settings s ON s.hypertable = format('%I.%I', h.hypertable_schema, h.hypertable_name)::regclass
WHERE h.hypertable_schema = $1 AND h.hypertable_name = $2`

// timescaleCompressionQueryBefore214 is timescaleCompressionQuery before
// TimescaleDB 2.14, which kept the settings a column a row.
const timescaleCompressionQueryBefore214 = `SELECT h.compression_enabled,
  coalesce((SELECT string_agg(quote_ident(s.attname), ', ' ORDER BY s.segmentby_column_index) FROM timescaledb_information.compression_settings s
    WHERE s.hypertable_schema = h.hypertable_schema AND s.hypertable_name = h.hypertable_name AND s.segmentby_column_index IS NOT NULL), ''),
  coalesce((SELECT string_agg(quote_ident(s.attname) || CASE WHEN s.orderby_asc THEN '' ELSE ' DESC' END
      || CASE WHEN s.orderby_nullsfirst = s.orderby_asc THEN CASE WHEN s.orderby_nullsfirst THEN ' NULLS FIRST' ELSE ' NULLS LAST' END ELSE '' END,
      ', ' ORDER BY s.orderby_column_index) FROM timescaledb_information.compression_settings s
    WHERE s.hypertable_schema = h.hypertable_schema AND s.hypertable_name = h.hypertable_name AND s.orderby_column_index IS NOT NULL), '')
FROM timescaledb_information.hypertables h WHERE h.hypertable_schema = $1 AND h.hypertable_name = $2`

// timescaleAggregateQuery reads a continuous aggregate: its query,
// whether it reads what it keeps alone, and whether it is compressed.
const timescaleAggregateQuery = `SELECT a.view_definition, a.materialized_only, a.compression_enabled
FROM timescaledb_information.continuous_aggregates a WHERE a.view_schema = $1 AND a.view_name = $2`

// DDL: PostgreSQL's, a hypertable's followed by the statements that make
// it one, with its dimensions and compression, and a continuous
// aggregate's as the materialized view TimescaleDB makes it from. Should
// TimescaleDB's catalog fail, PostgreSQL's, ending with a comment saying
// so.
func (d timescaledbDialect) DDL(ctx context.Context, q Querier, schema string, obj Object) (string, error) {
	extension, err := timescaleSchema(ctx, q)
	if err != nil {
		return "", err
	}
	ddl, err := d.timescaleDDL(ctx, q, extension, schema, obj)
	var unread timescaleUnread
	if errors.As(err, &unread) {
		ddl, err = d.postgresDialect.DDL(ctx, q, schema, obj)
		if err == nil {
			ddl += "\n-- TimescaleDB's part of this definition could not be read: " + strings.ReplaceAll(unread.err.Error(), "\n", " ") + "\n"
		}
	}
	return ddl, err
}

// timescaleUnread is an error of TimescaleDB's catalog, for DDL to fall
// back to PostgreSQL's definition.
type timescaleUnread struct{ err error }

func (u timescaleUnread) Error() string { return u.err.Error() }

// timescaleDDL is DDL's definition where the extension is in schema
// extension, "" without it; an error of TimescaleDB's catalog is a
// timescaleUnread.
func (d timescaledbDialect) timescaleDDL(ctx context.Context, q Querier, extension, schema string, obj Object) (string, error) {
	if extension != "" && (obj.Kind == KindView || obj.Kind == KindMaterializedView) {
		var def string
		var materializedOnly, compressed bool
		found := false
		err := scanRows(ctx, q, timescaleAggregateQuery, []any{schema, obj.Name}, func(scan func(...any) error) error {
			found = true
			return scan(&def, &materializedOnly, &compressed)
		})
		if err != nil {
			return "", timescaleUnread{err}
		}
		if found {
			return continuousAggregateSQL(QualifiedName(d, schema, obj.Name), def, materializedOnly, compressed), nil
		}
	}
	ddl, err := d.postgresDialect.DDL(ctx, q, schema, obj)
	if err != nil || extension == "" || obj.Kind != KindTable {
		return ddl, err
	}
	var dims []timescaleDimension
	err = scanRows(ctx, q, timescaleDimensionsQuery, []any{schema, obj.Name}, func(scan func(...any) error) error {
		var dim timescaleDimension
		err := scan(&dim.column, &dim.time, &dim.interval, &dim.integerInterval, &dim.integerNow, &dim.partitions)
		dims = append(dims, dim)
		return err
	})
	if err != nil {
		return "", timescaleUnread{err}
	}
	if len(dims) == 0 {
		return ddl, nil
	}
	var compressed bool
	var segmentBy, orderBy string
	readCompression := func(query string) error {
		return scanRows(ctx, q, query, []any{schema, obj.Name}, func(scan func(...any) error) error {
			return scan(&compressed, &segmentBy, &orderBy)
		})
	}
	err = readCompression(timescaleCompressionQuery)
	if pg := (*pgconn.PgError)(nil); errors.As(err, &pg) && pg.Code == "42P01" {
		err = readCompression(timescaleCompressionQueryBefore214)
	}
	if err != nil {
		return "", timescaleUnread{err}
	}
	return ddl + "\n" + hypertableSQL(QualifiedName(d, schema, obj.Name), dims, compressed, segmentBy, orderBy), nil
}

// timescaleDimension is a dimension of a hypertable, as
// timescaleDimensionsQuery reads it.
type timescaleDimension struct {
	column                    string
	time                      bool
	interval, integerInterval string
	integerNow, partitions    string
}

// chunkInterval is how a time dimension's chunk interval is written: an
// interval, or a number for an integer column.
func (dim timescaleDimension) chunkInterval() string {
	if dim.interval != "" {
		return "INTERVAL " + quoteString(dim.interval)
	}
	return dim.integerInterval
}

// hypertableSQL makes table, made as a plain table, a hypertable of dims,
// compressed by segmentBy and orderBy when compressed, by
// create_hypertable's first form, which old and new 2.x versions take.
func hypertableSQL(table string, dims []timescaleDimension, compressed bool, segmentBy, orderBy string) string {
	var b strings.Builder
	name := quoteString(table)
	for i, dim := range dims {
		switch {
		case i == 0:
			fmt.Fprintf(&b, "SELECT create_hypertable(%s, %s, chunk_time_interval => %s);\n", name, quoteString(dim.column), dim.chunkInterval())
		case dim.time:
			fmt.Fprintf(&b, "SELECT add_dimension(%s, %s, chunk_time_interval => %s);\n", name, quoteString(dim.column), dim.chunkInterval())
		default:
			fmt.Fprintf(&b, "SELECT add_dimension(%s, %s, number_partitions => %s);\n", name, quoteString(dim.column), dim.partitions)
		}
		if dim.integerNow != "" {
			fmt.Fprintf(&b, "SELECT set_integer_now_func(%s, %s);\n", name, quoteString(dim.integerNow))
		}
	}
	if compressed {
		options := []string{"timescaledb.compress"}
		if segmentBy != "" {
			options = append(options, "timescaledb.compress_segmentby = "+quoteString(segmentBy))
		}
		if orderBy != "" {
			options = append(options, "timescaledb.compress_orderby = "+quoteString(orderBy))
		}
		fmt.Fprintf(&b, "ALTER TABLE %s SET (%s);\n", table, strings.Join(options, ", "))
	}
	return b.String()
}

// continuousAggregateSQL makes the continuous aggregate view of query,
// without its data, which its refresh policy, or a refresh, reads.
func continuousAggregateSQL(view, query string, materializedOnly, compressed bool) string {
	s := fmt.Sprintf("CREATE MATERIALIZED VIEW %s WITH (timescaledb.continuous, timescaledb.materialized_only = %t) AS\n%s\nWITH NO DATA;\n",
		view, materializedOnly, strings.TrimRight(query, "; \n"))
	if compressed {
		s += fmt.Sprintf("ALTER MATERIALIZED VIEW %s SET (timescaledb.compress = true);\n", view)
	}
	return s
}

// timescaleJobs is timescaledb_information.jobs as j, each job with what
// it acts on, on_schema and on_name: for a refresh policy its continuous
// aggregate, which TimescaleDB 2.14 and older name by the hypertable
// keeping its rows.
const timescaleJobs = `(SELECT j.*, coalesce(a.view_schema, j.hypertable_schema) AS on_schema, coalesce(a.view_name, j.hypertable_name) AS on_name
  FROM timescaledb_information.jobs j LEFT JOIN timescaledb_information.continuous_aggregates a
    ON a.materialization_hypertable_schema = j.hypertable_schema AND a.materialization_hypertable_name = j.hypertable_name) j`

// timescaleChunkItems is how many chunks of a schema are items, the
// newest: a hypertable may have thousands. A variable so tests can
// shorten it.
var timescaleChunkItems = 500

// timescaleItemsQuery reads a schema's newest chunks, up to $2, by
// hypertable and in order, and an item saying how many more there are,
// and its jobs: those on its hypertables and continuous aggregates, and
// those whose procedure is in it.
const timescaleItemsQuery = `SELECT kind, name, tbl, detail, id FROM (
SELECT 'chunk' AS kind, c.chunk_name AS name, c.hypertable_name AS tbl,
  c.primary_dimension || ' from ' || coalesce(c.range_start::text, c.range_start_integer::text) || ' to ' || coalesce(c.range_end::text, c.range_end_integer::text)
    || CASE WHEN c.is_compressed THEN ', compressed' ELSE '' END AS detail,
  format('%I.%I', c.chunk_schema, c.chunk_name) AS id, coalesce(c.range_start::text, lpad(c.range_start_integer::text, 20, '0')) AS sort
FROM (SELECT c.*, row_number() OVER (ORDER BY c.range_start DESC NULLS LAST, c.range_start_integer DESC NULLS LAST) AS newest
  FROM timescaledb_information.chunks c WHERE c.hypertable_schema = $1) c
WHERE c.newest <= $2::int
UNION ALL
SELECT 'chunk', format('%s older chunks not listed', count(*) - $2::int), '', '', '', ''
FROM timescaledb_information.chunks c WHERE c.hypertable_schema = $1 HAVING count(*) > $2::int
UNION ALL
SELECT 'job', j.application_name, coalesce(j.on_name, ''),
  'every ' || j.schedule_interval::text || CASE WHEN j.scheduled THEN '' ELSE ', paused' END, j.job_id::text, lpad(j.job_id::text, 20, '0')
FROM ` + timescaleJobs + ` WHERE coalesce(j.on_schema, j.proc_schema) = $1
) items ORDER BY kind, tbl, sort`

// Items: PostgreSQL's, and TimescaleDB's chunks and jobs, unless its
// catalog fails.
func (d timescaledbDialect) Items(ctx context.Context, q Querier, schema string) ([]Item, error) {
	extension, err := timescaleSchema(ctx, q)
	if err != nil {
		return nil, err
	}
	items, err := d.postgresDialect.Items(ctx, q, schema)
	if err != nil || extension == "" {
		return items, err
	}
	more, err := scanItems(ctx, q, schema, timescaleItemsQuery, schema, timescaleChunkItems)
	if err != nil {
		return items, nil
	}
	return append(items, more...), nil
}

// timescaleJobQuery reads a job: its procedure, the hypertable or
// continuous aggregate it acts on, its configuration and how often it runs.
const timescaleJobQuery = `SELECT j.proc_schema, j.proc_name, CASE WHEN j.on_name IS NULL THEN '' ELSE format('%I.%I', j.on_schema, j.on_name) END,
  coalesce(j.config::text, ''), j.schedule_interval::text
FROM ` + timescaleJobs + ` WHERE j.job_id = $1::int`

// ItemDDL: a job's is the statement that makes it again, a chunk's says
// what it holds, as TimescaleDB makes chunks itself, and the item of the
// chunks not listed where they are; the rest as on PostgreSQL.
func (d timescaledbDialect) ItemDDL(ctx context.Context, q Querier, it Item) (string, error) {
	switch it.Kind {
	case ItemChunk:
		if it.ID == "" {
			return fmt.Sprintf("-- DGopher lists the newest %d chunks of a schema; timescaledb_information.chunks lists them all.\n", timescaleChunkItems), nil
		}
		return sqltext.LineComment(fmt.Sprintf("%s holds the rows of %s with %s. TimescaleDB makes chunks as rows arrive; drop_chunks, compress_chunk and decompress_chunk act on them.",
			it.ID, QualifiedName(d, it.Schema, it.Table), it.Detail)) + "\n", nil
	case ItemJob:
		var job timescaleJob
		found := false
		err := scanRows(ctx, q, timescaleJobQuery, []any{it.ID}, func(scan func(...any) error) error {
			found = true
			return scan(&job.procSchema, &job.proc, &job.relation, &job.config, &job.schedule)
		})
		if err == nil && !found {
			err = fmt.Errorf("TimescaleDB has no job %s", it.ID)
		}
		if err != nil {
			return "", err
		}
		return job.definition() + "\n", nil
	}
	return d.postgresDialect.ItemDDL(ctx, q, it)
}

// timescaleJob is a TimescaleDB job, as timescaleJobQuery reads it.
type timescaleJob struct {
	procSchema, proc, relation, config, schedule string
}

// timescalePolicies are the functions that add each policy TimescaleDB
// runs, by its procedure, and the keys of its configuration they take
// first, in order; whether they take how often it runs.
var timescalePolicies = map[string]struct {
	add      string
	keys     []string
	schedule bool
}{
	"policy_retention":                    {"add_retention_policy", []string{"drop_after", "drop_created_before"}, true},
	"policy_compression":                  {"add_compression_policy", []string{"compress_after", "compress_created_before"}, true},
	"policy_refresh_continuous_aggregate": {"add_continuous_aggregate_policy", []string{"start_offset", "end_offset"}, true},
	"policy_reorder":                      {"add_reorder_policy", []string{"index_name"}, false},
}

// definition is the statement that makes the job again: a policy's add
// function, given its configuration, a job of the user's procedure
// add_job, else a comment saying what it runs.
func (j timescaleJob) definition() string {
	every := "INTERVAL " + quoteString(j.schedule)
	policy, isPolicy := timescalePolicies[j.proc]
	switch {
	case !strings.HasPrefix(j.procSchema, "_timescaledb_"):
		s := fmt.Sprintf("SELECT add_job(%s::regproc, %s", quoteString(QualifiedName(postgresDialect{}, j.procSchema, j.proc)), every)
		if j.config != "" {
			s += ", config => " + quoteString(j.config) + "::jsonb"
		}
		return s + ");"
	case isPolicy && j.relation != "":
		var config map[string]json.RawMessage
		if err := json.Unmarshal([]byte(j.config), &config); err == nil {
			args := []string{quoteString(j.relation)}
			written := true
			for _, key := range policyKeys(config, policy.keys) {
				value, ok := policyValue(key, config[key])
				if !ok || !plainPolicyKey(key) {
					written = false
					break
				}
				args = append(args, key+" => "+value)
			}
			if written {
				if policy.schedule {
					args = append(args, "schedule_interval => "+every)
				}
				return fmt.Sprintf("SELECT %s(%s);", policy.add, strings.Join(args, ", "))
			}
		}
	}
	return sqltext.LineComment(fmt.Sprintf("TimescaleDB runs %s.%s on %s every %s, with %s; DGopher cannot write the statement that makes it.", j.procSchema, j.proc, j.relation, j.schedule, j.config))
}

// plainPolicyKey reports whether a configuration key can be written as
// the name of an argument as it is: lower-case letters, digits and
// underscores, not starting with a digit. Any other key is not an
// argument of the add function, and would run as SQL.
func plainPolicyKey(key string) bool {
	for i, r := range key {
		if !(r >= 'a' && r <= 'z' || r == '_' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return key != ""
}

// policyKeys are the keys of a policy's configuration its add function
// takes: first the known ones, in order, then the rest by name, but the
// IDs TimescaleDB adds.
func policyKeys(config map[string]json.RawMessage, first []string) []string {
	var keys, rest []string
	for _, k := range first {
		if _, ok := config[k]; ok {
			keys = append(keys, k)
		}
	}
	for k := range config {
		if !slices.Contains(first, k) && k != "hypertable_id" && k != "mat_hypertable_id" {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	return append(keys, rest...)
}

// policyValue writes a configuration value as its add function takes it:
// a number or a truth as it is, an index's name as a string, any other
// string as an interval; false for an object, an array, or anything else
// that would not be a value of SQL.
func policyValue(key string, v json.RawMessage) (string, bool) {
	var s string
	if len(v) > 0 && v[0] == '"' {
		if json.Unmarshal(v, &s) != nil {
			return "", false
		}
		if key == "index_name" {
			return quoteString(s), true
		}
		return "INTERVAL " + quoteString(s), true
	}
	var n json.Number
	switch text := string(v); {
	case text == "true" || text == "false" || text == "null":
		return strings.ToUpper(text), true
	case json.Unmarshal(v, &n) == nil:
		return n.String(), true
	}
	return "", false
}
