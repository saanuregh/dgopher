package sqltext

import (
	"testing"
)

// CockroachDB's statements, read in the Postgres dialect it lexes with:
// any that changes data, a file, a job, the cluster or its settings is a
// write, as is the plan bundle EXPLAIN ANALYZE (DEBUG) keeps.
func TestClassifyCockroachDB(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		src   string
		class Class
	}{
		{"EXPLAIN SELECT 1", Read},
		{"EXPLAIN (VERBOSE) SELECT 1", Read},
		{"EXPLAIN (DISTSQL) SELECT 1", Read},
		{"EXPLAIN (OPT, ENV) SELECT 1", Read},
		{"EXPLAIN ANALYZE SELECT 1", Read},
		{"EXPLAIN ANALYZE (VERBOSE) SELECT 1", Read},
		{"EXPLAIN ANALYZE (DISTSQL) SELECT 1", Read},
		{"EXPLAIN ANALYZE (DEBUG) SELECT 1", Write},
		{"EXPLAIN ANALYZE (VERBOSE, DEBUG) SELECT 1", Write},
		{"EXPLAIN (ANALYZE, DEBUG) SELECT 1", Write},
		{"EXPLAIN ANALYZE (VERBOSE) DELETE FROM t WHERE id = 1", Write},
		{"SHOW TABLES", Read},
		{"SHOW CLUSTER SETTING sql.defaults.distsql", Read},
		{"SHOW JOBS", Read},
		{"SHOW CREATE TABLE t", Read},
		{"SET CLUSTER SETTING sql.defaults.distsql = off", Write},
		{"set  cluster setting kv.rangefeed.enabled = true", Write},
		{"RESET CLUSTER SETTING sql.defaults.distsql", Write},
		{"CANCEL QUERY '17a8e3c1d2'", Write},
		{"CANCEL QUERIES (SELECT query_id FROM [SHOW CLUSTER QUERIES])", Write},
		{"CANCEL SESSION '17a8e3c1d2'", Write},
		{"CANCEL JOB 1", Write},
		{"PAUSE JOB 1", Write},
		{"PAUSE ALL CHANGEFEED JOBS", Write},
		{"RESUME JOB 1", Write},
		{"BACKUP INTO 'nodelocal://1/b'", Write},
		{"RESTORE TABLE t FROM LATEST IN 'nodelocal://1/b'", Write},
		{"IMPORT INTO t CSV DATA ('nodelocal://1/t.csv')", Write},
		{"EXPORT INTO CSV 'nodelocal://1/x' FROM SELECT * FROM t", Write},
		{"ALTER RANGE default CONFIGURE ZONE USING num_replicas = 5", DDL},
		{"ALTER TABLE t CONFIGURE ZONE USING gc.ttlseconds = 600", DDL},
		{"CREATE CHANGEFEED FOR t INTO 'kafka://k'", DDL},
		{"EXPERIMENTAL CHANGEFEED FOR t", Write},
		{"ALTER TABLE t SPLIT AT VALUES (5)", DDL},
		{"ALTER TABLE t SCATTER", DDL},
		{"ALTER TABLE t RELOCATE VALUES (ARRAY[1], 1)", DDL},
		{"ALTER DATABASE d SURVIVE REGION FAILURE", DDL},
		{"CREATE STATISTICS s FROM t", DDL},
		{"UPSERT INTO t VALUES (1)", Write},
		{"SELECT crdb_internal.reset_sql_stats()", Write},
		{`SELECT "crdb_internal"."request_statement_bundle"('SELECT _', 0, '0s', '0s')`, Write},
		{"SELECT crdb_internal.unsafe_upsert_descriptor(1, '')", Write},
		{"SELECT crdb_internal.force_panic('x')", Write},
		{"SELECT crdb_internal.cluster_id()", Read},
		{"SELECT crdb_internal.node_id(), crdb_internal.pretty_key('\\x89'::BYTES, 0)", Read},
		{"SELECT crdb_internal.show_create_all_tables('shop')", Read},
		{"SELECT crdb_internal.lease_holder('\\x89'::BYTES), crdb_internal.range_stats('\\x89'::BYTES)", Read},
		{"SELECT crdb_internal.fingerprint('\\x89'::BYTES, '\\x8a'::BYTES, 0::DECIMAL, false)", Read},
		// Any other crdb_internal function counts as a write, as one added
		// in a later version.
		{"SELECT crdb_internal.inject_hint('SELECT 1', 'x')", Write},
		{"SELECT crdb_internal.request_transaction_bundle('x', 0, '0s', '0s', false)", Write},
		{"SELECT crdb_internal.a_function_of_a_later_version()", Write},
		{"SELECT shop.crdb_internal.read_file('x')", Write},
		{`SELECT "crdb_internal".node_id(), CRDB_INTERNAL.Check_Consistency(true, '', '')`, Write},
		{`SELECT U&"crdb!005finternal" UESCAPE '!'.reset_sql_stats()`, Write},
		{"SELECT * FROM crdb_internal.cluster_sessions", Read},
		// Unqualified, the names are PostgreSQL's functions, or none.
		{"SELECT log(10)", Read},
		{"SELECT * FROM t AS OF SYSTEM TIME '-10s'", Read},
	} {
		if a := Classify(c.src, Postgres); a.Class != c.class {
			t.Errorf("%q: %+v, want class %v", c.src, a, c.class)
		}
	}
	// PostgreSQL's own statements keep their classes.
	for src, want := range map[string]Class{
		"SET search_path TO x": Session, "RESET search_path": Session, "RESET ALL": Session,
		"EXPLAIN (ANALYZE, BUFFERS) SELECT 1": Read, "EXPLAIN ANALYZE VERBOSE SELECT 1": Read,
		"EXPLAIN ANALYZE (SELECT nextval('s'))": Write, "EXPLAIN ANALYZE ((SELECT 1))": Read,
	} {
		if a := Classify(src, Postgres); a.Class != want {
			t.Errorf("%q: %+v, want class %v", src, a, want)
		}
	}
}

