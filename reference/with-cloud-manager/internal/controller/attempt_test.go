package controller

import (
	"context"
	"errors"
	"testing"
	"time"

	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestScheduleFailureReason(t *testing.T) {
	for _, test := range []struct {
		cause           error
		outcome, reason string
	}{
		{nil, "success", ""},
		{provider.ErrInventoryCursorLoop, "failure", "cursor_loop"},
		{&provider.Failure{Kind: provider.ExpiredCursor}, "failure", "expired_cursor"},
		{&provider.Failure{Kind: provider.Unauthorized}, "failure", "unauthorized"},
		{&provider.Failure{Kind: provider.Throttled, RetryAfter: time.Minute}, "throttled", "throttled"},
		{&provider.Failure{Kind: provider.Transient}, "failure", "transient"},
		{&provider.Failure{Kind: provider.InvalidResponse}, "failure", "invalid_response"},
		{&provider.Failure{Kind: provider.Unsupported}, "failure", "unsupported"},
		{errors.Join(provider.ErrInventoryCursorLoop, inventory.ErrStale), "failure", "stale_scope"},
		{context.DeadlineExceeded, "failure", "deadline_exceeded"},
		{&provider.Failure{Kind: "unrecognized_fixture"}, "failure", "execution_failed"},
		{errors.New("private fixture details"), "failure", "execution_failed"},
	} {
		result := nextAttempt(job{interval: time.Hour}, test.cause)
		if result.outcome != test.outcome || result.reason != test.reason {
			t.Errorf("cause=%v: got %q/%q, want %q/%q", test.cause, result.outcome, result.reason, test.outcome, test.reason)
		}
	}
}
