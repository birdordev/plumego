package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestProxyReadinessFailureSurvivesLateSuccess(t *testing.T) {
	var drainingReady atomic.Bool
	drainingReady.Store(true)
	var readyWrites, drainingWrites atomic.Int32
	started := make(chan struct{})
	released := make(chan struct{})
	release := sync.OnceFunc(func() { close(released) })
	draining := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			if !drainingReady.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
			return
		}
		if drainingWrites.Add(1) == 1 {
			close(started)
			select {
			case <-released:
			case <-r.Context().Done():
				return
			}
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(draining.Close)
	t.Cleanup(release)
	ready := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			readyWrites.Add(1)
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	t.Cleanup(ready.Close)
	proxy, err := New(Config{
		Targets:     []string{ready.URL, draining.URL},
		HealthCheck: &HealthCheckConfig{Path: "/readyz", Interval: time.Hour},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(proxy.Close)
	admit := func() int {
		w := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/operations", strings.NewReader("{}"))
		req.Header.Set("Idempotency-Key", "fixture-admission")
		proxy.ServeHTTP(w, req)
		return w.Code
	}
	done := make(chan int, 1)
	go func() { done <- admit() }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("first operation did not reach the draining backend")
	}

	backend := proxy.pool.Backends()[1]
	drainingReady.Store(false)
	if proxy.health.Check(backend) {
		t.Fatal("backend selected after readiness returned 503")
	}
	release()
	select {
	case code := <-done:
		if code != http.StatusAccepted {
			t.Fatalf("in-flight operation returned HTTP %d", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight operation did not finish")
	}
	if stats := backend.Stats(); stats.Healthy || stats.TotalSuccesses != 1 {
		t.Fatalf("late admission changed readiness or was not counted: %+v", stats)
	}
	for range 3 {
		if code := admit(); code != http.StatusAccepted {
			t.Fatalf("ready backend returned HTTP %d", code)
		}
	}
	if drainingWrites.Load() != 1 || readyWrites.Load() != 3 {
		t.Fatal("a new operation was sent to the unready backend")
	}

	drainingReady.Store(true)
	if !proxy.health.Check(backend) {
		t.Fatal("a successful readiness probe did not bring the backend back")
	}
	for range 2 {
		if code := admit(); code != http.StatusAccepted {
			t.Fatalf("recovered proxy returned HTTP %d", code)
		}
	}
	if drainingWrites.Load() != 2 || readyWrites.Load() != 4 {
		t.Fatal("the recovered backend did not rejoin rotation")
	}
}
