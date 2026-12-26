package metrics

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"
)

type labelMutatingCollector struct{ *NoopCollector }

func (c *labelMutatingCollector) Record(_ context.Context, record MetricRecord) {
	record.Labels["status"] = "200"
}

func TestFanoutLabelsAreIsolated(t *testing.T) {
	observer := NewBaseMetricsCollector()
	mutator := &labelMutatingCollector{NewNoopCollector()}
	multi := NewMultiCollector(mutator, observer)
	record := MetricRecord{Name: MetricHTTPRequest, Labels: MetricLabels{"status": "500"}}
	multi.Record(t.Context(), record)
	if record.Labels["status"] != "500" {
		t.Fatal("child mutated caller labels")
	}
	if observer.GetStats().ErrorRecords != 1 {
		t.Fatal("child mutation changed sibling error classification")
	}
}

func TestConcurrentRecordClearAndSnapshots(t *testing.T) {
	var collector BaseMetricsCollector
	const writers, iterations = 8, 250
	runWriters := func() {
		var wg sync.WaitGroup
		for range writers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range iterations {
					status := "200"
					if i%2 == 0 {
						status = "500"
					}
					collector.Record(nil, MetricRecord{Name: MetricHTTPRequest, Labels: MetricLabels{"status": status}})
				}
			}()
		}
		wg.Wait()
	}
	done, reading := make(chan struct{}), make(chan struct{})
	failures := make(chan string, 1)
	go func() {
		defer close(reading)
		for {
			stats := collector.GetStats()
			var total int64
			for _, count := range stats.NameBreakdown {
				total += count
			}
			if total != stats.TotalRecords || stats.ErrorRecords > total || stats.ErrorRecords < 0 || stats.ActiveSeries != len(stats.NameBreakdown) {
				failures <- "inconsistent statistics snapshot"
				return
			}
			stats.NameBreakdown["caller-owned"] = 123
			select {
			case <-done:
				return
			default:
			}
		}
	}()
	clearing := make(chan struct{})
	go func() {
		defer close(clearing)
		for range 100 {
			collector.Clear()
		}
	}()
	runWriters()
	<-clearing
	close(done)
	<-reading
	select {
	case failure := <-failures:
		t.Fatal(failure)
	default:
	}
	collector.Clear()
	runWriters()
	stats := collector.GetStats()
	if stats.TotalRecords != writers*iterations || stats.ErrorRecords != writers*iterations/2 || stats.NameBreakdown[MetricHTTPRequest] != writers*iterations || stats.ActiveSeries != 1 {
		t.Fatalf("lost updates: %+v", stats)
	}
}

func TestConcurrentFanoutDoesNotShareInputLabels(t *testing.T) {
	base := NewBaseMetricsCollector()
	multi := NewMultiCollector(&labelMutatingCollector{NewNoopCollector()}, base)
	record := MetricRecord{Name: MetricHTTPRequest, Labels: MetricLabels{"status": "500"}}
	const writers, iterations = 8, 100
	var wg sync.WaitGroup
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range iterations {
				multi.Record(nil, record)
			}
		}()
	}
	wg.Wait()
	if stats := base.GetStats(); stats.TotalRecords != writers*iterations || stats.ErrorRecords != writers*iterations {
		t.Fatalf("inconsistent fanout: %+v", stats)
	}
	if record.Labels["status"] != "500" {
		t.Fatal("fanout mutated shared input")
	}
}

type contextRecordingCollector struct {
	*NoopCollector
	got    context.Context
	status string
}

func (c *contextRecordingCollector) Record(ctx context.Context, record MetricRecord) {
	c.got = ctx
	c.status = record.Labels["status"]
}

func TestFanoutPreservesCallerContextAndIsolatesLabels(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	observer := &contextRecordingCollector{NoopCollector: NewNoopCollector()}
	multi := NewMultiCollector(&labelMutatingCollector{NewNoopCollector()}, observer)
	record := MetricRecord{Labels: MetricLabels{"status": "500"}}
	multi.Record(ctx, record)
	if observer.got != ctx || observer.got.Err() != context.Canceled || observer.status != "500" || record.Labels["status"] != "500" {
		t.Fatal("context or labels changed in fan-out")
	}
}

