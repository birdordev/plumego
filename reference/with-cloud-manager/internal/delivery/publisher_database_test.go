package delivery

import (
	"context"
	"database/sql/driver"
	"fmt"
	"io"
	"net"
	"syscall"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestRetryablePublisherDatabaseError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"network", &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, true},
		{"connection closed", pgconn.ErrConnClosed, true},
		{"bad connection", driver.ErrBadConn, true},
		{"reply lost", io.ErrUnexpectedEOF, true},
		{"query timeout", context.DeadlineExceeded, true},
		{"query canceled by server", &pgconn.PgError{Code: "57014"}, true},
		{"read only", &pgconn.PgError{Code: "25006"}, true},
		{"recovery", &pgconn.PgError{Code: "57P03"}, true},
		{"transaction conflict", &pgconn.PgError{Code: "40001"}, true},
		{"shutdown", context.Canceled, false},
		{"invalid binding", ErrBinding, false},
		{"authentication", &pgconn.PgError{Code: "28P01"}, false},
		{"permissions", &pgconn.PgError{Code: "42501"}, false},
		{"schema", &pgconn.PgError{Code: "42P01"}, false},
		{"protocol violation", &pgconn.PgError{Code: "08P01"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := retryablePublisherDatabaseError(fmt.Errorf("query failed: %w", tc.err)); got != tc.want {
				t.Fatalf("retry = %t, want %t", got, tc.want)
			}
		})
	}
}
