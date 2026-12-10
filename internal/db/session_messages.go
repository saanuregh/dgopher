package db

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// messagesKey holds, in a statement's context, the messageLog of the
// session that runs it.
type messagesKey struct{}

// maxMessages is the most messages a session keeps until TakeMessages:
// a loop of PRINTs would otherwise fill memory.
const maxMessages = 1000

// messageLog keeps a session's messages, added as the driver reads them,
// and counts those past maxMessages.
type messageLog struct {
	mu      sync.Mutex
	text    []string
	dropped int
}

func (l *messageLog) add(msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.text) >= maxMessages {
		l.dropped++
		return
	}
	l.text = append(l.text, msg)
}

// addRead adds what messagesSQL read: lines each ended by a unit
// separator, then, when lines were left out, a record separator and
// their count.
func (l *messageLog) addRead(text string) {
	lines, more, _ := strings.Cut(text, "\x1e")
	for line := range strings.SplitSeq(strings.TrimSuffix(lines, unitSep), unitSep) {
		l.add(line)
	}
	if n, err := strconv.Atoi(more); err == nil && n > 0 {
		l.mu.Lock()
		l.dropped += n
		l.mu.Unlock()
	}
}

// TakeMessages returns the messages the server sent with the session's
// statements since it was last called, as SQL Server's PRINT and
// RAISERROR of a low severity, and forgets them.
func (s *Session) TakeMessages() []string {
	s.messages.mu.Lock()
	defer s.messages.mu.Unlock()
	out := s.messages.text
	if s.messages.dropped > 0 {
		out = append(out, fmt.Sprintf("%d more messages not shown.", s.messages.dropped))
	}
	s.messages.text, s.messages.dropped = nil, 0
	return out
}

type combinedReadResult int

const (
	combinedReadUnsupported combinedReadResult = iota
	combinedRead
	combinedReadFailed
	combinedReadUnusable
)

// readTxStateAndMessages is noteStatement's serverTxState and
// readMessages in one query, on a connection of the session's own. Where
// the engine reads them apart, or the query failed, they are read apart,
// the messages it took being lost.
func (s *Session) readTxStateAndMessages(shared *sql.Conn) combinedReadResult {
	r, ok := SQL(s.db.Config.Engine)
	if !ok || r.transactionStateAndMessagesSQL() == "" || shared != nil || s.conn == nil {
		return combinedReadUnsupported
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var id, text sql.NullString
	if err := s.conn.QueryRowContext(ctx, r.transactionStateAndMessagesSQL()).Scan(&id, &text); err != nil {
		if endsConnection(err) || isNetError(err) || ctx.Err() != nil {
			return combinedReadUnusable
		}
		return combinedReadFailed
	}
	if text.Valid {
		s.messages.addRead(text.String)
	}
	s.verbs = txByVerbs{tx: TxNone}
	if id.Valid {
		s.verbs = txByVerbs{tx: TxOpen}
	}
	return combinedRead
}

// readMessages reads, where the engine keeps them for the session to ask
// (messagesSQL), what the server printed since the last statement: the
// statement's, and of a query those its first rows' functions printed.
// They are kept until TakeMessages; a failure to read them loses them.
func (s *Session) readMessages() {
	r, ok := SQL(s.db.Config.Engine)
	if !ok || r.messagesSQL() == "" || s.conn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var text sql.NullString
	if err := s.conn.QueryRowContext(ctx, r.messagesSQL()).Scan(&text); err == nil && text.Valid {
		s.messages.addRead(text.String)
	}
}
