package commands

import (
	"context"
	"slices"
	"sync"
	"time"
)

type assetArrivalRate struct {
	Requests, rate, workers, waiting int
	dropElapsedSlots                 bool
	slots                            []assetArrivalSlot
}

type assetArrivalSlot struct {
	offset, expires time.Duration
}

func fixedArrivalOffset(rate, index int) time.Duration {
	return time.Duration(index) * time.Second / time.Duration(rate)
}

func (p assetArrivalRate) slot(index int) assetArrivalSlot {
	if p.slots != nil {
		return p.slots[index]
	}
	return assetArrivalSlot{offset: fixedArrivalOffset(p.rate, index), expires: fixedArrivalOffset(p.rate, index+1)}
}

func AssetLatencyP95(latencies []time.Duration) time.Duration {
	if len(latencies) == 0 {
		return 0
	}
	slices.Sort(latencies)
	return latencies[len(latencies)-len(latencies)/20-1]
}

type assetArrivalResult struct {
	Latency time.Duration
	Err     error
	Dropped bool
}

func AssetArrivalPlan(seconds, rate, workers int, maxP95 time.Duration) assetArrivalRate {
	waiting := int(maxP95*time.Duration(rate)/time.Second) - workers
	return assetArrivalRate{Requests: seconds * rate, rate: rate, workers: workers, waiting: max(1, waiting)}
}

func DriveAssetArrivals(ctx context.Context, start time.Time, plan assetArrivalRate,
	read func(context.Context, int, time.Time) error,
) ([]assetArrivalResult, error) {
	type arrival struct {
		index int
		at    time.Time
	}
	results := make([]assetArrivalResult, plan.Requests)
	queue := make(chan arrival, plan.waiting)
	var workers sync.WaitGroup
	for range plan.workers {
		workers.Go(func() {
			for r := range queue {
				if ctx.Err() != nil {
					return
				}
				results[r.index].Err = read(ctx, r.index, r.at)
				results[r.index].Latency = time.Since(r.at)
			}
		})
	}
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	for i := range plan.Requests {
		slot := plan.slot(i)
		at := start.Add(slot.offset)
		if waitForAssetArrival(ctx, timer, at, time.Until) != nil {
			break
		}
		if plan.dropElapsedSlots && !time.Now().Before(start.Add(slot.expires)) {
			results[i].Dropped = true
			continue
		}
		select {
		case queue <- arrival{i, at}:
		default:
			results[i].Dropped = true
		}
	}
	close(queue)
	workers.Wait()
	if err := ctx.Err(); err != nil {
		return results, err
	}
	return results, nil
}

func waitForAssetArrival(ctx context.Context, timer *time.Timer, at time.Time, until func(time.Time) time.Duration) error {
	// 等待期间墙上时钟可能回拨，计时器唤醒后复核计划时刻。
	for delay := until(at); delay > 0; delay = until(at) {
		timer.Reset(delay)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	return ctx.Err()
}
