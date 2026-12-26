package gateway

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestProxyRequiresHealthCheckWhenInitialHealthIsEnabled(t *testing.T) {
	if proxy, err := New(Config{Targets: []string{"http://localhost:8096"}, RequireInitialHealth: true}); !errors.Is(err, ErrInvalidConfig) {
		if proxy != nil {
			proxy.Close()
		}
		t.Fatalf("initial health was enabled without an active health check: %v", err)
	}
}

func TestProxyWaitsForInitialHealthWithPrivateTLS(t *testing.T) {
	probeStarted := make(chan struct{})
	released := make(chan struct{})
	release := sync.OnceFunc(func() { close(released) })
	signalProbe := sync.OnceFunc(func() { close(probeStarted) })
	var admissions atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			signalProbe()
			select {
			case <-released:
			case <-r.Context().Done():
				return
			}
			w.WriteHeader(http.StatusOK)
			return
		}
		admissions.Add(1)
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(upstream.Close)
	t.Cleanup(release)

	transport := DefaultTransportConfig()
	transport.TLSClientConfig = upstream.Client().Transport.(*http.Transport).TLSClientConfig
	healthy := make(chan string, 1)
	proxy, err := New(Config{
		Targets:              []string{upstream.URL},
		Transport:            transport,
		RequireInitialHealth: true,
		LoadBalancer:         unfilteredReadinessBalancer{},
		WebSocketEnabled:     true,
		HealthCheck:          initialReadinessCheckConfig(healthy),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(proxy.Close)
	select {
	case <-probeStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("the readiness probe did not use the upstream TLS trust configuration")
	}
	if code := readinessAdmissionStatus(t, proxy); code != http.StatusServiceUnavailable {
		t.Fatalf("unconfirmed backend received a write: HTTP %d", code)
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/console/stream", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	proxy.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable || admissions.Load() != 0 {
		t.Fatalf("unconfirmed backend received an upgrade or a write: HTTP %d, count %d", w.Code, admissions.Load())
	}
	release()
	waitInitialReadiness(t, healthy, upstream.URL)
	if code := readinessAdmissionStatus(t, proxy); code != http.StatusAccepted || admissions.Load() != 1 {
		t.Fatalf("confirmed HTTPS backend returned HTTP %d, count %d", code, admissions.Load())
	}
}

func TestProxyProbesWebSocketBackendOverHTTPS(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstream.Close)
	transport := DefaultTransportConfig()
	transport.TLSClientConfig = upstream.Client().Transport.(*http.Transport).TLSClientConfig
	target := "wss://" + strings.TrimPrefix(upstream.URL, "https://")
	healthy := make(chan string, 1)
	proxy, err := New(Config{
		Targets:              []string{target},
		Transport:            transport,
		RequireInitialHealth: true,
		WebSocketEnabled:     true,
		HealthCheck:          initialReadinessCheckConfig(healthy),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(proxy.Close)
	waitInitialReadiness(t, healthy, target)
}

func TestDiscoveryProbesNewBackendsBeforeRouting(t *testing.T) {
	var existingWrites, discoveredWrites atomic.Int32
	existing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			w.WriteHeader(http.StatusOK)
			return
		}
		existingWrites.Add(1)
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(existing.Close)
	probeStarted := make(chan struct{})
	released := make(chan struct{})
	release := sync.OnceFunc(func() { close(released) })
	signalProbe := sync.OnceFunc(func() { close(probeStarted) })
	discovered := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			signalProbe()
			select {
			case <-released:
			case <-r.Context().Done():
				return
			}
			w.WriteHeader(http.StatusOK)
			return
		}
		discoveredWrites.Add(1)
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(discovered.Close)
	t.Cleanup(release)
	healthy := make(chan string, 2)
	updates := make(chan []string, 2)
	proxy, err := New(Config{
		Discovery:            &snapshotDiscovery{updates: updates},
		ServiceName:          "cloud-api",
		RequireInitialHealth: true,
		HealthCheck:          initialReadinessCheckConfig(healthy),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(proxy.Close)
	updates <- []string{existing.URL}
	waitInitialReadiness(t, healthy, existing.URL)
	updates <- []string{existing.URL, discovered.URL}
	select {
	case <-probeStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("discovery did not schedule a probe before the regular polling interval")
	}
	for range 3 {
		if code := readinessAdmissionStatus(t, proxy); code != http.StatusAccepted {
			t.Fatalf("existing backend stopped serving during discovery: HTTP %d", code)
		}
	}
	if existingWrites.Load() != 3 || discoveredWrites.Load() != 0 {
		t.Fatal("a new backend received an operation before its first successful probe")
	}
	release()
	waitInitialReadiness(t, healthy, discovered.URL)
	for range 2 {
		if code := readinessAdmissionStatus(t, proxy); code != http.StatusAccepted {
			t.Fatalf("confirmed discovery backend returned HTTP %d", code)
		}
	}
	if existingWrites.Load() != 4 || discoveredWrites.Load() != 1 {
		t.Fatal("the confirmed discovery backend did not join rotation")
	}
}

func initialReadinessCheckConfig(healthy chan<- string) *HealthCheckConfig {
	return &HealthCheckConfig{
		Path: "/readyz", Interval: time.Hour, Timeout: 5 * time.Second,
		OnHealthChange: func(backend *Backend, ready bool) {
			if ready {
				healthy <- backend.URL
			}
		},
	}
}

func waitInitialReadiness(t *testing.T, healthy <-chan string, want string) {
	t.Helper()
	select {
	case got := <-healthy:
		if got != want {
			t.Fatalf("ready backend %s, want %s", got, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("backend did not become ready")
	}
}

func readinessAdmissionStatus(t *testing.T, proxy *Proxy) int {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/operations", strings.NewReader("{}"))
	proxy.ServeHTTP(w, req)
	return w.Code
}

type unfilteredReadinessBalancer struct{}

func (unfilteredReadinessBalancer) Next(pool *BackendPool) (*Backend, error) {
	return pool.Backends()[0], nil
}

func (unfilteredReadinessBalancer) Reset()       {}
func (unfilteredReadinessBalancer) Name() string { return "unfiltered" }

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
	checkRecoveredRotation(t, proxy, backend, admit, &drainingReady, &drainingWrites, &readyWrites)
}

func checkRecoveredRotation(t *testing.T, proxy *Proxy, backend *Backend, admit func() int, drainingReady *atomic.Bool, drainingWrites, readyWrites *atomic.Int32) {
	t.Helper()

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
