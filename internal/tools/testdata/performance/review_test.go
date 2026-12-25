package probe_test

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/metrics"
	"github.com/birdordev/plumego/middleware/compression"
	"github.com/birdordev/plumego/middleware/requestid"
	"github.com/birdordev/plumego/middleware/timeout"
	"github.com/birdordev/plumego/router"
)

type sink struct {
	header       http.Header
	status, size int
}

func (w *sink) Header() http.Header         { return w.header }
func (w *sink) WriteHeader(status int)      { w.status = status }
func (w *sink) Write(p []byte) (int, error) { w.size += len(p); return len(p), nil }
func (w *sink) reset()                      { clear(w.header); w.status, w.size = 0, 0 }

func BenchmarkDispatch(b *testing.B) {
	for _, n := range []int{1, 4096, -1} {
		name := fmt.Sprint(n)
		mixed := n < 0
		if mixed {
			name = "mixed"
			n = 4096
		}
		b.Run(name, func(b *testing.B) {
			r := router.NewRouter()
			err := r.AddRoute("GET", "/users/:id", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if router.Param(req, "id") != req.URL.Path[len("/users/"):] {
					panic("wrong user")
				}
				w.WriteHeader(204)
			}))
			if err != nil {
				b.Fatal(err)
			}
			r.Freeze()
			reqs := make([]*http.Request, n)
			for i := range n {
				reqs[i] = httptest.NewRequest("GET", fmt.Sprintf("/users/%06d", i), nil)
			}
			var worker atomic.Uint32
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				i := int(worker.Add(1)) * 773
				w := &sink{header: make(http.Header)}
				for pb.Next() {
					w.reset()
					index := i % n
					if mixed && i%10 != 0 {
						index = i % 16
					}
					r.ServeHTTP(w, reqs[index])
					if w.status != 204 {
						panic("wrong status")
					}
					i++
				}
			})
		})
	}
}

func BenchmarkObserve(b *testing.B) {
	c := metrics.NewBaseMetricsCollector()
	ctx := b.Context()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			c.ObserveHTTP(ctx, "GET", "/users/:id", 200, 50, time.Millisecond)
		}
	})
	b.StopTimer()
	if c.GetStats().TotalRecords != int64(b.N) {
		b.Fatal("lost observations")
	}
}

func BenchmarkChain(b *testing.B) {
	data := map[string]any{"status": "ok"}
	json := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := contract.WriteResponse(w, r, 200, data, nil); err != nil {
			panic(err)
		}
	})
	r := router.NewRouter()
	if err := r.AddRoute("GET", "/users/:id", json); err != nil {
		b.Fatal(err)
	}
	r.Freeze()
	id := requestid.Middleware()(r)
	for _, tc := range []struct {
		name string
		h    http.Handler
	}{
		{"JSON", json}, {"Route", r}, {"ID", id},
		{"ContextID", requestid.Middleware(requestid.WithRequestHeader(false))(r)},
		{"Timeout", timeout.Middleware(timeout.Config{Timeout: 5 * time.Second})(id)},
		{"Gzip", compression.Middleware(compression.DefaultConfig())(id)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			req := httptest.NewRequest("GET", "/users/123456", nil)
			req.Header.Set("Accept-Encoding", "gzip")
			w := &sink{header: make(http.Header)}
			for b.Loop() {
				w.reset()
				tc.h.ServeHTTP(w, req)
				if w.status != 200 || w.size == 0 {
					b.Fatal("bad response")
				}
			}
			if tc.name == "Gzip" && w.header.Get("Content-Encoding") != "gzip" {
				b.Fatal("missing gzip")
			}
			b.ReportMetric(float64(w.size), "body-B/op")
		})
	}
}

func heap() int64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return int64(m.HeapAlloc)
}

func TestRetain(t *testing.T) {
	for _, mode := range []string{"original", "method", "path", "both"} {
		r := router.NewRouter(router.WithCacheCapacity(100))
		err := r.AddRoute("GET", "/users/:id", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if router.Param(req, "id") != req.URL.Path[len("/users/"):] {
				panic("wrong user")
			}
			w.WriteHeader(204)
		}))
		if err != nil {
			t.Fatal(err)
		}
		r.Freeze()
		w := &sink{header: make(http.Header)}
		before := heap()
		for i := range 100 {
			line := fmt.Sprintf("GET /users/%06d?q=%s HTTP/1.1\r\nHost: local\r\n\r\n", i, strings.Repeat("a", 64<<10))
			req, err := http.ReadRequest(bufio.NewReader(strings.NewReader(line)))
			if err != nil {
				t.Fatal(err)
			}
			if mode == "method" || mode == "both" {
				req.Method = strings.Clone(req.Method)
			}
			if mode == "path" || mode == "both" {
				req.URL.Path = strings.Clone(req.URL.Path)
			}
			w.reset()
			r.ServeHTTP(w, req)
			if err := req.Body.Close(); err != nil {
				t.Fatal(err)
			}
			if w.status != 204 {
				t.Fatal(w.status)
			}
		}
		after := heap()
		runtime.KeepAlive(r)
		t.Logf("%s delta=%d", mode, after-before)
	}
}

func TestLoop(t *testing.T) {
	data := map[string]any{"status": "ok"}
	r := router.NewRouter()
	if err := r.AddRoute("GET", "/users/:id", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if err := contract.WriteResponse(w, req, 200, data, nil); err != nil {
			panic(err)
		}
	})); err != nil {
		t.Fatal(err)
	}
	r.Freeze()
	id := requestid.Middleware()(r)
	for round := range 5 {
		for _, n := range []int{1, 8} {
			for j := range 3 {
				name := []string{"ID", "Timeout", "Gzip"}[(round+j)%3]
				var h http.Handler = id
				if name == "Gzip" {
					h = compression.Middleware(compression.DefaultConfig())(id)
				}
				if name == "Timeout" {
					h = timeout.Middleware(timeout.Config{Timeout: 5 * time.Second})(id)
				}
				srv := httptest.NewServer(h)
				tr := &http.Transport{DisableCompression: true, MaxIdleConnsPerHost: n}
				client := &http.Client{Transport: tr, Timeout: 10 * time.Second}
				samples := make([]time.Duration, 10000)
				start := time.Now()
				var wg sync.WaitGroup
				for worker := range n {
					wg.Go(func() {
						for i := -100 + worker; i < len(samples); i += n {
							ts := time.Now()
							req, err := http.NewRequest("GET", srv.URL+"/users/123456", nil)
							if err != nil {
								t.Error(err)
								return
							}
							req.Header.Set("Accept-Encoding", "gzip")
							resp, err := client.Do(req)
							if err != nil {
								t.Error(err)
								return
							}
							size, err := io.Copy(io.Discard, resp.Body)
							closeErr := resp.Body.Close()
							if err != nil || closeErr != nil || size == 0 || resp.StatusCode != 200 || (resp.Header.Get("Content-Encoding") == "gzip") != (name == "Gzip") {
								t.Error("invalid response")
								return
							}
							if i >= 0 {
								samples[i] = time.Since(ts)
							}
						}
					})
				}
				wg.Wait()
				tr.CloseIdleConnections()
				srv.Close()
				if t.Failed() {
					t.FailNow()
				}
				slices.Sort(samples)
				t.Logf("%s c=%d p50=%d p95=%d p99=%d total=%s", name, n, samples[4999].Nanoseconds(), samples[9499].Nanoseconds(), samples[9899].Nanoseconds(), time.Since(start))
			}
		}
	}
}