// With crdb_internal on CockroachDB's search path, its functions are
// called by their names alone: a SET that puts it there is a write.
func TestClassifySearchPathCrdbInternal(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]Class{
		"SET search_path = crdb_internal, public":             Write,
		"SET search_path TO public, CRDB_INTERNAL":            Write,
		`SET SESSION search_path = "crdb_internal"`:           Write,
		"SET LOCAL search_path = 'crdb_internal'":             Write,
		"SET search_path = 'public, crdb_internal'":           Write,
		`SET "search_path" = crdb_internal`:                   Write,
		"SET schema 'crdb_internal'":                          Write,
		"SET SCHEMA crdb_internal":                            Write,
		`SET search_path = U&"crdb_internal"`:                 Write,
		`SET search_path = U&"crdb!005finternal" UESCAPE '!'`: Write,
		`SET search_path = E'crdb\137internal'`:               Write,
		`SET search_path = 'crdb\137internal'`:                Write,
		`SET U&"search!005fpath" UESCAPE '!' = x`:             Write,
		"SET search_path = public, pg_catalog":                Session,
		"SET schema 'public'":                                 Session,
		"SET application_name = 'crdb_internal'":              Session,
	} {
		if a := Classify(src, Postgres); a.Class != want {
			t.Errorf("%q: %+v, want class %v", src, a, want)
		}
	}
}

// YugabyteDB's yb_disable_transactional_writes and yb_enable_upsert_mode
// make the session's writes skip transactions, or overwrite rows
// unchecked: setting or resetting either counts as a write.
func TestClassifyYugabyteDBUnsafeSettings(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]Class{
		"SET yb_disable_transactional_writes = true":      Write,
		"SET LOCAL yb_disable_transactional_writes TO on": Write,
		"set session YB_ENABLE_UPSERT_MODE = on":          Write,
		`SET "yb_enable_upsert_mode" = true`:              Write,
		"RESET yb_disable_transactional_writes":           Write,
		"RESET SESSION yb_enable_upsert_mode":             Write,
		"SET yb_enable_upsert_mode = off":                 Write,
		"SET application_name = 'yb_enable_upsert_mode'":  Session,
		"SET yb_transaction_priority = 0.5":               Session,
	} {
		if a := Classify(src, Postgres); a.Class != want {
			t.Errorf("%q: %+v, want class %v", src, a, want)
		}
	}
}

