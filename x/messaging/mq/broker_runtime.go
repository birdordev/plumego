package mq

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"time"
)

// startMemSampler launches a goroutine that periodically samples memory usage
// and caches the result in cachedMemUsage. Interval: 5s.
func (b *InProcBroker) startMemSampler() {
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				b.sampleMemory()
			case <-b.memSamplerDone:
				return
			}
		}
	}()
}

// sampleMemory reads current memory stats and stores them in cachedMemUsage.
func (b *InProcBroker) sampleMemory() {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	b.cachedMemUsage.Store(ms.Alloc)
}

// executeWithObservability wraps an operation with observability logic.
func (b *InProcBroker) executeWithObservability(
	ctx context.Context,
	op Operation,
	topic string,
	fn func() error,
) (err error) {
	start := time.Now()
	panicked := false
	defer func() {
		if recovered := recover(); recovered != nil {
			panicked = true
			err = b.handlePanic(ctx, op, recovered)
		}
		b.observe(ctx, op, topic, start, err, panicked)
	}()
	return fn()
}

// checkMemoryLimit checks if cached memory usage exceeds the configured limit.
// The cache is updated by a background goroutine every 5 seconds to avoid
// runtime.ReadMemStats STW pauses on every Publish call.
func (b *InProcBroker) checkMemoryLimit() error {
	limit := b.currentConfig().MaxMemoryUsage
	if limit == 0 {
		return nil // No limit configured
	}
	usage := b.cachedMemUsage.Load()
	if usage > limit {
		return fmt.Errorf("%w: memory usage %d bytes exceeds limit %d bytes",
			ErrMemoryLimitExceeded, usage, limit)
	}
	return nil
}

// CloseWithContext shuts down the broker and passes ctx to shutdown observers.
// It reports errors from both persistence and the underlying broker. Persistence
// is closed at most once, even if its Close returns an error. The broker
// reports unhealthy from the start of shutdown.
func (b *InProcBroker) CloseWithContext(ctx context.Context) error {
	return b.executeWithObservability(ctx, OpClose, "", func() error {
		// Validate broker initialization
		if b == nil || b.ps == nil {
			return nil // Close is idempotent
		}

		b.closing.Store(true)

		// Stop background memory sampler if it was started.
		// sync.Once guarantees the channel is closed exactly once even if
		// Close() is called concurrently from multiple goroutines.
		if b.memSamplerDone != nil {
			b.memSamplerStop.Do(func() { close(b.memSamplerDone) })
		}

		b.closePriorityDispatchers()

		// Close ack tracker if it exists
		if b.ackTracker != nil {
			b.ackTracker.close()
		}

		// Close TTL tracker if it exists
		if b.ttlTracker != nil {
			b.ttlTracker.close()
		}

		// Close transaction manager if it exists
		if b.txManager != nil {
			b.txManager.close()
		}

		// Close dead letter manager if it exists
		if b.deadLetterManager != nil {
			b.deadLetterManager.close()
		}

		if b.persistenceManager != nil {
			if err := b.persistenceManager.close(); err != nil {
				persistenceErr := fmt.Errorf("failed to close persistence: %w", err)
				b.recordPersistenceError(persistenceErr)
				return errors.Join(persistenceErr, b.ps.Close())
			}
		}

		return b.ps.Close()
	})
}

// Close shuts down the broker using a background context and reports errors
// from persistence and the underlying broker.
func (b *InProcBroker) Close() error {
	return b.CloseWithContext(context.Background())
}

type panicSnapshot struct {
	message string
	at      time.Time
}

func (b *InProcBroker) handlePanic(ctx context.Context, op Operation, recovered any) error {
	err := fmt.Errorf("%w: %s", ErrRecoveredPanic, op)
	if b == nil {
		return err
	}
	b.lastPanic.Store(&panicSnapshot{message: err.Error(), at: time.Now()})
	if b.panicHandler != nil {
		func() {
			defer func() {
				_ = recover()
			}()
			b.panicHandler(ctx, op, recovered)
		}()
	}
	return err
}

func (b *InProcBroker) observe(ctx context.Context, op Operation, topic string, start time.Time, err error, panicked bool) {
	if b == nil || b.metrics == nil {
		return
	}

	duration := time.Since(start)

	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				_ = b.handlePanic(ctx, OpMetrics, recovered)
			}
		}()
		// Use the unified interface
		b.metrics.ObserveMQ(ctx, string(op), topic, duration, err, panicked)
	}()
}
