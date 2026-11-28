package cloudtest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/birdordev/plumego/contract"

	"with-cloud-manager/app/commands"
)

const (
	failoverBefore uint32 = iota
	failoverTransition
	failoverUnavailable
	failoverRecovered
)

const mixedReadRate, mixedReadSeconds, mixedPhaseMinimum = 20, 12, 5

type mixedFailoverReads struct {
	Phase       string  `json:"phase"`
	Reads       int     `json:"ok"`
	Unavailable int     `json:"unavailable"`
	P95MS       float64 `json:"p95_ms"`
}

type mixedReadSample struct {
	phase  uint32
	status int
}

type mixedReadResult struct {
	phases []mixedFailoverReads
	err    error
}

type mixedReadLoad struct {
	phase    atomic.Uint32
	progress [4]chan struct{}
	done     chan mixedReadResult
}

func startFailoverMixedReads(t *testing.T, api rolloutAPI, target rolloutPowerTarget) *mixedReadLoad {
	t.Helper()
	load := &mixedReadLoad{done: make(chan mixedReadResult, 1)}
	var counts [4]atomic.Int32
	for i := range load.progress {
		load.progress[i] = make(chan struct{})
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	path := rolloutProject + "/assets?limit=5&kind=instance"
	const budget = 250 * time.Millisecond
	start := time.Now()
	go func() {
		plan := commands.AssetArrivalPlan(mixedReadSeconds, mixedReadRate, 6, budget)
		samples := make([]mixedReadSample, mixedReadRate*mixedReadSeconds)
		arrivals, err := commands.DriveAssetArrivals(ctx, start, plan, func(ctx context.Context, index int, _ time.Time) error {
			phase := load.phase.Load()
			status, body, err := api.request(ctx, http.MethodGet, path, "", nil)
			if err != nil {
				return err
			}
			if status == http.StatusOK && phase != failoverUnavailable {
				err = checkFailoverAssets(body, target)
			} else if status == http.StatusServiceUnavailable && (phase == failoverTransition || phase == failoverUnavailable) {
				err = checkFailoverError(body, contract.CodeUnavailable, "asset inventory is unavailable")
			} else {
				err = fmt.Errorf("phase %d returned HTTP %d", phase, status)
			}
			samples[index] = mixedReadSample{phase, status}
			if err == nil && counts[phase].Add(1) == mixedPhaseMinimum {
				close(load.progress[phase])
			}
			return err
		})
		if err != nil {
			load.done <- mixedReadResult{err: err}
			return
		}
		phases := []mixedFailoverReads{{Phase: "before"}, {Phase: "transition"}, {Phase: "unavailable"}, {Phase: "recovered"}}
		var latency [4][]time.Duration
		for i, result := range arrivals {
			if result.Err != nil || result.Dropped {
				load.done <- mixedReadResult{err: fmt.Errorf("asset arrival %d: dropped=%t, error=%v", i, result.Dropped, result.Err)}
				return
			}
			sample := samples[i]
			latency[sample.phase] = append(latency[sample.phase], result.Latency)
			if sample.status == http.StatusOK {
				phases[sample.phase].Reads++
			} else {
				phases[sample.phase].Unavailable++
			}
		}
		for i, phase := range phases {
			p95 := commands.AssetLatencyP95(latency[i])
			phases[i].P95MS = p95.Seconds() * 1000
			if phase.Phase != "transition" && len(latency[i]) < mixedPhaseMinimum ||
				(uint32(i) == failoverBefore || uint32(i) == failoverRecovered) && p95 > budget {
				load.done <- mixedReadResult{err: fmt.Errorf("asset phase %s: samples=%d, p95=%s", phase.Phase, len(latency[i]), p95)}
				return
			}
		}
		load.done <- mixedReadResult{phases: phases}
	}()
	return load
}

func (l *mixedReadLoad) wait(t *testing.T, phase uint32) {
	t.Helper()
	select {
	case <-l.progress[phase]:
	case result := <-l.done:
		t.Fatalf("asset load ended before reaching phase %d: %v", phase, result.err)
	case <-time.After(mixedReadSeconds * time.Second):
		t.Fatalf("asset load did not reach phase %d", phase)
	}
}

func (l *mixedReadLoad) report(t *testing.T) []mixedFailoverReads {
	t.Helper()
	select {
	case result := <-l.done:
		if result.err != nil {
			t.Fatal(result.err)
		}
		return result.phases
	case <-time.After(mixedReadSeconds * time.Second):
		t.Fatal("asset load report did not finish")
		return nil
	}
}

func checkFailoverAssets(body []byte, target rolloutPowerTarget) error {
	var page struct {
		Data struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		return err
	}
	var primary, other bool
	for _, asset := range page.Data.Items {
		primary = primary || asset.ID == target.instance
		other = other || asset.ID == target.parked
	}
	if !primary || !other || len(page.Data.Items) != 2 {
		return fmt.Errorf("asset response did not contain both expected instances: count=%d", len(page.Data.Items))
	}
	return nil
}

func assertMixedWriteRejected(t *testing.T, api rolloutAPI, key string, payload []byte, want int, code string) {
	t.Helper()
	status, body, err := api.request(t.Context(), http.MethodPost, rolloutOperations, key, payload)
	if err != nil || status != want {
		t.Fatalf("submission %s: HTTP %d, want %d: %v", key, status, want, err)
	}
	message := "account administration is unavailable"
	if want == http.StatusForbidden {
		message = "account or project access is unavailable"
	}
	if err := checkFailoverError(body, code, message); err != nil {
		t.Fatalf("submission %s: %v", key, err)
	}
}

func checkFailoverError(body []byte, code, message string) error {
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return err
	}
	if envelope.Error.Code != code || envelope.Error.Message != message || len(envelope.Data) != 0 {
		return fmt.Errorf("unexpected error envelope: code=%q", envelope.Error.Code)
	}
	return nil
}
