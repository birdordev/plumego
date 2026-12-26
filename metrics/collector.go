package metrics

import (
	"context"
	"maps"
	"math"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// HTTP metrics
	MetricHTTPRequest = "http_request"
)

// MetricLabels represents key-value labels for metrics
type MetricLabels map[string]string

const (
	labelMethod = "method"
	labelPath   = "path"
	labelStatus = "status"
)

// MetricRecord represents a single metric record
type MetricRecord struct {
	// Name is the canonical metric identity across stable and extension-owned records.
	Name string
	// Value uses seconds as the canonical unit for duration/latency metrics.
	// Non-duration metrics (for example counters or queue depth) may use domain-specific units.
	Value     float64
	Labels    MetricLabels
	Timestamp time.Time
	Duration  time.Duration
	Error     error
}

func durationValueSeconds(duration time.Duration) float64 {
	return duration.Seconds()
}

// NewHTTPRecord returns the canonical stable record shape for HTTP request metrics.
//
// Response bytes are intentionally not encoded as labels because byte counts are
// measurements, not dimensions. Collectors that track bytes should keep that
// aggregation in their own implementation.
func NewHTTPRecord(method, path string, status int, duration time.Duration) MetricRecord {
	return MetricRecord{
		Name:      MetricHTTPRequest,
		Value:     durationValueSeconds(duration),
		Timestamp: time.Now(),
		Labels: MetricLabels{
			labelMethod: method,
			labelPath:   path,
			labelStatus: strconv.Itoa(status),
		},
		Duration: duration,
	}
}

// AggregateCollector is the stable collector surface.
// Prefer narrower interfaces at module boundaries and reserve this contract for
// collector implementations or fan-out adapters that need generic recording,
// shared HTTP observation, stats, and reset semantics.
type AggregateCollector interface {
	// Record records a single metric
	Record(ctx context.Context, record MetricRecord)

	// ObserveHTTP is a convenience method for HTTP request metrics
	ObserveHTTP(ctx context.Context, method, path string, status, bytes int, duration time.Duration)

	// GetStats returns current statistics
	GetStats() CollectorStats

	// Clear resets all metrics
	Clear()
}

// Recorder captures generic metric records without any domain-specific helpers.
type Recorder interface {
	Record(ctx context.Context, record MetricRecord)
}

// HTTPObserver captures only HTTP request metrics.
// Use this narrower contract in transport middleware that should not depend on
// the full cross-module metrics surface.
type HTTPObserver interface {
	ObserveHTTP(ctx context.Context, method, path string, status, bytes int, duration time.Duration)
}

// StatsReader exposes aggregated collector statistics.
type StatsReader interface {
	GetStats() CollectorStats
}

// Resetter clears accumulated metrics state.
type Resetter interface {
	Clear()
}

// CollectorStats provides a contract for collector statistics payloads.
//
// Counts supplied by collectors must be nonnegative.
//
// Mandatory fields for all collectors:
//   - TotalRecords: total number of records processed by the collector.
//   - ErrorRecords: number of records classified as errors.
//   - ActiveSeries: number of currently active metric series maintained.
//   - StartTime: collector start/reset time (zero only when intentionally unknown).
//
// Optional fields:
//   - NameBreakdown: per-metric-name counters when the collector can provide them.
type CollectorStats struct {
	TotalRecords  int64            `json:"total_records"`
	ErrorRecords  int64            `json:"error_records"`
	ActiveSeries  int              `json:"active_series"`
	StartTime     time.Time        `json:"start_time"`
	NameBreakdown map[string]int64 `json:"name_breakdown"`
}

// BaseMetricsCollector provides a base implementation for metrics collectors
type BaseMetricsCollector struct {
	mu          sync.RWMutex
	stats       CollectorStats
	httpRecords int64
	pending     atomic.Uint64
}

// NewBaseMetricsCollector creates a base metrics collector with counters that
// saturate at their maximum representable value.
func NewBaseMetricsCollector() *BaseMetricsCollector {
	b := &BaseMetricsCollector{stats: newCollectorStats(time.Now())}
	b.pending.Store(1)
	return b
}

// Record implements the aggregate collector contract.
func (b *BaseMetricsCollector) Record(ctx context.Context, record MetricRecord) {
	if b == nil {
		return
	}
	b.record(record.Name, metricRecordIsError(record))
}

