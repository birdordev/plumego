package probe_test

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/birdordev/plumego/metrics"
	"github.com/birdordev/plumego/middleware/compression"
	"github.com/birdordev/plumego/middleware/requestid"
	"github.com/birdordev/plumego/middleware/timeout"
	"github.com/birdordev/plumego/router"
)

func BenchmarkPressure(b *testing.B) {
	for _, size := range []int{128, 16384} {
		payload := bytes.Repeat([]byte("abcdefgh"), size/8)
		app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			if _, err := w.Write(payload); err != nil {
				panic(err)
			}
		})
		for _, tc := range []struct {
			name string
			h    http.Handler
		}{
			{"Timeout", timeout.Middleware(timeout.Config{Timeout: 10 * time.Second})(app)},
			{"Gzip", compression.Middleware(compression.DefaultConfig())(app)},
		} {
			b.Run(fmt.Sprintf("%s/%d", tc.name, size), func(b *testing.B) {
				req := httptest.NewRequest("GET", "/", nil)
				req.Header.Set("Accept-Encoding", "gzip")
				b.SetParallelism(4)
				b.ResetTimer()
				b.RunParallel(func(pb *testing.PB) {
					w := &sink{header: make(http.Header)}
					for pb.Next() {
						w.reset()
						tc.h.ServeHTTP(w, req)
						if w.status != 200 || w.size == 0 || (tc.name == "Gzip") != (w.header.Get("Content-Encoding") == "gzip") {
							panic("unexpected response")
						}
					}
				})
			})
		}
	}
}

// TestPressureHTTP runs a closed-loop workload with independent TCP clients.
// Finish warm-up before sampling. Include body verification in client latency.
func TestPressureHTTP(t *testing.T) {
	const count = 4096
	body := strings.Repeat("abcdefgh", 512)
	for _, compressed := range []bool{false, true} {
		for _, clients := range []int{32, 96} {
			c := metrics.NewBaseMetricsCollector()
			r := router.NewRouter()
			if err := r.AddRoute("GET", "/users/:id", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				c.ObserveHTTP(req.Context(), "GET", "/users/:id", 200, len(body), 0)
				w.Header().Set("Content-Type", "text/plain")
				if _, err := io.WriteString(w, router.Param(req, "id")+body); err != nil {
					t.Error(err)
				}
			})); err != nil {
				t.Fatal(err)
			}
			r.Freeze()
			h := timeout.Middleware(timeout.Config{Timeout: 10 * time.Second})(requestid.Middleware()(r))
			if compressed {
				h = compression.Middleware(compression.DefaultConfig())(h)
			}
			srv := httptest.NewServer(h)
			tr := &http.Transport{MaxIdleConnsPerHost: clients, MaxIdleConns: clients, DisableCompression: true}
			client := &http.Client{Transport: tr, Timeout: 15 * time.Second}
			samples := make([]time.Duration, count)
			var wg, ready sync.WaitGroup
			ready.Add(clients)
			start := make(chan struct{})
			for worker := range clients {
				wg.Go(func() {
					var gz *gzip.Reader
					buf := make([]byte, len(body)+5)
					issue := func(i int) error {
						id := fmt.Sprintf("%04d", i)
						req, err := http.NewRequest("GET", srv.URL+"/users/"+id, nil)
						if err != nil {
							return err
						}
						if compressed {
							req.Header.Set("Accept-Encoding", "gzip")
						}
						res, err := client.Do(req)
						if err != nil {
							return err
						}
						defer res.Body.Close()
						if res.StatusCode != 200 || res.Header.Get("X-Request-ID") == "" || (res.Header.Get("Content-Encoding") == "gzip") != compressed {
							return fmt.Errorf("unexpected status or headers: %d", res.StatusCode)
						}
						var src io.Reader = res.Body
						if compressed {
							if gz == nil {
								gz, err = gzip.NewReader(src)
							} else {
								err = gz.Reset(src)
							}
							if err != nil {
								return err
							}
							defer gz.Close()
							src = gz
						}
						n, err := io.ReadFull(src, buf)
						if err != io.ErrUnexpectedEOF || n != len(buf)-1 || string(buf[:4]) != id || string(buf[4:n]) != body {
							return fmt.Errorf("bad body n=%d err=%v", n, err)
						}
						return nil
					}
					for j := range 4 {
						if err := issue(worker + j*clients); err != nil {
							t.Error(err)
							break
						}
					}
					ready.Done()
					<-start
					for i := worker; i < count; i += clients {
						ts := time.Now()
						if err := issue(i); err != nil {
							t.Error(err)
							return
						}
						samples[i] = time.Since(ts)
					}
				})
			}
			ready.Wait()
			ts := time.Now()
			close(start)
			wg.Wait()
			elapsed := time.Since(ts)
			tr.CloseIdleConnections()
			srv.Close()
			if t.Failed() || c.GetStats().TotalRecords != int64(count+4*clients) {
				t.Fatal("incomplete HTTP sample")
			}
			slices.Sort(samples)
			t.Logf("gzip=%t clients=%d n=%d p50=%d p95=%d p99=%d elapsed=%d", compressed, clients, count, samples[count/2-1], samples[(95*count+99)/100-1], samples[(99*count+99)/100-1], elapsed)
		}
	}
}