func TestConcurrentHTTPRecordAndObserveClassification(t *testing.T) {
	statuses := []int{200, 399, 400, 404, 500}
	collector := NewBaseMetricsCollector()
	var workers sync.WaitGroup
	for _, status := range statuses {
		workers.Go(func() {
			collector.ObserveHTTP(t.Context(), http.MethodGet, "/", status, 0, time.Millisecond)
		})
		workers.Go(func() {
			collector.Record(t.Context(), NewHTTPRecord(http.MethodGet, "/", status, time.Millisecond))
		})
	}
	workers.Wait()
	stats := collector.GetStats()
	if stats.TotalRecords != 10 || stats.ErrorRecords != 6 ||
		stats.NameBreakdown[MetricHTTPRequest] != 10 || stats.ActiveSeries != 1 {
		t.Fatalf("unexpected mixed collector stats: %+v", stats)
	}
}

func TestCollectorClearAndNewSeriesDoNotTearSnapshots(t *testing.T) {
	c := NewBaseMetricsCollector()
	for range 20 {
		c.Clear()
		c.Record(t.Context(), MetricRecord{Name: "old"})
		before := c.GetStats()
		start := make(chan struct{})
		var workers sync.WaitGroup
		workers.Go(func() { <-start; c.Clear() })
		workers.Go(func() { <-start; c.Record(t.Context(), MetricRecord{Name: "new"}) })
		close(start)
		for range 20 {
			snapshot := c.GetStats()
			if total := snapshot.NameBreakdown["new"] + snapshot.NameBreakdown["old"]; snapshot.TotalRecords != total ||
				snapshot.ActiveSeries != len(snapshot.NameBreakdown) || total > 2 || snapshot.StartTime.Before(before.StartTime) {
				t.Errorf("incoherent snapshot=%+v", snapshot)
			}
		}
		workers.Wait()
		if before.TotalRecords != 1 || before.NameBreakdown["old"] != 1 || len(before.NameBreakdown) != 1 {
			t.Fatalf("old snapshot=%+v", before)
		}
	}
}

func TestHTTPPendingRollover(t *testing.T) {
	c := NewBaseMetricsCollector()
	const full = 1<<32 - 1
	c.pending.Store(uint64(23)<<32 | full)
	c.ObserveHTTP(t.Context(), "GET", "/", 500, 0, 0)
	c.Record(t.Context(), MetricRecord{Name: "other"})
	got := c.GetStats()
	if got.TotalRecords != full+1 || got.ErrorRecords != 24 || got.NameBreakdown[MetricHTTPRequest] != full || got.ActiveSeries != 2 {
		t.Fatalf("after rollover: %+v", got)
	}
	c.Clear()
	if got := c.GetStats(); got.TotalRecords != 0 || got.ErrorRecords != 0 || len(got.NameBreakdown) != 0 {
		t.Fatalf("after reset: %+v", got)
	}
}

func TestConcurrentHTTPRolloverAndResetKeepSnapshotsCoherent(t *testing.T) {
	const full = 1<<32 - 1
	for _, reset := range []bool{false, true} {
		c := NewBaseMetricsCollector()
		// Seed identical totals and errors one observation before rollover.
		c.pending.Store(uint64(full-2)<<32 | (full - 1))
		start := make(chan struct{})
		var workers sync.WaitGroup
		const writers = 8
		for range writers {
			workers.Go(func() { <-start; c.ObserveHTTP(t.Context(), "GET", "/", 500, 0, 0) })
		}
		if reset {
			workers.Go(func() { <-start; c.Clear() })
		}
		close(start)
		check := func() int64 {
			s := c.GetStats()
			if s.TotalRecords != s.ErrorRecords || s.NameBreakdown[MetricHTTPRequest] != s.TotalRecords || len(s.NameBreakdown) != s.ActiveSeries {
				t.Errorf("torn snapshot: %+v", s)
			}
			clear(s.NameBreakdown)
			return s.TotalRecords
		}
		for range writers {
			check()
		}
		workers.Wait()
		if n := check(); (!reset && n != full-2+writers) || (reset && (n < 0 || n > writers)) {
			t.Fatalf("reset=%v total=%d", reset, n)
		}
	}
}