func (b *BaseMetricsCollector) record(name string, isError bool) {
	if name == MetricHTTPRequest {
		b.recordHTTP(isError)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureInitializedLocked()

	b.stats.TotalRecords = addCounterSaturated(b.stats.TotalRecords, 1, math.MaxInt64)
	if name != "" {
		b.stats.NameBreakdown[name] = addCounterSaturated(b.stats.NameBreakdown[name], 1, math.MaxInt64)
	}

	if isError {
		b.stats.ErrorRecords = addCounterSaturated(b.stats.ErrorRecords, 1, math.MaxInt64)
	}
}

// ObserveHTTP counts each observation under [MetricHTTPRequest]. Status codes
// of 400 or higher count as errors. Method, path, byte count, and duration do
// not contribute to these statistics.
func (b *BaseMetricsCollector) ObserveHTTP(ctx context.Context, method, path string, status, bytes int, duration time.Duration) {
	if b != nil {
		b.recordHTTP(isHTTPErrorStatus(status))
	}
}

// Publish the HTTP total and error count in one atomic operation so a
// snapshot never sees half an observation. The low word stores total+1
// (zero means uninitialized). Errors in the high word cannot exceed total.
// On rollover, fold both counts into the saturated 64-bit counters under mu.
func (b *BaseMetricsCollector) recordHTTP(isError bool) {
	delta := uint64(1)
	if isError {
		delta += 1 << 32
	}
	for {
		p := b.pending.Load()
		if p == 0 || uint32(p) == math.MaxUint32 {
			b.rotateHTTP()
			continue
		}
		if b.pending.CompareAndSwap(p, p+delta) {
			return
		}
	}
}

func (b *BaseMetricsCollector) rotateHTTP() {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.pending.Load()
	switch uint32(p) {
	case 0:
		b.ensureInitializedLocked()
	case math.MaxUint32:
		total, errors := pendingHTTP(p)
		b.httpRecords = addCounterSaturated(b.httpRecords, total, math.MaxInt64)
		b.stats.TotalRecords = addCounterSaturated(b.stats.TotalRecords, total, math.MaxInt64)
		b.stats.ErrorRecords = addCounterSaturated(b.stats.ErrorRecords, errors, math.MaxInt64)
	default:
		return
	}
	b.pending.Store(1)
}

func pendingHTTP(p uint64) (int64, int64) {
	if p == 0 {
		return 0, 0
	}
	return int64(uint32(p) - 1), int64(p >> 32)
}

// GetStats returns a snapshot of the current statistics.
// NameBreakdown is a non-nil, writable map owned by the caller.
func (b *BaseMetricsCollector) GetStats() CollectorStats {
	if b == nil {
		return emptyCollectorStats()
	}

	// Capture rollover and pending counts together. Only generic series
	// need a map copy under the lock. HTTP-only collectors allocate after it.
	b.mu.RLock()
	stats := b.stats
	httpRecords := b.httpRecords
	total, errors := pendingHTTP(b.pending.Load())
	var breakdown map[string]int64
	if len(stats.NameBreakdown) > 0 {
		breakdown = maps.Clone(stats.NameBreakdown)
	}
	b.mu.RUnlock()

	if breakdown == nil {
		breakdown = make(map[string]int64)
	}
	stats.NameBreakdown = breakdown
	stats.TotalRecords = addCounterSaturated(stats.TotalRecords, total, math.MaxInt64)
	stats.ErrorRecords = addCounterSaturated(stats.ErrorRecords, errors, math.MaxInt64)
	if count := addCounterSaturated(httpRecords, total, math.MaxInt64); count != 0 {
		stats.NameBreakdown[MetricHTTPRequest] = count
	}
	stats.ActiveSeries = normalizedActiveSeries(stats)
	return stats
}

// Clear resets all metrics
func (b *BaseMetricsCollector) Clear() {
	if b == nil {
		return
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.stats = newCollectorStats(time.Now())
	b.httpRecords = 0
	b.pending.Store(1)
}

func (b *BaseMetricsCollector) ensureInitializedLocked() {
	if b.stats.NameBreakdown == nil {
		b.stats.NameBreakdown = make(map[string]int64)
	}
	if b.stats.StartTime.IsZero() {
		b.stats.StartTime = time.Now()
	}
}

func emptyCollectorStats() CollectorStats {
	return newCollectorStats(time.Time{})
}

func newCollectorStats(startTime time.Time) CollectorStats {
	return CollectorStats{
		StartTime:     startTime,
		NameBreakdown: make(map[string]int64),
	}
}

func normalizedActiveSeries(stats CollectorStats) int {
	if stats.ActiveSeries != 0 {
		return stats.ActiveSeries
	}
	return len(stats.NameBreakdown)
}

func metricRecordIsError(record MetricRecord) bool {
	if record.Error != nil {
		return true
	}
	if record.Name != MetricHTTPRequest {
		return false
	}
	status, err := strconv.Atoi(record.Labels[labelStatus])
	return err == nil && isHTTPErrorStatus(status)
}

func isHTTPErrorStatus(status int) bool { return status >= http.StatusBadRequest }

var (
	_ AggregateCollector = (*BaseMetricsCollector)(nil)
	_ Recorder           = (*BaseMetricsCollector)(nil)
	_ HTTPObserver       = (*BaseMetricsCollector)(nil)
	_ StatsReader        = (*BaseMetricsCollector)(nil)
	_ Resetter           = (*BaseMetricsCollector)(nil)
)
