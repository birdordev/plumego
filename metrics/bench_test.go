package metrics

import (
	"fmt"
	"testing"
	"time"
)

func BenchmarkBaselineMapAccess(b *testing.B) {
	m := map[string]int{"key": 100}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = m["key"]
	}
}

func BenchmarkBaselineTimeNow(b *testing.B) {
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = time.Now()
	}
}

func BenchmarkBaseCollectorRecord(b *testing.B) {
	collector := NewBaseMetricsCollector()
	ctx := b.Context()
	record := MetricRecord{
		Name:  "test",
		Value: 100,
		Labels: MetricLabels{
			"method": "GET",
			"path":   "/test",
		},
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		collector.Record(ctx, record)
	}
}

func BenchmarkBaseCollectorObserveHTTP(b *testing.B) {
	collector := NewBaseMetricsCollector()
	ctx := b.Context()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		collector.ObserveHTTP(ctx, "GET", "/test", 200, 100, 50*time.Millisecond)
	}
}

func BenchmarkNoopCollectorObserveHTTP(b *testing.B) {
	collector := NewNoopCollector()
	ctx := b.Context()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		collector.ObserveHTTP(ctx, "GET", "/test", 200, 100, 50*time.Millisecond)
	}
}

func BenchmarkMultiCollectorObserveHTTP(b *testing.B) {
	left := NewBaseMetricsCollector()
	right := NewBaseMetricsCollector()
	collector := NewMultiCollector(left, right)
	ctx := b.Context()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		collector.ObserveHTTP(ctx, "GET", "/test", 200, 100, 50*time.Millisecond)
	}
}

func BenchmarkBaseCollectorNameCardinality(b *testing.B) {
	for _, count := range []int{1, 1000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			names := make([]string, count)
			for i := range names {
				names[i] = fmt.Sprintf("metric-%d", i)
			}
			b.ReportAllocs()
			for b.Loop() {
				collector := NewBaseMetricsCollector()
				for _, name := range names {
					collector.Record(b.Context(), MetricRecord{Name: name})
				}
				stats := collector.GetStats()
				if stats.ActiveSeries != count {
					b.Fatal(stats.ActiveSeries)
				}
				collector.Clear()
				if collector.GetStats().ActiveSeries != 0 {
					b.Fatal("Clear retained names")
				}
			}
		})
	}
}

func BenchmarkMultiConstructionNilMix(b *testing.B) {
	var absent *BaseMetricsCollector
	active := NewBaseMetricsCollector()
	for _, count := range []int{2, 8, 64} {
		for _, stride := range []int{2, count + 1} {
			b.Run(fmt.Sprintf("%d-stride-%d", count, stride), func(b *testing.B) {
				input := make([]AggregateCollector, count)
				for i := range input {
					if i%stride == 0 {
						input[i] = active
					} else if i%2 == 1 {
						input[i] = absent
					}
				}
				b.ReportAllocs()
				for b.Loop() {
					_ = NewMultiCollector(input...)
				}
			})
		}
	}
}

func BenchmarkCollectorStatsSnapshot(b *testing.B) {
	for _, series := range []int{0, 32, 1024} {
		b.Run(fmt.Sprintf("series=%d", series), func(b *testing.B) {
			c := NewBaseMetricsCollector()
			ctx := b.Context()
			for i := range series {
				c.Record(ctx, MetricRecord{Name: fmt.Sprint(i)})
			}
			if stats := c.GetStats(); stats.ActiveSeries != series || len(stats.NameBreakdown) != series {
				b.Fatalf("unexpected number of series: %d", stats.ActiveSeries)
			}
			b.ReportAllocs()
			for b.Loop() {
				c.GetStats()
			}
		})
	}
}

// Mix HTTP observations with generic records and snapshots on the same collector.
func BenchmarkCollectorMixed(b *testing.B) {
	c := NewBaseMetricsCollector()
	ctx := b.Context()
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			for range 31 {
				c.ObserveHTTP(ctx, "GET", "/items/:id", 200, 0, 0)
			}
			c.Record(ctx, MetricRecord{Name: "other"})
			s := c.GetStats()
			if s.TotalRecords != s.NameBreakdown[MetricHTTPRequest]+s.NameBreakdown["other"] {
				b.Error("inconsistent snapshot")
				return
			}
		}
	})
	b.StopTimer()
	if c.GetStats().TotalRecords != int64(b.N)*32 {
		b.Fatal("lost observations")
	}
}
