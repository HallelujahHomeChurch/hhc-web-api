package dbphase

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestConnectDeadline(t *testing.T) {
	// TCP connects, but the server never replies to pgx's startup message.
	server, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	cfg, err := pgx.ParseConfig(fmt.Sprintf("postgres://fixture@%s/test?sslmode=disable", server.Addr()))
	if err != nil {
		t.Fatal(err)
	}
	var observed events
	db := OpenReported(*cfg, observed.report)
	defer db.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("connect failure should precede caller deadline: %v, caller=%v", err, ctx.Err())
	}
	timings := observed.take()
	if len(timings) != 1 || timings[0].phase != "db_connect" || !timings[0].failed || timings[0].elapsed < 1800*time.Millisecond || timings[0].elapsed > 3*time.Second {
		t.Fatalf("unexpected connect attribution: %+v", timings)
	}
	t.Logf("unresponsive startup: %v", timings[0].elapsed)
}

type stalledPingConn struct {
	net.Conn
	stalled atomic.Bool
}

func (c *stalledPingConn) Write(p []byte) (int, error) {
	if c.stalled.Load() {
		return len(p), nil
	}
	return c.Conn.Write(p)
}

func TestResetCancellationDiscardsStaleConnection(t *testing.T) {
	cfg := testConfig(t)
	dial := cfg.DialFunc
	var first atomic.Pointer[stalledPingConn]
	cfg.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		c, err := dial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		socket := &stalledPingConn{Conn: c}
		first.CompareAndSwap(nil, socket)
		return socket, nil
	}
	alwaysPing := stdlib.OptionShouldPing(func(context.Context, stdlib.ShouldPingParams) bool { return true })
	db := sql.OpenDB(connector{Connector: stdlib.GetConnector(*cfg, alwaysPing)})
	defer db.Close()
	db.SetMaxOpenConns(1)
	var before, after int
	if err := db.QueryRowContext(t.Context(), "SELECT pg_backend_pid()").Scan(&before); err != nil {
		t.Fatal(err)
	}
	first.Load().stalled.Store(true)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	ctx, o := Observe(ctx)
	if err := db.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&after); err != nil {
		t.Fatal(err)
	}
	s := o.Snapshot()
	if before == after || s.ResetCount != 1 || s.ConnectCount != 1 || s.Reset < 1800*time.Millisecond || s.Reset > 3*time.Second {
		t.Fatalf("expected one failed reset and one fresh checkout: %+v", s)
	}
	t.Logf("reset and driver replacement: %+v", s)
}
