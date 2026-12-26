// Command tail measures a fixed arrival schedule against a separate HTTP process.
package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"runtime/metrics"
	"slices"
	"strconv"
	"sync"
	"time"

	plumelog "github.com/birdordev/plumego/log"
	plumemetrics "github.com/birdordev/plumego/metrics"
	"github.com/birdordev/plumego/middleware/accesslog"
	"github.com/birdordev/plumego/middleware/compression"
	"github.com/birdordev/plumego/middleware/httpmetrics"
	"github.com/birdordev/plumego/middleware/requestid"
	"github.com/birdordev/plumego/middleware/timeout"
	"github.com/birdordev/plumego/router"
)

const observedPaths = 4096

type stats struct {
	Observations                                                          int64
	GC, Allocated, Heap, AfterTwoGC                                       uint64
	CPUSeconds, GCSeconds, SchedulerP99UpperSeconds, PauseP99UpperSeconds float64
}

func snapshot() []metrics.Sample {
	s := []metrics.Sample{
		{Name: "/gc/cycles/total:gc-cycles"},
		{Name: "/gc/heap/allocs:bytes"},
		{Name: "/gc/heap/frees:bytes"},
		{Name: "/cpu/classes/total:cpu-seconds"},
		{Name: "/cpu/classes/idle:cpu-seconds"},
		{Name: "/cpu/classes/gc/total:cpu-seconds"},
		{Name: "/sched/latencies:seconds"},
		{Name: "/sched/pauses/total/gc:seconds"},
	}
	metrics.Read(s)
	return s
}

func upper(a, b *metrics.Float64Histogram) float64 {
	var n uint64
	for i, v := range b.Counts {
		n += v - a.Counts[i]
	}
	if n == 0 {
		return 0
	}
	rank := (99*n + 99) / 100
	for i, v := range b.Counts {
		if v-a.Counts[i] >= rank {
			return b.Buckets[i+1]
		}
		rank -= v - a.Counts[i]
	}
	panic("invalid histogram")
}

func observedHandler(app http.Handler, collector *plumemetrics.BaseMetricsCollector) http.Handler {
	r := router.NewRouter()
	check(r.AddRoute("GET", "/items/:id", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("X-Item-ID", router.Param(req, "id"))
		app.ServeHTTP(w, req)
	}), router.WithRouteName("item")))
	r.Freeze()
	logger := plumelog.NewLogger(plumelog.LoggerConfig{Format: plumelog.LoggerFormatDiscard})
	wrap, err := accesslog.Middleware(accesslog.Config{Logger: logger})
	check(err)
	return wrap(httpmetrics.MiddlewareWithRouteLabels(collector)(r))
}

func serve(body []byte, known, observed bool) {
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		if known {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		}
		if _, err := w.Write(body); err != nil {
			log.Print(err)
		}
	})
	var endpoint http.Handler = app
	var collector *plumemetrics.BaseMetricsCollector
	if observed {
		collector = plumemetrics.NewBaseMetricsCollector()
		endpoint = observedHandler(app, collector)
	}
	h := compression.Middleware(compression.DefaultConfig())(timeout.Middleware(timeout.Config{Timeout: 5 * time.Second})(requestid.Middleware()(endpoint)))
	srv := httptest.NewServer(h)
	defer srv.Close()
	out := json.NewEncoder(os.Stdout)
	check(out.Encode(srv.URL))
	var signal [1]byte
	_, err := io.ReadFull(os.Stdin, signal[:])
	check(err)
	if observed {
		collector.Clear()
	}
	a := snapshot()
	check(out.Encode(true))
	_, err = io.ReadFull(os.Stdin, signal[:])
	check(err)
	b := snapshot()
	var observations int64
	if observed {
		observations = collector.GetStats().NameBreakdown[plumemetrics.MetricHTTPRequest]
	}
	delta := func(i int) float64 { return b[i].Value.Float64() - a[i].Value.Float64() }
	heap := func(s []metrics.Sample) uint64 { return s[1].Value.Uint64() - s[2].Value.Uint64() }
	runtime.GC()
	runtime.GC()
	check(out.Encode(stats{
		Observations:             observations,
		GC:                       b[0].Value.Uint64() - a[0].Value.Uint64(),
		Allocated:                b[1].Value.Uint64() - a[1].Value.Uint64(),
		Heap:                     heap(b),
		AfterTwoGC:               heap(snapshot()),
		CPUSeconds:               delta(3) - delta(4),
		GCSeconds:                delta(5),
		SchedulerP99UpperSeconds: upper(a[6].Value.Float64Histogram(), b[6].Value.Float64Histogram()),
		PauseP99UpperSeconds:     upper(a[7].Value.Float64Histogram(), b[7].Value.Float64Histogram()),
	}))
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

type result struct {
	Go, Platform                                              string
	P, Rate, Size, Limit, Offered, Completed, Dropped, Failed int
	Known                                                     bool
	Observed                                                  bool
	RPS, WireBytes                                            float64
	P95NS, P99NS, P999NS, LaunchP99NS                         time.Duration
	Server                                                    stats
}

func quantile(sorted []time.Duration, q int) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[(len(sorted)*q+999)/1000-1]
}

