package consoletest

import (
	"bufio"
	"context"
	"database/sql"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type nativeRelayPressure struct {
	enabled atomic.Bool
	blocked chan struct{}
	release chan struct{}
}

type nativeRelayFixtureWriter struct {
	http.ResponseWriter
	pressure *nativeRelayPressure
}

func (w nativeRelayFixtureWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w nativeRelayFixtureWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, buffered, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	return &nativeRelayFixtureConn{Conn: conn, pressure: w.pressure, closed: make(chan struct{})}, buffered, nil
}

type nativeRelayFixtureConn struct {
	net.Conn
	pressure *nativeRelayPressure
	closed   chan struct{}
	once     sync.Once
}

func (c *nativeRelayFixtureConn) Write(data []byte) (int, error) {
	if !c.pressure.enabled.Load() {
		return c.Conn.Write(data)
	}
	select {
	case c.pressure.blocked <- struct{}{}:
	default:
	}
	select {
	case <-c.closed:
	case <-c.pressure.release:
	}
	return 0, net.ErrClosed
}

func (c *nativeRelayFixtureConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

type nativeRelayFixtureTransport struct {
	http.RoundTripper
	beforeUpgrade atomic.Pointer[func() error]
}

func (t *nativeRelayFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	response, err := t.RoundTripper.RoundTrip(r)
	if err != nil || response.StatusCode != http.StatusSwitchingProtocols {
		return response, err
	}
	if before := t.beforeUpgrade.Swap(nil); before != nil {
		if err := (*before)(); err != nil {
			_ = response.Body.Close()
			return nil, err
		}
	}
	return response, nil
}

func waitNativeRelayClosed(t *testing.T, db *sql.DB, grant string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		var open bool
		err := db.QueryRowContext(ctx, `SELECT relay_open FROM cmp_instance_console_grants WHERE grant_id=$1::uuid`, grant).Scan(&open)
		if err != nil {
			t.Fatalf("read native relay closure: %v", err)
		}
		if !open {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("native relay did not record closure")
		case <-tick.C:
		}
	}
}
