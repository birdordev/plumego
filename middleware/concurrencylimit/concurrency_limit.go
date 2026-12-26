package concurrencylimit

import (
	"context"
	"math"
	"net/http"
	"time"

	"github.com/birdordev/plumego/contract"
	internaltransport "github.com/birdordev/plumego/internal/httputil"
	mw "github.com/birdordev/plumego/middleware"
)

const defaultQueueTimeout = 100 * time.Millisecond

// Config controls concurrency limiting behavior.
type Config struct {
	// MaxConcurrent is the maximum number of requests processed at once. Values
	// less than or equal to zero disable the middleware.
	MaxConcurrent int

	// QueueDepth is the number of additional requests allowed to wait for a
	// worker. Negative values are treated as zero. The total capacity for
	// active and queued requests is capped at math.MaxInt.
	QueueDepth int

	// QueueTimeout is the maximum time a queued request can wait. A non-positive
	// value uses the package default.
	QueueTimeout time.Duration
}

// DefaultConfig returns a concurrency limit config with package defaults.
func DefaultConfig(maxConcurrent int) Config {
	return Config{
		MaxConcurrent: maxConcurrent,
		QueueTimeout:  defaultQueueTimeout,
	}
}

// Middleware restricts how many requests can be processed concurrently using a
// named configuration object.
func Middleware(config Config) mw.Middleware {
	if config.MaxConcurrent <= 0 {
		return func(next http.Handler) http.Handler { return next }
	}

	if config.QueueDepth < 0 {
		config.QueueDepth = 0
	}
	if config.QueueTimeout <= 0 {
		config.QueueTimeout = defaultQueueTimeout
	}

	queueDepth := min(config.QueueDepth, math.MaxInt-config.MaxConcurrent)
	queue := make(chan struct{}, config.MaxConcurrent+queueDepth)
	// Without waiters the admission slot is also the worker slot.
	var sem chan struct{}
	if queueDepth > 0 {
		sem = make(chan struct{}, config.MaxConcurrent)
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
				return
			default:
			}

			select {
			case queue <- struct{}{}:
				defer func() { <-queue }()
			case <-r.Context().Done():
				return
			default:
				if r.Context().Err() != nil {
					return
				}
				internaltransport.WriteTransportError(w, r, http.StatusServiceUnavailable, contract.CodeServerBusy, "server is throttling concurrent requests", nil)
				return
			}

			if sem != nil {
				select {
				case sem <- struct{}{}:
				case <-r.Context().Done():
					return
				default:
					if !waitForWorker(r.Context(), sem, config.QueueTimeout) {
						if r.Context().Err() != nil {
							return
						}
						internaltransport.WriteTransportError(w, r, http.StatusServiceUnavailable, contract.CodeServerQueueTimeout, "request timed out waiting for an available worker", map[string]any{
							"queue_occupancy": len(queue),
							"queue_capacity":  cap(queue),
						})
						return
					}
				}
				defer func() { <-sem }()
			}

			if r.Context().Err() != nil {
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func waitForWorker(ctx context.Context, slots chan struct{}, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()

	select {
	case slots <- struct{}{}:
		// The slot and timer may be ready together. Reject expired admissions.
		if time.Now().Before(deadline) {
			return true
		}
		<-slots
	case <-ctx.Done():
	case <-timer.C:
	}
	return false
}
