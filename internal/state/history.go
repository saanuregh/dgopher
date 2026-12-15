package state

import (
	"database/sql"
	"time"

	"dgopher/internal/redact"
)

// HistoryEntry is one executed query, kept in a project's state file.
type HistoryEntry struct {
	Time         time.Time     `json:"time"`
	ConnectionID string        `json:"connectionId"`
	Connection   string        `json:"connection"`
	Database     string        `json:"database,omitempty"`
	SQL          string        `json:"sql"`
	Duration     time.Duration `json:"duration"`
	Rows         int64         `json:"rows"`
	Error        string        `json:"error,omitempty"`
	// AuditSeq is the number of the entry the audit log has of the same
	// run; 0 when there is none, as for entries older than the link.
	AuditSeq int64 `json:"auditSeq,omitempty"`
}

// AppendHistory adds an entry, its secrets redacted, and trims the
// history to the newest entries once it grows too large. An error may
// quote the statement it is about.
func (d *DB) AppendHistory(e HistoryEntry) error {
	e.Error = redact.Error(e.Error, e.SQL)
	e.SQL = redact.Secrets(e.SQL)
	d.closeMu.RLock()
	defer d.closeMu.RUnlock()
	if d.closed {
		return ErrClosed
	}
	d.historyMu.Lock()
	defer d.historyMu.Unlock()
	if err := insertHistory(d.sql, e); err != nil {
		return err
	}
	var n int
	if err := d.sql.QueryRow("SELECT count(*) FROM history").Scan(&n); err != nil || n <= historyMax {
		return err
	}
	_, err := d.sql.Exec("DELETE FROM history WHERE id NOT IN (SELECT id FROM history ORDER BY id DESC LIMIT ?)", historyKeep)
	return err
}

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func insertHistory(x execer, e HistoryEntry) error {
	_, err := x.Exec(`INSERT INTO history (time, connection_id, connection, database, sql, duration_ns, rows, error, audit_seq)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, e.Time.UTC().Format(time.RFC3339Nano), e.ConnectionID, e.Connection, e.Database, e.SQL, int64(e.Duration), e.Rows, e.Error, e.AuditSeq)
	return err
}

// History returns up to limit entries, newest first; limit <= 0 returns all.
func (d *DB) History(limit int) ([]HistoryEntry, error) {
	d.closeMu.RLock()
	defer d.closeMu.RUnlock()
	if d.closed {
		return nil, ErrClosed
	}
	if limit <= 0 {
		limit = -1
	}
	rows, err := d.sql.Query(`SELECT time, connection_id, connection, database, sql, duration_ns, rows, error, audit_seq
FROM history ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HistoryEntry
	for rows.Next() {
		var e HistoryEntry
		var at string
		var dur int64
		if err := rows.Scan(&at, &e.ConnectionID, &e.Connection, &e.Database, &e.SQL, &dur, &e.Rows, &e.Error, &e.AuditSeq); err != nil {
			return out, err
		}
		e.Time, _ = time.Parse(time.RFC3339Nano, at)
		e.Duration = time.Duration(dur)
		out = append(out, e)
	}
	return out, rows.Err()
}

// ClearHistory removes every entry.
func (d *DB) ClearHistory() error {
	d.closeMu.RLock()
	defer d.closeMu.RUnlock()
	if d.closed {
		return ErrClosed
	}
	_, err := d.sql.Exec("DELETE FROM history")
	return err
}
