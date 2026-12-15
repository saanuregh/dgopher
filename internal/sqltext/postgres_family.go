package sqltext

import (
	"slices"
	"strings"
)

// withBracketStatements returns a raised to the strictest class and danger
// of the statements CockroachDB's "[ <statement> ]" data sources in toks
// run: a '[' before a statement's verb, unless it follows what an array
// subscript follows, a name, a value or a closing bracket, or the word is
// a value in a list.
func withBracketStatements(a Analysis, toks []Token, d Dialect, r reading) Analysis {
	for i := 0; i+1 < len(toks); i++ {
		if !isPunct(toks[i], "[") {
			continue
		}
		if _, verb := verbClasses[word(toks[i+1])]; !verb || i > 0 && subscripted(toks[i-1]) || i+2 < len(toks) && listed(toks[i+2]) {
			continue
		}
		end, depth := i, 0
		for ; end < len(toks); end++ {
			if isPunct(toks[end], "[") {
				depth++
			} else if isPunct(toks[end], "]") {
				if depth--; depth == 0 {
					break
				}
			}
		}
		if *r.left -= toks[min(end, len(toks)-1)].End - toks[i].Start; *r.left < 0 {
			return Analysis{Class: Write, Verb: a.Verb, Dangerous: true, Reason: "it holds too much code to check"}
		}
		inner := classifyTokens(toks[i+1:end], d, r.nested())
		a = raise(a, inner, raising{prefix: "in a [ ] data source, "})
		i = end
	}
	return a
}

// listed reports whether t, after the first word in brackets, makes the
// word a value, as in DuckDB's list [start, stop], not a statement's verb.
func listed(t Token) bool {
	return t.Kind == Punct && strings.Contains(",]:.[)", t.Text) || t.Kind == Operator && t.Text != "*" && t.Text != "-"
}

// subscripted reports whether a '[' after t opens an array subscript.
func subscripted(t Token) bool {
	switch t.Kind {
	case Identifier, QuotedIdent, String, Number, Param:
		return true
	}
	return isPunct(t, ")") || isPunct(t, "]") || word(t) == "ARRAY"
}

// fileSettings are the DuckDB settings whose value names a file or a
// directory DuckDB then writes to.
var fileSettings = setOf("log_query_path profiling_output profile_output http_logging_output temp_directory extension_directory extension_directories secret_directory home_directory")

// setsFile reports whether a SET or RESET, after any SESSION, LOCAL or
// GLOBAL, changes one of fileSettings. DuckDB reads as Postgres.
func setsFile(toks []Token) bool {
	i := settingAt(toks)
	if i < 0 {
		return false
	}
	name := toks[i].Text
	if toks[i].Kind == QuotedIdent {
		name = DecodeQuoted(name, Postgres)
	}
	return fileSettings[strings.ToLower(name)]
}

// searchesInternalSchema reports whether a SET, after any SESSION or
// LOCAL, puts a schema of the functionRules on the search path, as
// CockroachDB's crdb_internal or a TimescaleDB internal schema, where
// their functions are then called by their names alone: search_path or
// schema set to a value that names one, as quoting q reads it. With a
// UESCAPE, whose escapes are not decoded, any such SET does.
func searchesInternalSchema(toks []Token, q quoting) bool {
	i := settingAt(toks)
	if i < 0 {
		return false
	}
	uescape := hasWord(toks, "UESCAPE")
	if name := strings.ToLower(DecodeQuoted(toks[i].Text, Postgres)); name != "search_path" && name != "schema" && !uescape {
		return false
	}
	for _, t := range toks[i+1:] {
		text := strings.ToLower(codeText(t, Postgres, q))
		if uescape || slices.ContainsFunc(functionRules, func(r functionRule) bool {
			return r.dialect == Postgres && r.schema != "" && strings.Contains(text, r.schema)
		}) {
			return true
		}
	}
	return false
}

// unsafeSettings are the session settings that loosen the server's own
// guards: CockroachDB's allow_unsafe_internals opens crdb_internal and
// system to the session; YugabyteDB's yb_disable_transactional_writes
// writes outside transactions, and yb_enable_upsert_mode makes INSERT
// overwrite rows, skipping unique and foreign key checks; TimescaleDB's
// timescaledb.restoring turns off what makes hypertables work, so that
// their inserts land in no chunk; DuckDB's extension, secret, and
// external-access settings control code loading and lockdown boundaries.
var unsafeSettings = setOf("allow_unsafe_internals yb_disable_transactional_writes yb_enable_upsert_mode timescaledb.restoring autoinstall_known_extensions autoload_known_extensions allow_community_extensions allow_unsigned_extensions custom_extension_repository autoinstall_extension_repository allow_persistent_secrets enable_external_access")

// changesUnsafeSetting reports whether a SET or RESET changes one of the
// unsafeSettings, named by its first name or its whole dotted one, or,
// with a UESCAPE, whose escapes are not decoded, any setting.
func changesUnsafeSetting(toks []Token) bool {
	i := settingAt(toks)
	if i < 0 {
		return false
	}
	first := strings.ToLower(DecodeQuoted(toks[i].Text, Postgres))
	name := first
	for i+2 < len(toks) && isPunct(toks[i+1], ".") {
		i += 2
		name += "." + strings.ToLower(DecodeQuoted(toks[i].Text, Postgres))
	}
	return hasWord(toks, "UESCAPE") || unsafeSettings[first] || unsafeSettings[name]
}

// settingAt returns the index of the setting a SET or RESET names, after
// any SESSION, LOCAL or GLOBAL, or -1.
func settingAt(toks []Token) int {
	i := 1
	if i < len(toks) {
		switch word(toks[i]) {
		case "SESSION", "LOCAL", "GLOBAL":
			i++
		}
	}
	if i >= len(toks) {
		return -1
	}
	return i
}
