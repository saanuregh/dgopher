package db

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/redis/rueidis"
)

// CommandDoc is the help of a Redis command, as its server documents it.
type CommandDoc struct {
	Name    string // upper case, with its container: "CONFIG GET"
	Summary string
	Since   string
	Group   string
	// Syntax is its arguments as redis-cli writes them: optional ones in
	// brackets, choices split by |, repeated ones followed by ….
	Syntax string
}

// CommandDocs reads the help of every command the server has, by name,
// once; nil, without an error, from a server without COMMAND DOCS (Redis
// before 7).
func (k *KV) CommandDocs(ctx context.Context) (map[string]CommandDoc, error) {
	k.docsMu.Lock()
	defer k.docsMu.Unlock()
	if k.docs != nil {
		return k.docs, nil
	}
	msg, err := k.Client.Do(ctx, k.Client.B().CommandDocs().Build()).ToMessage()
	if _, refused := rueidis.IsRedisErr(err); refused {
		return nil, nil // an older server, or COMMAND refused
	}
	if err != nil {
		return nil, err
	}
	docs := map[string]CommandDoc{}
	for name, doc := range asMap(msg) {
		addDoc(docs, name, doc)
	}
	k.docs = docs
	return docs, nil
}

// addDoc adds a command's help, and its subcommands'.
func addDoc(docs map[string]CommandDoc, name string, msg rueidis.RedisMessage) {
	fields := asMap(msg)
	text := func(key string) string { return fieldString(fields, key) }
	d := CommandDoc{Name: strings.ToUpper(strings.ReplaceAll(name, "|", " ")), Summary: text("summary"), Since: text("since"), Group: text("group")}
	if args, ok := fields["arguments"]; ok {
		list, _ := args.ToArray()
		d.Syntax = argsSyntax(list, " ")
	}
	docs[d.Name] = d
	if subs, ok := fields["subcommands"]; ok {
		for sub, doc := range asMap(subs) {
			addDoc(docs, sub, doc)
		}
	}
}