// CockroachDB's allow_unsafe_internals opens crdb_internal and system to
// the session: setting or resetting it counts as changing the server.
func TestClassifyAllowUnsafeInternals(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]Class{
		"SET allow_unsafe_internals = on":                     Write,
		"SET allow_unsafe_internals TO true":                  Write,
		"set session ALLOW_UNSAFE_INTERNALS = 'on'":           Write,
		"SET LOCAL allow_unsafe_internals = on":               Write,
		`SET "allow_unsafe_internals" = on`:                   Write,
		`SET U&"allow!005funsafe_internals" UESCAPE '!' = on`: Write,
		"RESET allow_unsafe_internals":                        Write,
		"RESET SESSION allow_unsafe_internals":                Write,
		"SET allow_unsafe_internals = off":                    Write,
		"SET application_name = 'allow_unsafe_internals'":     Session,
		"RESET application_name":                              Session,
	} {
		if a := Classify(src, Postgres); a.Class != want {
			t.Errorf("%q: %+v, want class %v", src, a, want)
		}
	}
}

// YugabyteDB's statements, read in the Postgres dialect it lexes with: its
// functions that change the catalog, statistics, other transactions or
// the server's files are writes; those that read stay reads.
func TestClassifyYugabyteDB(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		src   string
		class Class
	}{
		{"EXPLAIN (ANALYZE, DIST, VERBOSE, FORMAT JSON) SELECT 1", Read},
		{"EXPLAIN (ANALYZE, DIST) DELETE FROM t WHERE id = 1", Write},
		{"SELECT yb_reset_analyze_statistics(NULL)", Write},
		{"SELECT pg_catalog.yb_reset_analyze_statistics('t'::regclass)", Write},
		{"SELECT yb_cancel_transaction('6a074fc7-5ede-46c9-8017-caad24f14ddf')", Write},
		{"SELECT yb_increment_all_db_catalog_versions(true)", Write},
		{"SELECT yb_increment_all_db_catalog_versions_with_inval_messages(1, true, '', 0)", Write},
		{"SELECT yb_increment_db_catalog_version_with_inval_messages(1, true, '', 0)", Write},
		{"SELECT yb_fix_catalog_version_table(true)", Write},
		{"SELECT yb_binary_upgrade_set_next_pg_enum_sortorder(1)", Write},
		{"SELECT yb_xcluster_set_next_oid_assignments('')", Write},
		{"SELECT yb_query_diagnostics(query_id => 1)", Write},
		{"SELECT yb_cancel_query_diagnostics(1)", Write},
		{"SELECT yb_log_backend_heap_snapshot(1)", Write},
		{"SELECT yb_log_backend_heap_snapshot_peak(1)", Write},
		{"SELECT yb_log_catcache_stats(1)", Write},
		{`SELECT "yb_reset_analyze_statistics"(NULL)`, Write},
		// Any other yb_ function counts as a write, as one a later
		// version adds, or a user's.
		{"SELECT yb_pg_stat_plans_reset(1, 1, 1, 1)", Write},
		{"SELECT yb_pg_stat_plans_write_file()", Write},
		{"SELECT yb_replication_origin_session_setup_shared('x')", Write},
		{"SELECT yb_binary_upgrade_set_next_colocation_id(1)", Write},
		{"SELECT yb_not_yet_known(1)", Write},
		{`SELECT "YB_Not_Yet_Known"(1)`, Write},
		{"SELECT * FROM pg_catalog.yb_not_yet_known()", Write},
		{"SELECT yb_servers_metrics(), yb_get_current_hybrid_time_lsn(), yb_get_range_split_clause(1), yb_catalog_version()", Read},
		{"SELECT * FROM yb_get_tablet_metadata(), yb_local_tablets(), yb_database_clones(), yb_stat_auto_analyze(), yb_wait_event_desc()", Read},
		{"SELECT yb_get_current_transaction(), yb_get_current_transaction_priority(), yb_get_effective_transaction_isolation_level()", Read},
		{"SELECT yb_server_cloud(), yb_server_region(), yb_server_zone(), yb_is_local_table(1), yb_compute_row_ybctid(1, ROW(1))", Read},
		{"SELECT yb_pg_stat_get_queries(1), yb_pg_stat_plans_get_all_entries(), yb_get_query_diagnostics_status()", Read},
		{"SELECT * FROM yb_backend_heap_snapshot(), yb_heap_stats(), yb_getrusage(), yb_get_percentile('{}', 50)", Read},
		{"SELECT * FROM yb_table_properties('t'::regclass)", Read},
		{"SELECT * FROM yb_lock_status(NULL, NULL)", Read},
		{"SELECT * FROM yb_active_session_history", Read},
		{"SELECT * FROM yb_servers()", Read},
		{"SELECT yb_index_check('t_idx'::regclass)", Read},
		{"SELECT yb_hash_code(1), yb_is_database_colocated(), yb_mem_usage()", Read},
		{"CREATE TABLEGROUP g", DDL},
		{"DROP TABLEGROUP g", DDL},
		{"CREATE DATABASE d WITH COLOCATION = true", DDL},
		{"CREATE TABLE t (id int, PRIMARY KEY (id ASC)) SPLIT AT VALUES ((100))", DDL},
		{"CREATE TABLE t (id int PRIMARY KEY) SPLIT INTO 4 TABLETS", DDL},
		{`CREATE TABLESPACE ts WITH (replica_placement = '{"num_replicas": 1}')`, DDL},
		{"BACKFILL INDEX 16384 READ TIME 1 PARTITION 'x'", Write},
	} {
		if a := Classify(c.src, Postgres); a.Class != c.class {
			t.Errorf("%q: %+v, want class %v", c.src, a, c.class)
		}
	}
}

