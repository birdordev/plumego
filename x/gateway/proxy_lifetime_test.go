package gateway

import (
	"bufio"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestProxyCloseCancelsHTTPAndEventStreams(t *testing.T) {
	for _, stream := range []bool{false, true} {
		name := "headers"
		if stream {
			name = "stream"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			started, stopped := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			upstream := startBackend(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) > 1 {
					t.Error("unexpected retry")
					return
				}
				close(started)
				defer close(stopped)
				if stream {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, "data: ready\n\n")
					w.(http.Flusher).Flush()
				}
				select {
				case <-r.Context().Done():
				case <-ctx.Done():
				}
			}))
			p, err := New(Config{Targets: []string{upstream.URL}, Timeout: time.Hour, FailureThreshold: 1})
			if err != nil {
				t.Fatal(err)
			}
			downstream := httptest.NewServer(p)
			defer downstream.Close()
			defer p.Close()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, downstream.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			checkShutdownResponse(t, p, downstream.Client(), req, stream, started)
			select {
			case <-stopped:
			case <-ctx.Done():
				t.Fatal("upstream was not canceled")
			}
			if ctx.Err() != nil || p.Stats().HealthyBackends != 1 {
				t.Fatal("shutdown canceled caller or penalized backend")
			}
			late := httptest.NewRecorder()
			p.ServeHTTP(late, req)
			if late.Code != http.StatusServiceUnavailable || calls.Load() != 1 {
				t.Fatalf("late request: %d, calls=%d", late.Code, calls.Load())
			}
		})
	}
}

func TestProxyRejectsInvalidTimingAndBreakerConfig(t *testing.T) {
	for _, cfg := range []Config{
		{RetryBackoff: -1}, {RetryBackoff: time.Duration(math.MaxInt64), RetryCount: 2},
		{HealthCheck: &HealthCheckConfig{Timeout: -1}},
		{HealthCheck: &HealthCheckConfig{ExpectedStatus: 600}},
		{CircuitBreakerEnabled: true, CircuitBreakerConfig: &CircuitBreakerConfig{FailureThreshold: math.NaN()}},
		{CircuitBreakerEnabled: true, CircuitBreakerConfig: &CircuitBreakerConfig{Timeout: -1}},
	} {
		cfg.Targets = []string{"http://example.invalid"}
		if !errors.Is(cfg.Validate(), ErrInvalidConfig) {
			t.Fatal("invalid config accepted")
		}
		if p, err := New(cfg); !errors.Is(err, ErrInvalidConfig) || p != nil {
			t.Fatalf("constructor: %v", err)
		}
	}
	var c *Config
	if !errors.Is(c.Validate(), ErrInvalidConfig) {
		t.Fatal("nil configuration accepted")
	}
	var h *HealthCheckConfig
	if cfg := h.WithDefaults(); cfg.Interval <= 0 || cfg.Timeout <= 0 {
		t.Fatal("missing health defaults")
	}
}

func checkShutdownResponse(t *testing.T, p *Proxy, client *http.Client, req *http.Request, stream bool, started <-chan struct{}) {
	t.Helper()
	if !stream {
		go func() {
			select {
			case <-started:
				p.Close()
			case <-req.Context().Done():
			}
		}()
	}
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if !stream {
		if response.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("status: %d", response.StatusCode)
		}
		return
	}
	reader := bufio.NewReader(response.Body)
	if line, err := reader.ReadString('\n'); err != nil || line != "data: ready\n" {
		t.Fatalf("first event: %q %v", line, err)
	}
	p.Close()
	if rest, err := io.ReadAll(reader); err != nil || string(rest) != "\n" {
		t.Fatalf("stream tail: %q %v", rest, err)
	}
}

func TestDiscoveryEvictsRetiredTransportDuringRequest(t *testing.T) {
	first := startBackend(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ready, proceed := make(chan struct{}), make(chan struct{})
	p, err := New(Config{Discovery: &stubDiscovery{}, ServiceName: "orders", ModifyRequest: func(r *http.Request) error {
		close(ready)
		select {
		case <-proceed:
			return nil
		case <-r.Context().Done():
			return r.Context().Err()
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	const kept = "https://example.invalid"
	p.applyDiscoverySnapshot([]string{first.URL, kept})
	p.pool.GetBackend(kept).SetHealthy(false)
	p.transport.Get(first.URL)
	retained := p.transport.Get(kept)
	done := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		p.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil))
		done <- w.Code
	}()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	p.applyDiscoverySnapshot([]string{kept})
	close(proceed)
	select {
	case status := <-done:
		if status != http.StatusNoContent {
			t.Fatalf("in-flight status %d", status)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if p.transport.Count() != 1 || p.transport.Get(kept) != retained {
		t.Fatal("retired transport resurrected or retained transport replaced")
	}
	p.applyDiscoverySnapshot(nil)
	if p.transport.Count() != 0 {
		t.Fatal("revoked transports retained")
	}
}

func TestInvalidBackendTargetsUseConfigError(t *testing.T) {
	for _, target := range []string{"", "relative", "http://:8080", "ftp://example.invalid", "https://user:private@bad%host"} {
		cfg := Config{Targets: []string{target}}
		if cfg.Validate() != ErrInvalidConfig {
			t.Fatal("unexpected validation error")
		}
		if p, err := New(cfg); p != nil || err != ErrInvalidConfig {
			t.Fatal("proxy did not return the redacted configuration error")
		}
		if pool, err := NewBackendPool(cfg.Targets); pool != nil || err != ErrInvalidConfig {
			t.Fatal("pool did not return the redacted configuration error")
		}
	}
}
