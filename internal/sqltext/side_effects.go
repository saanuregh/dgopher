package sqltext

import (
	"strings"
)

// sideEffectFunctions lists, per dialect, functions whose call changes
// state, so a query, or a SET's value, that calls one is a write. DuckDB
// uses Postgres.
var sideEffectFunctions = map[Dialect]map[string]bool{
	Postgres: setOf("pg_terminate_backend pg_cancel_backend setval nextval dblink_exec dblink dblink_send_query lo_import lo_export lo_unlink lo_create lo_from_bytea lo_put lowrite pg_advisory_lock pg_advisory_xact_lock pg_try_advisory_lock pg_reload_conf pg_rotate_logfile pg_notify pg_switch_wal pg_create_restore_point pg_promote set_config pg_file_write pg_logical_emit_message " +
		"pg_advisory_lock_shared pg_advisory_xact_lock_shared pg_try_advisory_lock_shared pg_try_advisory_xact_lock pg_try_advisory_xact_lock_shared " +
		"pg_advisory_unlock pg_advisory_unlock_shared pg_advisory_unlock_all " +
		"pg_create_logical_replication_slot pg_create_physical_replication_slot pg_drop_replication_slot pg_copy_logical_replication_slot " +
		"pg_copy_physical_replication_slot pg_replication_slot_advance pg_logical_slot_get_changes pg_logical_slot_get_binary_changes " +
		"pg_replication_origin_create pg_replication_origin_drop pg_replication_origin_advance pg_replication_origin_session_setup " +
		"pg_replication_origin_session_reset pg_replication_origin_xact_setup pg_replication_origin_xact_reset " +
		"pg_stat_reset pg_stat_reset_shared pg_stat_reset_single_table_counters pg_stat_reset_single_function_counters pg_stat_reset_slru " +
		"pg_stat_reset_replication_slot pg_stat_reset_subscription_stats pg_stat_statements_reset " +
		"lo_truncate lo_truncate64 pg_wal_replay_pause pg_wal_replay_resume pg_backup_start pg_backup_stop pg_start_backup pg_stop_backup " +
		"pg_import_system_collations lo_creat pg_file_unlink pg_file_rename txid_current pg_current_xact_id"),
	MySQL:  setOf("get_lock release_lock release_all_locks sleep benchmark nextval setval lastval"),
	SQLite: setOf("load_extension"),
	// SQL Server's rowset functions that reach other servers or the
	// server's files.
	TSQL: setOf("openrowset opendatasource openquery"),
	// Oracle's types and packages that fetch a URL from the server:
	// UriFactory's URIs fetch on GETCLOB as HTTPURITYPE does.
	Oracle: setOf("httpuritype urifactory apex_web_service"),
}

// crdbInternalReads are the CockroachDB crdb_internal functions known
// only to read: any other, called by its qualified name, which alone
// reaches it, counts as a write, as one a later version adds.
var crdbInternalReads = setOf("node_id cluster_id cluster_name active_version node_executable_version release_series is_at_least_version " +
	"locality_value pretty_key pretty_span pretty_value table_span index_span range_stats range_stats_with_errors " +
	"lease_holder lease_holder_with_errors fingerprint show_create_all_routines show_create_all_schemas " +
	"show_create_all_tables show_create_all_triggers show_create_all_types")

// ybReads are the YugabyteDB yb_ functions known only to read, as of
// 2025.2: any other function named yb_ counts as a write in the Postgres
// dialect, as one a later version adds, or a user's of that name.
var ybReads = setOf("yb_active_session_history yb_backend_heap_snapshot yb_backend_heap_snapshot_peak yb_catalog_version " +
	"yb_compute_row_ybctid yb_database_clones yb_get_current_hybrid_time_lsn yb_get_current_transaction " +
	"yb_get_current_transaction_priority yb_get_effective_transaction_isolation_level yb_get_percentile " +
	"yb_get_query_diagnostics_status yb_get_range_split_clause yb_get_tablet_metadata yb_getrusage yb_hash_code yb_heap_stats " +
	"yb_index_check yb_is_database_colocated yb_is_local_table yb_local_tablets yb_lock_status " +
	"yb_mem_usage yb_mem_usage_kb yb_mem_usage_sql yb_mem_usage_sql_b yb_mem_usage_sql_kb " +
	"yb_pg_stat_get_backend_allocated_mem_bytes yb_pg_stat_get_backend_catalog_version yb_pg_stat_get_backend_local_catalog_version " +
	"yb_pg_stat_get_backend_pss_mem_bytes yb_pg_stat_get_backend_rss_mem_bytes yb_pg_stat_get_queries " +
	"yb_pg_stat_plans_get_all_entries yb_pg_stat_plans_total_calls yb_pg_stat_plans_total_time " +
	"yb_server_cloud yb_server_region yb_server_zone yb_servers yb_servers_metrics yb_stat_auto_analyze " +
	"yb_table_properties yb_wait_event_desc")