// argsSyntax writes arguments as redis-cli does, joined by sep.
func argsSyntax(args []rueidis.RedisMessage, sep string) string {
	parts := make([]string, 0, len(args))
	for _, a := range args {
		fields := asMap(a)
		text := func(key string) string { return fieldString(fields, key) }
		var flags []string
		if f, ok := fields["flags"]; ok {
			flags, _ = f.AsStrSlice()
		}
		var s string
		typ := text("type")
		switch typ {
		case "pure-token":
			s = text("token")
		case "block", "oneof":
			var nested []rueidis.RedisMessage
			if m, ok := fields["arguments"]; ok {
				nested, _ = m.ToArray()
			}
			inner := " "
			if typ == "oneof" {
				inner = " | "
			}
			s = argsSyntax(nested, inner)
		default:
			s = text("display_text")
			if s == "" {
				s = text("name")
			}
		}
		if typ != "pure-token" && text("token") != "" {
			s = text("token") + " " + s
		}
		if slices.Contains(flags, "multiple") {
			repeat := s
			if slices.Contains(flags, "multiple_token") && text("token") != "" {
				repeat = text("token") + " " + strings.TrimPrefix(s, text("token")+" ")
			}
			s += " [" + repeat + " ...]"
		}
		if slices.Contains(flags, "optional") {
			s = "[" + s + "]"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, sep)
}

// asMap reads a reply of names and values: a map in RESP3, an array of
// pairs in RESP2.
func asMap(m rueidis.RedisMessage) map[string]rueidis.RedisMessage {
	if out, err := m.AsMap(); err == nil {
		return out
	}
	list, _ := m.ToArray()
	out := make(map[string]rueidis.RedisMessage, len(list)/2)
	for i := 0; i+1 < len(list); i += 2 {
		if k, err := list[i].ToString(); err == nil {
			out[k] = list[i+1]
		}
	}
	return out
}

// fieldString is a reply's field as text, "" when it has none.
func fieldString(fields map[string]rueidis.RedisMessage, name string) string {
	m, ok := fields[name]
	if !ok {
		return ""
	}
	s, _ := m.ToString()
	return s
}

// fieldInt is a reply's field as a number, otherwise when it has none, or
// it is not one, as a lag the server cannot tell.
func fieldInt(fields map[string]rueidis.RedisMessage, name string, otherwise int64) int64 {
	m, ok := fields[name]
	if !ok {
		return otherwise
	}
	n, err := m.AsInt64()
	if err != nil {
		return otherwise
	}
	return n
}

// DocFor finds the help of the command a line of the console starts with:
// a container's subcommand where the line names one.
func DocFor(docs map[string]CommandDoc, args []string) (CommandDoc, bool) {
	if len(args) == 0 {
		return CommandDoc{}, false
	}
	name := strings.ToUpper(args[0])
	if len(args) > 1 {
		if d, ok := docs[name+" "+strings.ToUpper(args[1])]; ok {
			return d, true
		}
	}
	d, ok := docs[name]
	return d, ok
}

// CompleteCommand lists the commands, not subcommands, whose names start
// with prefix, in order.
func CompleteCommand(docs map[string]CommandDoc, prefix string) []string {
	prefix = strings.ToUpper(prefix)
	var out []string
	for name := range docs {
		if !strings.Contains(name, " ") && strings.HasPrefix(name, prefix) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// staticReadOnly lists the read-only commands of servers that hide
// COMMAND, as some hosted Redis do.
var staticReadOnly = map[string]bool{}

func init() {
	for _, c := range strings.Fields(`GET MGET STRLEN GETRANGE SUBSTR EXISTS TYPE TTL PTTL EXPIRETIME PEXPIRETIME
		HGET HMGET HGETALL HKEYS HVALS HLEN HEXISTS HSTRLEN HSCAN HRANDFIELD
		LRANGE LLEN LINDEX LPOS SMEMBERS SISMEMBER SMISMEMBER SCARD SRANDMEMBER SSCAN SINTER SUNION SDIFF SINTERCARD
		ZRANGE ZRANGEBYSCORE ZREVRANGE ZREVRANGEBYSCORE ZRANGEBYLEX ZREVRANGEBYLEX ZCARD ZSCORE ZMSCORE ZRANK ZREVRANK ZCOUNT ZLEXCOUNT ZSCAN ZRANDMEMBER ZINTER ZUNION ZDIFF
		XRANGE XREVRANGE XLEN XINFO XPENDING XREAD
		SCAN KEYS RANDOMKEY DBSIZE INFO PING ECHO TIME LASTSAVE OBJECT MEMORY DUMP
		BITCOUNT BITPOS GETBIT PFCOUNT GEOPOS GEODIST GEOHASH GEORADIUS_RO GEORADIUSBYMEMBER_RO GEOSEARCH
		SELECT CLIENT HELLO AUTH COMMAND LOLWUT ROLE SLOWLOG LATENCY`) {
		staticReadOnly[c] = true
	}
}

// readOnlySubcommands are the subcommands that only read, of the commands
// that also have some that change the server.
var readOnlySubcommands = map[string][]string{
	"CLIENT":  {"LIST", "INFO", "ID", "GETNAME", "TRACKINGINFO", "GETREDIR"},
	"SLOWLOG": {"GET", "LEN", "HELP"},
	// Valkey's log of slow commands and large requests and replies.
	"COMMANDLOG": {"GET", "LEN", "HELP"},
	"LATENCY":    {"LATEST", "HISTORY", "DOCTOR", "GRAPH", "HISTOGRAM", "HELP"},
	"MEMORY":     {"USAGE", "STATS", "DOCTOR", "MALLOC-STATS", "HELP"},
	"CONFIG":     {"GET", "HELP"},
	"OBJECT":     {"ENCODING", "FREQ", "IDLETIME", "REFCOUNT", "HELP"},
	"COMMAND":    {"", "COUNT", "DOCS", "INFO", "LIST", "GETKEYS", "GETKEYSANDFLAGS", "HELP"},
	"ACL":        {"WHOAMI", "CAT", "HELP"},
	"CLUSTER":    {"INFO", "NODES", "SHARDS", "SLOTS", "MYID", "KEYSLOT", "COUNTKEYSINSLOT", "HELP"},
	"SCRIPT":     {"EXISTS", "HELP"},
	"XINFO":      {"STREAM", "GROUPS", "CONSUMERS", "HELP"},
}

// HasCommand reports whether the server's command table has a command,
// as a module's; false when the server hides COMMAND.
func (k *KV) HasCommand(name string) bool { return k.commands[name] }

// IsReadOnly reports whether a command, with its arguments, only reads.
func (k *KV) IsReadOnly(args ...string) bool {
	if len(args) == 0 {
		return true
	}
	cmd := strings.ToUpper(args[0])
	if subs, ok := readOnlySubcommands[cmd]; ok {
		sub := ""
		if len(args) > 1 {
			sub = strings.ToUpper(args[1])
		}
		return slices.Contains(subs, sub)
	}
	switch cmd {
	case "PING", "INFO", "ROLE", "ECHO", "TIME", "DBSIZE", "LOLWUT":
		return true
	}
	if k.readOnly != nil {
		return k.readOnly[cmd]
	}
	return staticReadOnly[cmd]
}

// StatefulCommand says why a command cannot run on the pool of
// connections that a console and a key browser share, "" when it can: it
// would change one connection's state, which the next commands, sent on
// any connection, would not see, or would see by chance.
func StatefulCommand(args []string) string {
	if len(args) == 0 {
		return ""
	}
	switch strings.ToUpper(args[0]) {
	case "SELECT":
		return "SELECT would switch only one connection of the pool: open another connection with that database index instead."
	case "AUTH", "HELLO", "RESET", "QUIT":
		return strings.ToUpper(args[0]) + " changes the connection itself: edit the connection's settings instead."
	case "MULTI", "EXEC", "DISCARD", "WATCH", "UNWATCH":
		return "Transactions need one connection for all their commands, which this console does not hold: use a script (EVAL) instead."
	case "SUBSCRIBE", "PSUBSCRIBE", "SSUBSCRIBE", "MONITOR", "SYNC", "PSYNC":
		return strings.ToUpper(args[0]) + " takes the connection over, which this console does not support."
	case "UNSUBSCRIBE", "PUNSUBSCRIBE", "SUNSUBSCRIBE":
		return strings.ToUpper(args[0]) + " changes one connection's subscriptions, which this console does not support."
	case "READONLY", "READWRITE", "ASKING":
		return strings.ToUpper(args[0]) + " changes one connection of the pool only."
	case "CLIENT":
		if len(args) > 1 {
			switch strings.ToUpper(args[1]) {
			case "REPLY", "TRACKING", "SETNAME", "NO-EVICT", "NO-TOUCH", "CACHING", "SETINFO", "CAPA":
				return "CLIENT " + strings.ToUpper(args[1]) + " changes one connection of the pool only."
			}
		}
	}
	return ""
}

// RiskOf says why a command deserves a confirmation on every environment,
// "" when it does not.
func RiskOf(args []string) string {
	if len(args) == 0 {
		return ""
	}
	switch strings.ToUpper(args[0]) {
	case "FLUSHALL":
		return "FLUSHALL deletes every key of every database on the server."
	case "FLUSHDB":
		return "FLUSHDB deletes every key of the database."
	case "KEYS":
		return "KEYS walks every key while the server waits, which stalls a large production server; the key browser uses SCAN instead."
	case "SHUTDOWN":
		return "SHUTDOWN stops the server."
	case "DEBUG":
		return "DEBUG can crash or stall the server."
	case "CONFIG":
		if len(args) > 1 && !strings.EqualFold(args[1], "GET") && !strings.EqualFold(args[1], "HELP") {
			return "CONFIG changes the server's configuration."
		}
	case "SWAPDB":
		return "SWAPDB exchanges two whole databases."
	case "SCRIPT", "FUNCTION":
		if len(args) > 1 && strings.EqualFold(args[1], "FLUSH") {
			return "This removes every script or function of the server."
		}
		if len(args) > 1 && strings.EqualFold(args[0], "FUNCTION") && strings.EqualFold(args[1], "DELETE") {
			return "FUNCTION DELETE removes a library of functions that clients may call."
		}
	case "FAILOVER":
		return "FAILOVER hands the master's role to a replica."
	case "CLUSTER":
		if len(args) > 1 {
			switch strings.ToUpper(args[1]) {
			case "RESET":
				return "CLUSTER RESET makes the node leave the cluster."
			case "FAILOVER":
				return "CLUSTER FAILOVER makes this replica take over from its master."
			case "FORGET":
				return "CLUSTER FORGET removes a node from this node's view of the cluster."
			}
		}
	case "ACL":
		if len(args) > 1 {
			switch strings.ToUpper(args[1]) {
			case "DELUSER":
				return "ACL DELUSER deletes users and disconnects their clients."
			case "SETUSER":
				return "ACL SETUSER changes users and their permissions on the server."
			case "LOAD":
				return "ACL LOAD reloads all users and permissions from the server's ACL file."
			}
		}
	case "MODULE":
		if len(args) > 1 {
			switch strings.ToUpper(args[1]) {
			case "UNLOAD":
				return "MODULE UNLOAD removes a module whose commands and keys clients may use."
			case "LOAD", "LOADEX":
				return "MODULE " + strings.ToUpper(args[1]) + " loads native code into the server."
			}
		}
	case "SAVE":
		return "SAVE blocks every client until the database is written to disk; BGSAVE does not."
	case "CLIENT":
		if len(args) > 1 && strings.EqualFold(args[1], "KILL") {
			return "CLIENT KILL disconnects other clients."
		}
		if len(args) > 1 && strings.EqualFold(args[1], "PAUSE") {
			return "CLIENT PAUSE stops every client of the server."
		}
	case "REPLICAOF", "SLAVEOF":
		return "This changes the server's replication."
	case "MIGRATE":
		return "MIGRATE moves keys to another server."
	}
	return ""
}

// isBlocking reports whether a command can wait on the server; it then
// takes a connection of its own, as the shared one would hold every other
// command behind it.
func isBlocking(args []string) bool {
	switch strings.ToUpper(args[0]) {
	case "BLPOP", "BRPOP", "BLMOVE", "BRPOPLPUSH", "BZPOPMIN", "BZPOPMAX", "BLMPOP", "BZMPOP", "WAIT", "WAITAOF":
		return true
	case "XREAD", "XREADGROUP":
		return slices.ContainsFunc(args[1:], func(a string) bool { return strings.EqualFold(a, "BLOCK") })
	}
	return false
}

// SplitCommand splits a console line into arguments as redis-cli does:
// by spaces, with "double" quotes (and their backslash escapes) and
// 'single' quotes keeping spaces in one argument.
func SplitCommand(line string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inArg := false
	rs := []rune(line)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == '"' || r == '\'':
			quote := r
			inArg = true
			closed := false
			for i++; i < len(rs); i++ {
				c := rs[i]
				if c == quote {
					closed = true
					break
				}
				if c == '\\' && quote == '"' && i+1 < len(rs) {
					i++
					switch rs[i] {
					case 'n':
						cur.WriteRune('\n')
					case 't':
						cur.WriteRune('\t')
					case 'r':
						cur.WriteRune('\r')
					case 'x':
						if i+2 < len(rs) {
							if b, err := strconv.ParseUint(string(rs[i+1:i+3]), 16, 8); err == nil {
								cur.WriteByte(byte(b))
								i += 2
								continue
							}
						}
						cur.WriteRune('x')
					default:
						cur.WriteRune(rs[i])
					}
					continue
				}
				cur.WriteRune(c)
			}
			if !closed {
				return nil, errors.New("unbalanced quotes")
			}
			if i+1 < len(rs) && !unicode.IsSpace(rs[i+1]) {
				return nil, errors.New("a closing quote must be followed by a space")
			}
		case unicode.IsSpace(r):
			if inArg {
				args = append(args, cur.String())
				cur.Reset()
				inArg = false
			}
		default:
			inArg = true
			cur.WriteRune(r)
		}
	}
	if inArg {
		args = append(args, cur.String())
	}
	return args, nil
}

// CommandLine is a command of a file of commands, with its line.
type CommandLine struct {
	Line int
	Args []string
}

// SplitCommands reads a file of commands, one a line as the console takes
// them; empty lines and those starting with # are passed over.
func SplitCommands(text string) ([]CommandLine, error) {
	var out []CommandLine
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		args, err := SplitCommand(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		out = append(out, CommandLine{Line: i + 1, Args: args})
	}
	return out, nil
}

// FormatReply writes a reply as redis-cli shows it.
func FormatReply(v any) string {
	var b strings.Builder
	formatReply(&b, v, "")
	return strings.TrimRight(b.String(), "\n")
}

func formatReply(b *strings.Builder, v any, indent string) {
	switch x := v.(type) {
	case nil:
		b.WriteString("(nil)\n")
	case int64:
		fmt.Fprintf(b, "(integer) %d\n", x)
	case string:
		b.WriteString(strconv.Quote(x) + "\n")
	case []any:
		if len(x) == 0 {
			b.WriteString("(empty array)\n")
			return
		}
		w := len(strconv.Itoa(len(x)))
		for i, item := range x {
			if i > 0 {
				b.WriteString(indent)
			}
			prefix := fmt.Sprintf("%*d) ", w, i+1)
			b.WriteString(prefix)
			formatReply(b, item, indent+strings.Repeat(" ", len(prefix)))
		}
	case error:
		b.WriteString("(error) " + x.Error() + "\n")
	default:
		fmt.Fprintf(b, "%v\n", x)
	}
}
