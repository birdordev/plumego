package localruntime

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func TestWorkspaceRangePollSchedule(t *testing.T) {
	for _, tt := range []struct {
		name    string
		active  []bool
		elapsed []int64
	}{
		{"idle", nil, []int64{0}},
		{"backoff", []bool{true}, []int64{0, 150, 450, 1050}},
		{"resume", []bool{true, false, true, true}, []int64{0, 150, 450, 600, 750, 1050, 1650}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				var observed []int64
				err := followWorkspaceRanges(t.Context(), func(context.Context) (bool, error) {
					i := len(observed)
					if i >= len(tt.elapsed) {
						t.Fatal("unexpected poll")
					}
					observed = append(observed, time.Since(start).Milliseconds())
					return i < len(tt.active) && tt.active[i], nil
				})
				if err != nil || !slices.Equal(observed, tt.elapsed) {
					t.Fatalf("poll times %v, error %v", observed, err)
				}
			})
		})
	}
}

func TestWorkspaceRangePollStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		denied := errors.New("revoked")
		count := 0
		err := followWorkspaceRanges(t.Context(), func(context.Context) (bool, error) {
			count++
			if count == 1 {
				return true, nil
			}
			return true, denied
		})
		if count != 2 || !errors.Is(err, denied) {
			t.Fatalf("polls %d: %v", count, err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		time.AfterFunc(50*time.Millisecond, cancel)
		start := time.Now()
		count = 0
		err = followWorkspaceRanges(ctx, func(context.Context) (bool, error) {
			count++
			return true, nil
		})
		if count != 1 || !errors.Is(err, context.Canceled) || time.Since(start) != 50*time.Millisecond {
			t.Fatalf("polls %d: %v", count, err)
		}
	})
}