// quackReads are DuckDB's quack extension functions known only to read,
// as of DuckDB 2.0.1: any other function named quack_ counts as a write,
// as quack_query runs any statement on a server, quack_serve starts one,
// and quack_cancel stops a statement.
var quackReads = setOf("quack_connection_id quack_server_list quack_active_connections quack_uri_parser")

// motherduckReads are MotherDuck's md_ functions known only to read: any
// other counts as a write, as md_interrupt_server_connection stops
// another client's statement.
var motherduckReads = setOf("md_active_server_connections md_current_client_connection_id")

// timescaleWrites are TimescaleDB's functions, of its extension's schema
// and timescaledb_experimental, of 2.x up to 2.31, that change hypertables,
// chunks, jobs, data nodes or the restore state. Its procedures run by
// CALL, a write already; refresh_continuous_aggregate is listed for the
// versions that had it as a function. Some run on a read-only session
// (reorder_chunk, remove_all_policies), so this check is what refuses
// them there.
var timescaleWrites = setOf("create_hypertable create_distributed_hypertable add_dimension set_chunk_time_interval " +
	"set_partitioning_interval set_number_partitions set_integer_now_func set_adaptive_chunking refresh_continuous_aggregate " +
	"attach_tablespace detach_tablespace detach_tablespaces " +
	"drop_chunks compress_chunk decompress_chunk reorder_chunk move_chunk enable_chunk_skipping disable_chunk_skipping " +
	"add_job alter_job delete_job add_retention_policy remove_retention_policy add_compression_policy remove_compression_policy " +
	"add_continuous_aggregate_policy remove_continuous_aggregate_policy add_reorder_policy remove_reorder_policy " +
	"add_compaction_policy remove_compaction_policy add_policies alter_policies remove_policies remove_all_policies " +
	"timescaledb_pre_restore timescaledb_post_restore add_data_node delete_data_node attach_data_node detach_data_node " +
	"alter_data_node distributed_exec set_replication_factor create_distributed_restore_point block_new_chunks allow_new_chunks " +
	"subscription_exec")

// functionRule says which functions of an engine family count as writes in
// a dialect: those of schema, or of a schema starting with it when
// schemaPrefix, or of any schema, qualified or not, when it is "", and
// whose name starts with namePrefix. With writes, those listed are
// writes; otherwise all but the reads. With byPackage, reads names
// "schema.name", or "schema.*" for all of a schema's, as an Oracle
// package's functions are named, and a call without parentheses counts.
type functionRule struct {
	dialect       Dialect
	schema        string
	schemaPrefix  bool
	namePrefix    string
	reads, writes map[string]bool
	byPackage     bool
}

// functionRules are the engine families' functions, and SQL Server's
// system procedures, which a later version may add to, so that most count
// as writes unless known to read.
var functionRules = []functionRule{
	// YugabyteDB's yb_ functions, or a user's of that name.
	{dialect: Postgres, namePrefix: "yb_", reads: ybReads},
	{dialect: Postgres, writes: timescaleWrites},
	// DuckDB's quack_ functions (DuckDB lexes as Postgres), or a user's of
	// that name.
	{dialect: Postgres, namePrefix: "quack_", reads: quackReads},
	// MotherDuck's md_ functions, or a user's of that name.
	{dialect: Postgres, namePrefix: "md_", reads: motherduckReads},
	// CockroachDB's crdb_internal, which only its qualified name reaches.
	{dialect: Postgres, schema: "crdb_internal", reads: crdbInternalReads},
	// TimescaleDB's internal schemas, _timescaledb_functions and the like.
	{dialect: Postgres, schema: "_timescaledb_", schemaPrefix: true},
	// SQL Server's system procedures, run by EXECUTE (tsqlProcedureReads).
	{dialect: TSQL, namePrefix: "sp_", reads: tsqlProcedureReads},
	{dialect: TSQL, namePrefix: "xp_", reads: tsqlProcedureReads},
	// Oracle's DBMS_ and UTL_ packages, whose functions may lock, send,
	// schedule or write in an autonomous transaction; a function of either
	// name outside them; and the SYS schema's functions.
	{dialect: Oracle, schema: "dbms_", schemaPrefix: true, reads: oracleReads, byPackage: true},
	{dialect: Oracle, schema: "utl_", schemaPrefix: true, reads: oracleReads, byPackage: true},
	{dialect: Oracle, namePrefix: "dbms_"},
	{dialect: Oracle, namePrefix: "utl_"},
	{dialect: Oracle, schema: "sys", reads: oracleSysReads},
}

