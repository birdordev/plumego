package orders_test

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"
)

func TestAcceptance19(t *testing.T) {
	f := setup(t)
	r, w := io.Pipe()
	r.Close()
	defer w.Close()
	var upstream context.Context
	err := f.service.Stream(t.Context(), w, func(ctx context.Context) <-chan string {
		upstream = ctx
		ch := make(chan string, 1)
		ch <- "text"
		close(ch)
		return ch
	})
	if !errors.Is(err, io.ErrClosedPipe) || upstream == nil {
		t.Fatal(err)
	}
	select {
	case <-upstream.Done():
	case <-time.After(time.Second):
		t.Fatal("leaked")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := f.service.Stream(ctx, io.Discard, func(context.Context) <-chan string { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
