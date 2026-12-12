package db

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"dgopher/internal/testutil/redisserver"
	"dgopher/internal/testutil/servers"

	"github.com/redis/rueidis"
)

// TestIntegrationRedisBulk exports keys of every type, binary values
// among them, imports them into another database as they were, and
// deletes those matching a pattern.
func TestIntegrationRedisBulk(t *testing.T) {
	servers.Integration(t)
	rs := redisserver.Get(t)
	ctx := context.Background()
	open := func(index string) *KV {
		k, err := OpenRedis(ctx, Config{Name: "r", Engine: Engine(rs.Engine), Host: redisserver.Host, Port: rs.Port, Database: index}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { k.Close() })
		if _, err := k.Do(ctx, []string{"FLUSHDB"}); err != nil {
			t.Fatal(err)
		}
		return k
	}
	from, to := open("3"), open("4")
	for _, cmd := range [][]string{
		{"SET", "app:s", "hello", "PX", "500000"},
		{"SET", "app:bin", "\xff\x00\x01"},
		{"RPUSH", "app:l", "a", "b", "a"},
		{"SADD", "app:set", "x", "y"},
		{"HSET", "app:h", "f", "v", "g", "w"},
		{"ZADD", "app:z", "1.5", "m", "-2", "n", "+inf", "top"},
		{"XADD", "app:x", "1-1", "b", "2", "a", "1"},
		{"SET", "other", "kept"},
	} {
		if _, err := from.Do(ctx, cmd); err != nil {
			t.Fatal(cmd, err)
		}
	}
	var buf bytes.Buffer
	written, skipped, err := from.ExportKeys(ctx, "app:*", &buf, func(int64) {})
	if err != nil || written != 7 || skipped != 0 {
		t.Fatalf("exported %d, passed over %d: %v", written, skipped, err)
	}
	if !strings.Contains(buf.String(), `"encoding":"base64"`) {
		t.Fatalf("binary value not encoded:\n%s", buf.String())
	}
	dumps, err := ReadKeyDumps(&buf)
	if err != nil || len(dumps) != 7 {
		t.Fatalf("read %d dumps: %v", len(dumps), err)
	}
	if n, _, err := to.ImportKeys(ctx, dumps, false, func(int64) {}); err != nil || n != 7 {
		t.Fatalf("imported %d: %v", n, err)
	}
	if n, skipped, err := to.ImportKeys(ctx, dumps, false, func(int64) {}); err != nil || n != 0 || skipped != 7 {
		t.Fatalf("again without replacing: %d written, %d passed over, %v", n, skipped, err)
	}
	if n, _, err := to.ImportKeys(ctx, dumps, true, func(int64) {}); err != nil || n != 7 {
		t.Fatalf("replaced %d: %v", n, err)
	}
	for _, want := range dumps {
		got, ok, err := to.DumpKey(ctx, want.Key)
		if err != nil || !ok {
			t.Fatalf("%s: %v", want.Key, err)
		}
		if err := got.decode(); err != nil {
			t.Fatal(err)
		}
		if want.TTL > 0 && got.TTL > 0 && got.TTL <= want.TTL {
			got.TTL = want.TTL
		}
		got.Encoding, want.Encoding = "", ""
		// A set's members and a hash's fields come in no set order.
		for _, d := range []*KeyDump{&got, &want} {
			if d.Type == "set" {
				slices.Sort(d.Items)
			}
			slices.SortFunc(d.Fields, func(a, b [2]string) int { return strings.Compare(a[0], b[0]) })
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s imported as %+v, want %+v", want.Key, got, want)
		}
	}

	// What the server would refuse midway is refused before a key is
	// touched: a transaction does not undo a command that ran.
	for _, line := range []string{
		`{"key":"app:x","type":"stream","entries":[{"id":"2-1","fields":[["a","1"]]},{"id":"1-1","fields":[["a","2"]]}]}`,
		`{"key":"app:z","type":"zset","members":[{"member":"m","score":"many"}]}`,
	} {
		if _, err := ReadKeyDumps(strings.NewReader(line)); err == nil {
			t.Errorf("%s: read", line)
		}
	}

	n, sample, err := from.CountMatching(ctx, "app:*", 3)
	if err != nil || n != 7 || len(sample) != 3 {
		t.Fatalf("counted %d, %v: %v", n, sample, err)
	}
	if gone, err := from.DeleteMatching(ctx, "app:*", func(int64) {}); err != nil || gone != 7 {
		t.Fatalf("deleted %d: %v", gone, err)
	}
	if n, _ := from.DBSize(ctx); n != 1 {
		t.Fatalf("%d keys left, want the one not matching", n)
	}
}

// fakeRedisKV opens a KV backed by an in-process RESP2 handler over net.Pipe.
func fakeRedisKV(t *testing.T, reply func(args []string) string) *KV {
	t.Helper()
	client, err := rueidis.NewClient(rueidis.ClientOption{
		InitAddress:       []string{"127.0.0.1:0"},
		DisableCache:      true,
		AlwaysRESP2:       true,
		ForceSingleClient: true,
		DialCtxFn: func(context.Context, string, *net.Dialer, *tls.Config) (net.Conn, error) {
			c, s := net.Pipe()
			go serveFakeRESP(s, reply)
			return c, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return &KV{Client: client}
}

func serveFakeRESP(conn net.Conn, reply func(args []string) string) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	for {
		args, err := readRESPArray(r)
		if err != nil {
			return
		}
		resp := "+OK\r\n"
		if len(args) > 0 {
			if out := reply(args); out != "" {
				resp = out
			}
		}
		if _, err := io.WriteString(conn, resp); err != nil {
			return
		}
	}
}

func readRESPArray(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if !strings.HasPrefix(line, "*") {
		return strings.Fields(line), nil
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, n)
	for range n {
		hdr, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		hdr = strings.TrimSuffix(strings.TrimSuffix(hdr, "\n"), "\r")
		sz, err := strconv.Atoi(strings.TrimPrefix(hdr, "$"))
		if err != nil {
			return nil, err
		}
		buf := make([]byte, sz+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		args = append(args, string(buf[:sz]))
	}
	return args, nil
}

// Malformed stream entries from XRANGE preserve underlying decode errors
// with %w and report wrong-length entries without formatting "<nil>".
func TestRedisDumpKeyStreamEntryErrors(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name      string
		xrangeRaw string
		wantWrap  bool
	}{
		{
			name:      "non-array entry preserves error chain",
			xrangeRaw: "*1\r\n+not-an-array\r\n",
			wantWrap:  true,
		},
		{
			name:      "short entry omits nil",
			xrangeRaw: "*1\r\n*1\r\n$3\r\n1-0\r\n",
			wantWrap:  false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kv := fakeRedisKV(t, func(args []string) string {
				switch strings.ToUpper(args[0]) {
				case "TYPE":
					return "+stream\r\n"
				case "PTTL":
					return ":-1\r\n"
				case "XRANGE":
					return tc.xrangeRaw
				default:
					return "+OK\r\n"
				}
			})
			_, _, err := kv.DumpKey(ctx, "s")
			if err == nil {
				t.Fatal("DumpKey succeeded, want error")
			}
			if strings.Contains(err.Error(), "<nil>") {
				t.Fatalf("error formats <nil>: %v", err)
			}
			if tc.wantWrap && errors.Unwrap(err) == nil {
				t.Fatalf("error %q lost wrapped cause", err)
			}
		})
	}
}