// TimescaleDB's statements, read in the Postgres dialect it lexes with:
// its functions that change hypertables, chunks, jobs or the restore
// state are writes, as are its internal schemas' functions, called by
// their schema or after a SET puts one on the search path; those that
// read stay reads.
func TestClassifyTimescaleDB(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		src   string
		class Class
	}{
		{"SELECT create_hypertable('metrics', by_range('t'))", Write},
		{"SELECT public.create_hypertable('metrics', 't', chunk_time_interval => INTERVAL '1 day')", Write},
		{"SELECT add_dimension('metrics', by_hash('device', 4))", Write},
		{"SELECT drop_chunks('metrics', older_than => INTERVAL '30 days')", Write},
		{"SELECT compress_chunk(c) FROM show_chunks('metrics') c", Write},
		{"SELECT decompress_chunk(c, true) FROM show_chunks('metrics') c", Write},
		{"SELECT reorder_chunk('_timescaledb_internal._hyper_1_1_chunk', 'metrics_t_idx')", Write},
		{"SELECT move_chunk(chunk => 'c', destination_tablespace => 'pg_default', index_destination_tablespace => 'pg_default')", Write},
		{"SELECT add_retention_policy('metrics', INTERVAL '1 year')", Write},
		{"SELECT remove_retention_policy('metrics')", Write},
		{"SELECT add_compression_policy('metrics', INTERVAL '7 days')", Write},
		{"SELECT remove_compression_policy('metrics')", Write},
		{"SELECT add_continuous_aggregate_policy('m', start_offset => INTERVAL '3 days', end_offset => NULL, schedule_interval => INTERVAL '1 hour')", Write},
		{"SELECT remove_continuous_aggregate_policy('m')", Write},
		{"SELECT add_reorder_policy('metrics', 'metrics_t_idx')", Write},
		{"SELECT remove_reorder_policy('metrics')", Write},
		{"SELECT add_job('my_job', '1 hour')", Write},
		{"SELECT alter_job(1000, scheduled => false)", Write},
		{"SELECT delete_job(1000)", Write},
		{"SELECT set_chunk_time_interval('metrics', INTERVAL '2 days')", Write},
		{"SELECT set_partitioning_interval('metrics', INTERVAL '2 days')", Write},
		{"SELECT set_number_partitions('metrics', 2)", Write},
		{"SELECT set_integer_now_func('metrics', 'now_int')", Write},
		{"SELECT attach_tablespace('ts', 'metrics')", Write},
		{"SELECT detach_tablespace('ts', 'metrics')", Write},
		{"SELECT detach_tablespaces('metrics')", Write},
		{"SELECT enable_chunk_skipping('metrics', 'device')", Write},
		{"SELECT disable_chunk_skipping('metrics', 'device')", Write},
		{"SELECT timescaledb_pre_restore()", Write},
		{"SELECT timescaledb_post_restore()", Write},
		{"SELECT timescaledb_experimental.remove_all_policies('m')", Write},
		{"SELECT timescaledb_experimental.add_policies('m', refresh_start_offset => '3 days'::interval)", Write},
		{"SELECT timescaledb_experimental.alter_policies('m', refresh_start_offset => '4 days'::interval)", Write},
		{"SELECT timescaledb_experimental.remove_policies('m', false, 'policy_refresh_continuous_aggregate')", Write},
		{"SELECT create_distributed_hypertable('metrics', 't')", Write},
		{"SELECT add_data_node('dn1', host => 'h')", Write},
		{`SELECT "drop_chunks"('metrics', older_than => INTERVAL '30 days')`, Write},
		{"CALL refresh_continuous_aggregate('m', NULL, NULL)", Write},
		{"CALL run_job(1000)", Write},
		// Any function of TimescaleDB's internal schemas counts as a write.
		{"SELECT _timescaledb_functions.stop_background_workers()", Write},
		{`SELECT "_timescaledb_functions".start_background_workers()`, Write},
		{"SELECT _timescaledb_internal.freeze_chunk('c')", Write},
		{"SET search_path = _timescaledb_functions, public", Write},
		{"SET search_path TO '_timescaledb_internal'", Write},
		{"SELECT time_bucket('1 hour', t), first(v, t), last(v, t), histogram(v, 0, 10, 5) FROM metrics GROUP BY 1", Read},
		{"SELECT time_bucket_gapfill('1 hour', t), locf(avg(v)), interpolate(avg(v)) FROM metrics GROUP BY 1", Read},
		{"SELECT * FROM show_chunks('metrics'), hypertable_size('metrics'), hypertable_detailed_size('metrics')", Read},
		{"SELECT approximate_row_count('metrics'), hypertable_index_size('metrics_t_idx'), chunks_detailed_size('metrics')", Read},
		{"SELECT * FROM hypertable_compression_stats('metrics'), chunk_compression_stats('metrics'), show_tablespaces('metrics')", Read},
		{"SELECT * FROM timescaledb_information.jobs j JOIN timescaledb_information.job_stats s USING (job_id)", Read},
		{"SELECT * FROM timescaledb_experimental.show_policies('m')", Read},
		{"SELECT set_adaptive_chunking('metrics', '1MB')", Write},
		{"SELECT timescaledb_experimental.refresh_continuous_aggregate('m', NULL, NULL)", Write},
		{"SET timescaledb.restoring = on", Write},
		{"SET SESSION timescaledb.restoring TO 'off'", Write},
		{`SET "timescaledb.restoring" = on`, Write},
		{`SET timescaledb."restoring" = on`, Write},
		{"RESET timescaledb.restoring", Write},
		// A U& schema not decoded under a UESCAPE may be an internal one.
		{`SELECT U&"crdb!005finternal" UESCAPE '!' . node_id()`, Write},
		{"SET timescaledb.enable_chunk_skipping = on", Session},
		{"RESET timescaledb.enable_chunk_skipping", Session},
		{"SET search_path = public", Session},
	} {
		if a := Classify(c.src, Postgres); a.Class != c.class {
			t.Errorf("%q: %+v, want class %v", c.src, a, c.class)
		}
	}
}

