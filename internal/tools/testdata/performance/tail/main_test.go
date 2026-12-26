package main

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"runtime/metrics"
	"testing"
	"time"

	plumemetrics "github.com/birdordev/plumego/metrics"
)

func TestObservedHandlerMeasuresOnlyScheduledRequests(t *testing.T) {
	c := plumemetrics.NewBaseMetricsCollector()
	h := observedHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Pattern != "/items/:id" {
			t.Errorf("unexpected route %q", r.Pattern)
		}
		w.WriteHeader(http.StatusNoContent)
	}), c)
	for i, id := range []string{"0", "4095", "0"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/items/"+id, nil))
		if w.Code != http.StatusNoContent || w.Header().Get("X-Item-ID") != id {
			t.Fatalf("unexpected response for item %s", id)
		}
		if i == 0 {
			c.Clear()
		}
	}
	if s := c.GetStats(); s.NameBreakdown[plumemetrics.MetricHTTPRequest] != 2 || s.ErrorRecords != 0 {
		t.Fatalf("unexpected observations: %+v", s)
	}
}

// BenchmarkLevels measures steady-state reset, compression and footer costs.
func BenchmarkLevels(b *testing.B) {
	for _, size := range []int{64, 4096, 16384, 262144} {
		for _, kind := range []string{"repeat", "random"} {
			data := bytes.Repeat([]byte("abcdefgh"), size/8)
			if kind == "random" {
				rng := rand.New(rand.NewPCG(1, 2))
				for i := range data {
					data[i] = byte(rng.Uint32())
				}
			}
			for _, level := range []int{1, 3, 6, 9} {
				b.Run(fmt.Sprintf("%s/%d/%d", kind, size, level), func(b *testing.B) {
					var dst bytes.Buffer
					w, err := gzip.NewWriterLevel(&dst, level)
					if err != nil {
						b.Fatal(err)
					}
					encode := func() {
						dst.Reset()
						w.Reset(&dst)
						if _, err := w.Write(data); err != nil {
							b.Fatal(err)
						}
						if err := w.Close(); err != nil {
							b.Fatal(err)
						}
					}
					encode()
					b.ReportAllocs()
					for b.Loop() {
						encode()
					}
					b.ReportMetric(float64(dst.Len()), "wire-B")
				})
			}
		}
	}
}

func TestTailRanks(t *testing.T) {
	values := make([]time.Duration, 10000)
	for i := range values {
		values[i] = time.Duration(i + 1)
	}
	for _, q := range []int{950, 990, 999} {
		if got := quantile(values, q); got != time.Duration(q*10) {
			t.Fatalf("rank %d: %d", q, got)
		}
	}
	if quantile(nil, 999) != 0 || quantile(values[:3], 999) != 3 {
		t.Fatal("invalid small sample rank")
	}
}

func TestIntervalHistogram(t *testing.T) {
	a := &metrics.Float64Histogram{Buckets: []float64{0, 1, 2, 3}, Counts: []uint64{1000, 0, 0}}
	b := &metrics.Float64Histogram{Buckets: a.Buckets, Counts: []uint64{1000, 99, 1}}
	if upper(a, b) != 2 || upper(a, a) != 0 {
		t.Fatal("expected interval counts only")
	}
}
