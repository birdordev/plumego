package orders_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAcceptance14(t *testing.T) {
	f := setup(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan bool, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-release; io.WriteString(w, "ok") }))
	defer srv.Close()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	go func() {
		r, err := srv.Client().Get(srv.URL)
		if err != nil {
			done <- false
			return
		}
		defer r.Body.Close()
		b, err := io.ReadAll(r.Body)
		done <- err == nil && string(b) == "ok"
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("no request")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- f.service.Drain(ctx, srv.Config) }()
	select {
	case <-stopped:
		t.Fatal("early shutdown")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if err := <-stopped; err != nil || !<-done {
		t.Fatal("lost request", err)
	}
}
