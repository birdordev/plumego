package discovery

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestDiscoverySubstitution(t *testing.T) {
	for _, kind := range []string{"static", "consul"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const addr = "http://127.0.0.1:8080"
				d, withdrawn := discoveryFixture(t, kind, addr)
				defer d.Close()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if got, err := d.Resolve(ctx, "api"); err != nil || !slices.Equal(got, []string{addr}) {
					t.Fatalf("resolve: %v %v", got, err)
				}
				if _, err := d.Resolve(ctx, "empty"); !errors.Is(err, ErrNoInstances) {
					t.Fatalf("empty: %v", err)
				}
				updates, err := d.Watch(ctx, "api")
				if err != nil {
					t.Fatal(err)
				}
				if got := <-updates; !slices.Equal(got, []string{addr}) {
					t.Fatalf("watch: %v", got)
				}
				if kind == "consul" {
					withdrawn.Store(true)
					if got, open := <-updates; !open || len(got) != 0 {
						t.Fatalf("withdrawal: %v open=%t", got, open)
					}
					withdrawn.Store(false)
				}
				cancel()
				synctest.Wait()
				if _, open := <-updates; open {
					t.Fatal("watch survived cancellation")
				}
				if _, err := d.Resolve(ctx, "api"); !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled resolve: %v", err)
				}
				active, err := d.Watch(t.Context(), "api")
				if err != nil {
					t.Fatal(err)
				}
				if got := <-active; len(got) != 1 {
					t.Fatal(got)
				}
				if err := d.Close(); err != nil {
					t.Fatal(err)
				}
				if _, open := <-active; open {
					t.Fatal("watch survived close")
				}
			})
		})
	}
}

func discoveryFixture(t *testing.T, kind, addr string) (Discovery, *atomic.Bool) {
	t.Helper()
	withdrawn := new(atomic.Bool)
	if kind == "static" {
		return NewStatic(map[string][]string{"api": {addr}, "empty": {}}), withdrawn
	}
	c, err := NewConsul("consul.test", ConsulConfig{WaitTime: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	c.client.Transport = consulTestRoundTripper(func(r *http.Request) (*http.Response, error) {
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		data := `[{"Service":{"Address":"127.0.0.1","Port":8080}}]`
		if strings.HasSuffix(r.URL.Path, "/empty") || withdrawn.Load() {
			data = "[]"
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
	})
	return c, withdrawn
}