// DuckDB's quack_ functions, read in the Postgres dialect DuckDB lexes
// with: quack_query runs any statement on a server, so any but the known
// reads is a write, which a read-only or production DuckDB server's
// connection then refuses or asks about.
func TestClassifyQuackFunctions(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		src   string
		class Class
	}{
		{"SELECT * FROM quack_query_by_name('remote', 'DROP TABLE orders')", Write},
		{"SELECT * FROM quack_query('quack:h:9494', 'DELETE FROM t')", Write},
		{"SELECT * FROM quack_cancel('remote', quack_connection_id('remote'))", Write},
		{"SELECT * FROM quack_serve('quack:0.0.0.0:9494')", Write},
		{"SELECT quack_not_yet_known()", Write},
		{"SELECT quack_connection_id('remote'), * FROM quack_server_list(), quack_active_connections()", Read},
		// MotherDuck's md_ functions, which DuckDB lexes the same way.
		{"SELECT * FROM md_interrupt_server_connection('x')", Write},
		{"SELECT md_not_yet_known()", Write},
		{"SELECT md_current_client_connection_id(), * FROM md_active_server_connections()", Read},
	} {
		if a := Classify(c.src, Postgres); a.Class != c.class {
			t.Errorf("%q: %+v, want class %v", c.src, a, c.class)
		}
	}
}
