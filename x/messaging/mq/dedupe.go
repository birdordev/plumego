package mq

import (
	"context"
	"errors"
	"strings"
	"time"
)

// TaskDeduper tracks completion, not exclusive execution. Concurrent consumers
// can both observe a miss. A lookup error is not permission to execute.
// MarkCompleted must not renew a live marker. Nonpositive TTL selects the
// adapter default. Both calls must honor cancellation.
type TaskDeduper interface {
	IsCompleted(ctx context.Context, key string) (bool, error)
	MarkCompleted(ctx context.Context, key string, ttl time.Duration) error
}

var errCompletionConflict = errors.New("mq: conflicting task completion record")

func completionKey(prefix, key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	return prefix + key
}

func completionTTL(ttl time.Duration) time.Duration {
	if ttl <= 0 {
		return 24 * time.Hour
	}
	return ttl
}
