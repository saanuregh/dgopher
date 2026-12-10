package db

import (
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
)

// pgFake is a PostgreSQL server that speaks only the start of the
// protocol, as Warpgate does once it signed the user in: it declines TLS,
// asks for no password, sends notices, waits, and answers simple queries
// with one empty result.
type pgFake struct {
	notices []pgproto3.NoticeResponse
	wait    time.Duration // between the notices and ReadyForQuery
}

// start serves f on a local port until the test ends, and returns a
// configuration that reaches it.
func (f *pgFake) start(t *testing.T) Config {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	t.Cleanup(func() { l.Close(); wg.Wait() })
	wg.Go(func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			wg.Go(func() { f.serve(c) })
		}
	})
	_, port, _ := net.SplitHostPort(l.Addr().String())
	p, _ := strconv.Atoi(port)
	return Config{Name: "fake", Engine: Postgres, Host: "127.0.0.1", Port: p, User: "alice#prod", Password: "pw", Database: "app"}
}

func (f *pgFake) serve(c net.Conn) {
	defer c.Close()
	b := pgproto3.NewBackend(c, c)
	for {
		m, err := b.ReceiveStartupMessage()
		if err != nil {
			return
		}
		if _, ok := m.(*pgproto3.SSLRequest); ok {
			if _, err := c.Write([]byte("N")); err != nil {
				return
			}
			continue
		}
		if _, ok := m.(*pgproto3.StartupMessage); !ok {
			return
		}
		break
	}
	b.Send(&pgproto3.AuthenticationOk{})
	for i := range f.notices {
		b.Send(&f.notices[i])
	}
	if err := b.Flush(); err != nil {
		return
	}
	time.Sleep(f.wait)
	b.Send(&pgproto3.ParameterStatus{Name: "server_version", Value: "16.0"})
	b.Send(&pgproto3.ParameterStatus{Name: "standard_conforming_strings", Value: "on"})
	b.Send(&pgproto3.BackendKeyData{ProcessID: 1, SecretKey: []byte{0, 0, 0, 1}})
	b.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	if err := b.Flush(); err != nil {
		return
	}
	for {
		m, err := b.Receive()
		if err != nil {
			return
		}
		switch m.(type) {
		case *pgproto3.Query:
			b.Send(&pgproto3.EmptyQueryResponse{})
			b.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
			if err := b.Flush(); err != nil {
				return
			}
		case *pgproto3.Terminate:
			return
		}
	}
}
