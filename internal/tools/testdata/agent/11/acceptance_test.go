package orders_test

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAcceptance11(t *testing.T) {
	f := setup(t)
	if state, err := f.service.Lookup(t.Context(), "red", 1); err != nil || state != "open" {
		t.Fatal(state, err)
	}
	conn, err := f.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := f.service.Lookup(ctx, "red", 1); done <- err }()
	deadline := time.Now().Add(time.Second)
	for f.db.Stats().WaitCount == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked")
	}
}