// writesCall reports whether the rule makes a call of name, lower case,
// qualified by schema, a write: undecoded when the schema is a U& name not
// decoded under a UESCAPE, which may be any.
func (r functionRule) writesCall(name, schema string, undecoded bool) bool {
	switch {
	case !strings.HasPrefix(name, r.namePrefix):
		return false
	case r.schema == "" || undecoded:
	case r.schemaPrefix && !strings.HasPrefix(strings.ToLower(schema), r.schema):
		return false
	case !r.schemaPrefix && !strings.EqualFold(schema, r.schema):
		return false
	}
	if r.writes != nil {
		return r.writes[name]
	}
	if r.byPackage {
		schema = strings.ToLower(schema)
		return !r.reads[schema+"."+name] && !r.reads[schema+".*"]
	}
	return !r.reads[name]
}

// sideEffectCall returns the first function in toks, called anywhere, that
// changes state on dialect d, or MySQL's or T-SQL's NEXT VALUE FOR, which
// takes a sequence's next value, or "". Quoted
// names are decoded first; with a UESCAPE anywhere, whose escapes are not
// decoded, any call to a U& name counts.
func sideEffectCall(toks []Token, d Dialect) string {
	if d == Oracle {
		return oracleSideEffect(toks)
	}
	fns := sideEffectFunctions[d]
	uescape := false
	for _, t := range toks {
		if word(t) == "UESCAPE" {
			uescape = true
		}
	}
	for i := 0; i+1 < len(toks); i++ {
		t := toks[i]
		if (d == MySQL || d == TSQL) && i+2 < len(toks) && word(t) == "NEXT" && word(toks[i+1]) == "VALUE" && word(toks[i+2]) == "FOR" {
			return "NEXT VALUE FOR"
		}
		open := i + 1
		if word(toks[open]) == "UESCAPE" {
			open += 2
		}
		if open >= len(toks) || !isPunct(toks[open], "(") {
			continue
		}
		name := ""
		switch t.Kind {
		case Keyword, Identifier:
			name = t.Text
		case QuotedIdent:
			if uescape && len(t.Text) > 1 && (t.Text[0] == 'U' || t.Text[0] == 'u') && t.Text[1] == '&' {
				return t.Text
			}
			name = DecodeQuoted(t.Text, d)
		}
		name = strings.ToLower(name)
		if fns[name] {
			return name
		}
		schema, undecoded := qualifierOf(toks, i, uescape)
		for _, r := range functionRules {
			switch {
			case r.dialect != d || !r.writesCall(name, schema, undecoded):
			case r.schema == "" || r.schemaPrefix && undecoded:
				return name
			case r.schemaPrefix:
				return schema + "." + name
			default:
				return r.schema + "." + name
			}
		}
	}
	return ""
}

// qualifierOf returns the schema qualifying the name toks[i], decoded, or
// reports that a U& name, not decoded under a UESCAPE, qualifies it.
func qualifierOf(toks []Token, i int, uescape bool) (schema string, undecoded bool) {
	if i < 2 || !isPunct(toks[i-1], ".") {
		return "", false
	}
	q := i - 2
	if q >= 2 && word(toks[q-1]) == "UESCAPE" {
		q -= 2
	}
	if t := toks[q].Text; uescape && toks[q].Kind == QuotedIdent && len(t) > 1 && (t[0] == 'U' || t[0] == 'u') && t[1] == '&' {
		return "", true
	}
	return DecodeQuoted(toks[q].Text, Postgres), false
}
