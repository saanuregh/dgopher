package db

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ChangeKind is what a pending change of a grid does.
type ChangeKind int

const (
	ChangeUpdate ChangeKind = iota
	ChangeInsert
	ChangeDelete
)

// Change is one row's pending change.
type Change struct {
	Kind ChangeKind
	// Key holds the values of the key columns as read from the database,
	// for updates and deletes.
	Key []any
	// Values maps columns to their new values: Typed values are given
	// as text the user typed, which the database converts; nil is NULL.
	Values map[string]any
}

// Typed is a value the user typed, which the statement casts to the
// column's type.
type Typed string

// defaultValue sets a column to its default, written as DEFAULT.
type defaultValue struct{}

// Default is the value of a change that sets a column to its default.
var Default = defaultValue{}

// Statement is a statement with its parameters.
type Statement struct {
	SQL  string
	Args []any
	// Want is the number of rows it must change, -1 for any. Updates and
	// deletes by key must change exactly one: more means the key is not
	// unique, and the change is rolled back.
	Want int64
}

// EditTarget is the table a grid edits.
type EditTarget struct {
	Dialect Dialect
	Schema  string
	Table   string
	Columns []Column // all the table's columns, in order
	Key     []string // the columns identifying a row
}

// KeyColumns returns the primary key of a table, or an error saying why
// its rows cannot be edited.
func KeyColumns(cols []Column) ([]string, error) {
	var key []string
	for _, c := range cols {
		if c.PrimaryKey {
			key = append(key, c.Name)
		}
	}
	if len(key) == 0 {
		return nil, errors.New("the table has no primary key, so a row cannot be told apart from its duplicates: edit it with SQL")
	}
	return key, nil
}

func (t *EditTarget) column(name string) (Column, bool) {
	for _, c := range t.Columns {
		if c.Name == name {
			return c, true
		}
	}
	return Column{}, false
}

// value writes the placeholder of a value, cast to its column's type when
// the user typed it.
func (t *EditTarget) value(col Column, v any, args *[]any) string {
	if v == nil {
		return "NULL"
	}
	if v == Default {
		return "DEFAULT"
	}
	*args = append(*args, v)
	ph := t.Dialect.Placeholder(len(*args))
	typed, ok := v.(Typed)
	if !ok {
		return ph
	}
	(*args)[len(*args)-1] = string(typed)
	if isTextType(col.Type) {
		return ph
	}
	return rulesOfDialect(t.Dialect).CastParameter(ph, col.Type)
}

func (t *EditTarget) where(key []any, args *[]any) (string, error) {
	if len(key) != len(t.Key) {
		return "", fmt.Errorf("a row's key has %d values, the table's %d columns", len(key), len(t.Key))
	}
	var parts []string
	for i, name := range t.Key {
		if key[i] == nil {
			return "", fmt.Errorf("the key column %s is NULL", name)
		}
		*args = append(*args, key[i])
		ph := t.Dialect.Placeholder(len(*args))
		if col, ok := t.column(name); ok {
			ph = rulesOfDialect(t.Dialect).KeyParameter(ph, col.Type)
		}
		parts = append(parts, t.Dialect.Quote(name)+" = "+ph)
	}
	return strings.Join(parts, " AND "), nil
}

// Statements turns changes into statements, in the order given.
func (t *EditTarget) Statements(changes []Change) ([]Statement, error) {
	table := QualifiedName(t.Dialect, t.Schema, t.Table)
	var out []Statement
	for _, ch := range changes {
		var args []any
		var cols []Column
		for _, c := range t.Columns {
			if _, ok := ch.Values[c.Name]; ok {
				cols = append(cols, c)
			}
		}
		if len(cols) != len(ch.Values) {
			for name := range ch.Values {
				if _, ok := t.column(name); !ok {
					return nil, fmt.Errorf("no column %q in %s", name, t.Table)
				}
			}
		}
		switch ch.Kind {
		case ChangeUpdate:
			if len(cols) == 0 {
				continue
			}
			var sets []string
			for _, c := range cols {
				sets = append(sets, t.Dialect.Quote(c.Name)+" = "+t.value(c, ch.Values[c.Name], &args))
			}
			where, err := t.where(ch.Key, &args)
			if err != nil {
				return nil, err
			}
			out = append(out, Statement{SQL: "UPDATE " + table + " SET " + strings.Join(sets, ", ") + " WHERE " + where, Args: args, Want: 1})
		case ChangeInsert:
			if len(cols) == 0 {
				insert := rulesOfDialect(t.Dialect).InsertDefaultRowSQL(table)
				if insert == "" && len(t.Columns) > 0 {
					// An engine without DEFAULT VALUES, as Oracle: the first
					// column's default, which leaves the others theirs.
					insert = "INSERT INTO " + table + " (" + t.Dialect.Quote(t.Columns[0].Name) + ") VALUES (DEFAULT)"
				}
				out = append(out, Statement{SQL: insert, Want: 1})
				continue
			}
			var names, vals []string
			for _, c := range cols {
				names = append(names, t.Dialect.Quote(c.Name))
				vals = append(vals, t.value(c, ch.Values[c.Name], &args))
			}
			out = append(out, Statement{SQL: "INSERT INTO " + table + " (" + strings.Join(names, ", ") + ") VALUES (" + strings.Join(vals, ", ") + ")", Args: args, Want: 1})
		case ChangeDelete:
			where, err := t.where(ch.Key, &args)
			if err != nil {
				return nil, err
			}
			out = append(out, Statement{SQL: "DELETE FROM " + table + " WHERE " + where, Args: args, Want: 1})
		}
	}
	return out, nil
}

