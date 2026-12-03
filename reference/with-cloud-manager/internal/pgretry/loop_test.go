package pgretry

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestRunPreservesPermanentErrorsDuringShutdown(t *testing.T) {
	for _, test := range []struct {
		name string
		code string
		want bool
	}{
		{name: "query canceled", code: "57014"},
		{name: "connection lost", code: "08006"},
		{name: "schema error", code: "42P01", want: true},
		{name: "permission error", code: "42501", want: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			failure := &pgconn.PgError{Code: test.code}
			err := Run(ctx, "test worker", func(context.Context) (bool, error) {
				stop()
				return false, failure
			})
			if test.want && !errors.Is(err, failure) || !test.want && err != nil {
				t.Fatalf("shutdown code %s: got %v, want reported error=%t", test.code, err, test.want)
			}
		})
	}
}
