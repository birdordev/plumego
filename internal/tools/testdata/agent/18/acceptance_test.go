package orders_test

import (
	"sync/atomic"
	"testing"
)

func TestAcceptance18(t *testing.T) {
	f := setup(t)
	var calls atomic.Int32
	call := func() error { calls.Add(1); return nil }
	done := make(chan error, 8)
	for range 8 {
		go func() { done <- f.service.Summary(t.Context(), "red", call) }()
	}
	ok := 0
	for range 8 {
		if <-done == nil {
			ok++
		}
	}
	if ok != 2 || calls.Load() != 2 {
		t.Fatal(ok, calls.Load())
	}
	if err := f.service.Summary(t.Context(), "blue", call); err != nil || calls.Load() != 3 {
		t.Fatal(err)
	}
}