func main() {
	rate := flag.Int("rate", 2000, "offered requests per second")
	n := flag.Int("n", 10000, "scheduled arrivals")
	limit := flag.Int("limit", 96, "maximum in-flight requests")
	size := flag.Int("size", 4096, "payload bytes")
	known := flag.Bool("known", true, "declare body length")
	observed := flag.Bool("observed", false, "exercise 4096 route IDs with access logs and HTTP metrics")
	server := flag.Bool("server", false, "run child process")
	flag.Parse()
	if *rate < 1 || *rate > 1000000 || *size < 1 || *size > 1<<20 || *limit < 1 || *limit > 4096 || *n < 1 || *n > 10000000 {
		log.Fatal("invalid load parameters")
	}
	body := bytes.Repeat([]byte("abcdefgh"), (*size+7)/8)[:*size]
	if *server {
		serve(body, *known, *observed)
		return
	}
	exe, err := os.Executable()
	check(err)
	cmd := exec.Command(exe, "-server", "-size", strconv.Itoa(*size), fmt.Sprintf("-known=%t", *known), fmt.Sprintf("-observed=%t", *observed))
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	check(err)
	out, err := cmd.StdoutPipe()
	check(err)
	check(cmd.Start())
	dec := json.NewDecoder(out)
	var url string
	check(dec.Decode(&url))
	tr := &http.Transport{DisableCompression: true, MaxIdleConnsPerHost: *limit, MaxIdleConns: *limit}
	defer tr.CloseIdleConnections()
	client := http.Client{Transport: tr, Timeout: 7 * time.Second}
	readers := sync.Pool{New: func() any { return new(gzip.Reader) }}
	issue := func(i int) int {
		target, id := url, ""
		if *observed {
			id = strconv.Itoa(i % observedPaths)
			target += "/items/" + id
		}
		req, err := http.NewRequest("GET", target, nil)
		if err != nil {
			return 0
		}
		req.Header.Set("Accept-Encoding", "gzip")
		res, err := client.Do(req)
		if err != nil {
			return 0
		}
		defer res.Body.Close()
		if *observed && res.Header.Get("X-Item-ID") != id {
			return 0
		}
		if res.StatusCode != 200 || res.Header.Get("Content-Encoding") != "gzip" || res.Header.Get("X-Request-ID") == "" {
			return 0
		}
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			return 0
		}
		z := readers.Get().(*gzip.Reader)
		if z.Reset(bytes.NewReader(raw)) != nil {
			return 0
		}
		p, err := io.ReadAll(io.LimitReader(z, int64(len(body)+1)))
		if z.Close() != nil || err != nil || !bytes.Equal(body, p) {
			return 0
		}
		readers.Put(z)
		return len(raw)
	}
	for i := range 100 {
		if issue(i) == 0 {
			log.Fatal("warmup failed")
		}
	}
	r := result{Go: runtime.Version(), Platform: runtime.GOOS + "/" + runtime.GOARCH, P: runtime.GOMAXPROCS(0), Rate: *rate, Size: *size, Limit: *limit, Offered: *n, Known: *known, Observed: *observed}
	times := make([]time.Duration, *n)
	lag := make([]time.Duration, *n)
	wire := make([]int, *n)
	slots := make(chan struct{}, *limit)
	var wg sync.WaitGroup
	_, err = in.Write([]byte{1})
	check(err)
	var ready bool
	check(dec.Decode(&ready))
	// Schedule against the original clock, including launch lag in latency.
	// Saturation loses an arrival instead of slowing the offered workload.
	start := time.Now()
	for i := range *n {
		due := start.Add(time.Duration(i) * time.Second / time.Duration(*rate))
		time.Sleep(time.Until(due))
		select {
		case slots <- struct{}{}:
			wg.Go(func() {
				lag[i] = time.Since(due)
				wire[i] = issue(i)
				times[i] = time.Since(due)
				<-slots
			})
		default:
			r.Dropped++
		}
	}
	wg.Wait()
	elapsed := time.Since(start).Seconds()
	_, err = in.Write([]byte{1})
	check(err)
	check(in.Close())
	check(dec.Decode(&r.Server))
	check(cmd.Wait())
	// Compact successful samples only. A partial run still exits nonzero.
	for i, size := range wire {
		if size > 0 {
			times[r.Completed] = times[i]
			lag[r.Completed] = lag[i]
			r.Completed++
			r.WireBytes += float64(size)
		}
	}
	r.Failed = *n - r.Completed - r.Dropped
	r.RPS = float64(r.Completed) / math.Max(elapsed, float64(*n)/float64(*rate))
	if r.Completed > 0 {
		r.WireBytes /= float64(r.Completed)
	}
	times, lag = times[:r.Completed], lag[:r.Completed]
	slices.Sort(times)
	slices.Sort(lag)
	r.P95NS, r.P99NS, r.P999NS, r.LaunchP99NS = quantile(times, 950), quantile(times, 990), quantile(times, 999), quantile(lag, 990)
	check(json.NewEncoder(os.Stdout).Encode(r))
	if r.Completed != *n || (r.Observed && r.Server.Observations != int64(r.Completed)) {
		os.Exit(1)
	}
}