// ExistingRowChanges counts the statements, as Statements writes them,
// that change or delete a row already there, rather than add one.
func ExistingRowChanges(stmts []Statement) int {
	n := 0
	for _, s := range stmts {
		if strings.HasPrefix(s.SQL, "UPDATE ") || strings.HasPrefix(s.SQL, "DELETE ") {
			n++
		}
	}
	return n
}

// Preview writes a statement with its parameters inlined, for the user to
// read before applying it. It is never executed.
func (s Statement) Preview() string { return s.inline(previewLiteral) }

// Script writes a statement with its parameters as literals of an engine,
// for the user to read, edit and run as SQL.
func (s Statement) Script(e Engine) string {
	return s.inline(func(v any) string {
		if t, ok := v.(Typed); ok {
			v = string(t)
		}
		return Literal(e, v)
	})
}

// inline writes the statement with each of its placeholders, $n, @pn, :n
// or ?, written by lit; those inside quotes or brackets are names, left as
// they are.
func (s Statement) inline(lit func(any) string) string {
	var b strings.Builder
	var quote rune
	next := 0
	for i := 0; i < len(s.SQL); i++ {
		c := rune(s.SQL[i])
		switch {
		case quote != 0:
			if c == quote && i+1 < len(s.SQL) && rune(s.SQL[i+1]) == quote {
				// a doubled quote, or ]], stands for one inside the name
				b.WriteByte(s.SQL[i])
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '`' || c == '\'':
			quote = c
		case c == '[':
			quote = ']'
		case c == '?' && next < len(s.Args):
			b.WriteString(lit(s.Args[next]))
			next++
			continue
		case c == '$' || c == '@' && i+1 < len(s.SQL) && s.SQL[i+1] == 'p' || c == ':' && i+1 < len(s.SQL) && s.SQL[i+1] >= '0' && s.SQL[i+1] <= '9':
			j := i + 1
			if c == '@' {
				j++
			}
			from := j
			for j < len(s.SQL) && s.SQL[j] >= '0' && s.SQL[j] <= '9' {
				j++
			}
			if n, err := strconv.Atoi(s.SQL[from:j]); err == nil && n >= 1 && n <= len(s.Args) {
				b.WriteString(lit(s.Args[n-1]))
				i = j - 1
				continue
			}
		}
		b.WriteByte(s.SQL[i])
	}
	return b.String() + ";"
}

func previewLiteral(v any) string {
	if IsNumeric(v) {
		return Display(v)
	}
	if v == nil {
		return "NULL"
	}
	return "'" + strings.ReplaceAll(Display(v), "'", "''") + "'"
}

// isTextType reports whether a column holds text, which a text parameter
// fills without a cast.
func isTextType(t string) bool {
	t = strings.ToLower(t)
	for _, p := range []string{"text", "character varying", "varchar", "character(", "char(", "name", "citext"} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return t == "character"
}

// ApplyEdits runs statements changing rows in a transaction of the
// session's own, which it commits. Each must change the rows its Want
// says, or none of them stays. each is told of every statement, by its
// index, as it ran. An open transaction refuses them.
func (s *Session) ApplyEdits(ctx context.Context, stmts []Statement, each func(i int, rows int64, took time.Duration, err error)) error {
	_, err := ApplyBatch(ctx, s, stmts, ApplyOptions{Ran: func(i int, rows int64, _ time.Time, took time.Duration, err error) {
		each(i, rows, took, err)
	}})
	return err
}

// ErrApplyStopped is a batch of edits stopped before its end
// (ApplyOptions.Stop), and rolled back.
var ErrApplyStopped = errors.New("stopped")

// ErrNoSavepoints refuses a batch of edits inside an open transaction on
// an engine without savepoints. Nothing is sent: SAVEPOINT would fail, and
// a failed change would abort the transaction it ran in.
var ErrNoSavepoints = errors.New("the engine has no savepoints")

// editsSavepoint is the savepoint a batch of edits runs behind inside the
// user's transaction.
const editsSavepoint = "dgopher_edits"

// ApplyOptions is how ApplyBatch runs a batch.
type ApplyOptions struct {
	// UserSession runs the batch among the user's statements on the
	// session: inside a transaction already open, behind a savepoint,
	// and, with the session's autocommit off (MySQL's), leaving the
	// batch's own transaction open as ManualCommit does. Without it, an
	// open transaction refuses the batch.
	UserSession bool
	// ManualCommit leaves the batch's own transaction open for the user
	// to commit.
	ManualCommit bool
	// Stop is asked before statement i, and, with i the batch's length,
	// before it ends: true stops the batch, rolled back (ErrApplyStopped).
	// A statement sent runs to its end.
	Stop func(i int) bool
	// Ran is told of each statement as it ran, err including a wrong row
	// count.
	Ran func(i int, rows int64, start time.Time, took time.Duration, err error)
	// WrongRows makes the error of statement i, which changed rows other
	// than its Want; by default it names the statement by its index.
	WrongRows func(i int, rows int64) error
}

// ApplyResult is how a batch ended.
type ApplyResult struct {
	// Committed is true when the batch's own transaction was committed;
	// a batch applied otherwise sits in a transaction still open.
	Committed bool
	// RollbackFailed is true when the batch failed and so did its
	// rollback, which the error reports: its changes may stay.
	RollbackFailed bool
	// SessionReset is true when the connection was lost or made again,
	// and what the session had set with it.
	SessionReset bool
}

// ApplyBatch runs statements changing rows in one transaction: its own,
// or, with UserSession, behind a savepoint in the one open. Each must
// change the rows its Want says, or the batch rolls back and none of it
// stays.
func ApplyBatch(ctx context.Context, sess *Session, stmts []Statement, opts ApplyOptions) (res ApplyResult, err error) {
	keepOpen := opts.ManualCommit || opts.UserSession && sess.AutocommitOff()
	engine := sess.db.Config.Engine
	began, saved := false, false
	switch {
	case sess.Tx() == TxNone:
		if err = sess.Begin(ctx); err == nil {
			began = true
		}
	case !opts.UserSession:
		err = errors.New("a transaction is open on this database: commit or roll it back first")
	case !engine.Savepoints():
		err = ErrNoSavepoints
	default:
		if _, err = sess.Exec(ctx, "SAVEPOINT "+editsSavepoint); err == nil {
			saved = true
		} else {
			err = fmt.Errorf("a transaction is open and %s cannot nest the changes in it (%w): commit or roll it back first", engine.Label(), err)
		}
	}
	for i := 0; err == nil && i < len(stmts); i++ {
		if opts.Stop != nil && opts.Stop(i) {
			err = ErrApplyStopped
			break
		}
		st := stmts[i]
		start := time.Now()
		var n int64
		n, err = sess.ExecChange(ctx, st.SQL, st.Args...)
		if err == nil && st.Want >= 0 && n >= 0 && n != st.Want {
			if opts.WrongRows != nil {
				err = opts.WrongRows(i, n)
			} else {
				// Not the statement itself: its values may be hidden ones.
				err = fmt.Errorf("statement %d of %d changed %d rows instead of %d", i+1, len(stmts), n, st.Want)
			}
		}
		if opts.Ran != nil {
			opts.Ran(i, n, start, time.Since(start), err)
		}
	}
	// Stopped, or ctx ended, after the last change: they roll back, as
	// before it. Past this, the end is not cut short.
	stopped := opts.Stop != nil && opts.Stop(len(stmts))
	if err == nil && stopped {
		err = ErrApplyStopped
	}
	if err == nil {
		err = ctx.Err()
	}
	// A connection lost with the batch's transaction: the server rolled
	// it back. An undo would go to the connection made again and take
	// its one refusal (ErrSessionReset), which the user's next statement
	// must get instead.
	lost := errors.Is(err, ErrTxLost)
	// The rollback goes out on a context of its own: ctx ending stops
	// the batch.
	undo, cancelUndo := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancelUndo()
	// A COMMIT or RELEASE once sent is not cut short: cut, its outcome
	// would be unknown, and no rollback would follow.
	finish := context.WithoutCancel(ctx)
	var undoErr error
	switch {
	case lost:
	case err != nil && began:
		undoErr = sess.Rollback(undo)
	case err != nil && saved:
		if _, undoErr = sess.Exec(undo, "ROLLBACK TO SAVEPOINT "+editsSavepoint); undoErr == nil {
			_, undoErr = sess.Exec(undo, "RELEASE SAVEPOINT "+editsSavepoint)
		}
	case saved:
		_, err = sess.Exec(finish, "RELEASE SAVEPOINT "+editsSavepoint)
	case began && !keepOpen:
		if err = sess.Commit(finish); err == nil {
			res.Committed = true
		} else if sess.Tx() != TxNone {
			// A COMMIT that failed and left the transaction open, as
			// SQL Server's implicit one (ErrStillOpen).
			undoErr = sess.Rollback(undo)
		}
	}
	res.SessionReset = lost || errors.Is(err, ErrSessionReset) || errors.Is(undoErr, ErrSessionReset)
	if errors.Is(undoErr, ErrTxLost) || errors.Is(undoErr, ErrSessionReset) {
		// The server rolled back as the connection went: the undo,
		// refused on the connection made again, had nothing left.
		undoErr = nil
	}
	if undoErr != nil {
		err = withRollbackFailure(err, undoErr)
		res.RollbackFailed = true
	}
	return res, err
}

// withRollbackFailure reports err with the failed rollback that followed
// it, keeping both as sources.
func withRollbackFailure(err, rollbackErr error) error {
	return fmt.Errorf("%w\nThe rollback failed too: %w", err, rollbackErr)
}
