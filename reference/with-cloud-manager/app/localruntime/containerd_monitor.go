package localruntime

import (
	"context"
	"time"
)

type containerdMonitorFeed struct {
	source   containerdSource
	previous map[string]containerdCounters
}

func (a agent) pollContainerdMonitor(ctx context.Context, feed *containerdMonitorFeed) error {
	source := feed.source
	report := ContainerReport{Identity: source.identity(), Runtime: "containerd", Colima: source.Profile, Namespace: source.Namespace}
	return a.pollContainerReport(ctx, source.Name, report, source.MonitorLogs, feed.observe)
}

func (f *containerdMonitorFeed) observe(ctx context.Context) ([]MonitoredContainer, error) {
	source := f.source
	if err := source.verifyGuest(ctx); err != nil {
		return nil, err
	}
	ids, err := source.candidates(ctx)
	if err != nil {
		return nil, err
	}
	before, err := source.inspect(ctx, ids)
	if err != nil {
		return nil, err
	}
	approved := make([]string, 0, len(ids))
	running := make([]string, 0, len(ids))
	for _, id := range ids {
		item := before[id]
		if !source.allows(item) {
			continue
		}
		approved = append(approved, id)
		if item.State.Status == "running" && item.State.Pid > 0 {
			running = append(running, id)
		}
	}
	// Lifecycle data remains usable if one of the optional metric sources fails.
	metricsCtx, cancel := context.WithTimeout(ctx, 7*time.Second)
	usage, _ := source.stats(metricsCtx, running)
	counters, _ := source.counters(metricsCtx, running, before)
	cancel()
	after, err := source.inspect(ctx, approved)
	if err != nil {
		return nil, err
	}
	if err := source.verifyGuest(ctx); err != nil {
		return nil, err
	}
	next := make(map[string]containerdCounters, len(running))
	items := make([]MonitoredContainer, 0, len(approved))
	now := time.Now().UTC()
	for _, id := range approved {
		inspection := after[id]
		if !source.allows(inspection) {
			continue
		}
		item := source.container(inspection)
		if inspection.sameTask(before[id]) {
			sample := usage[id]
			if current, ok := counters[inspection.State.Pid]; ok {
				current.instance = inspection.State.StartedAt
				current.pid = inspection.State.Pid
				next[item.ID] = current
				previous := f.previous[item.ID]
				if inspection.hasDedicatedNetwork() && current.netns != "" && current.netns == previous.netns && current.instance != "" &&
					current.instance == previous.instance && current.pid == previous.pid {
					interval := current.at.Sub(previous.at)
					if interval >= time.Millisecond && interval <= 90*time.Second {
						sample.RX, sample.TX = networkRates(previous.interfaces, current.interfaces, interval)
						if sample.At.IsZero() {
							sample.At = current.at
						}
					}
				}
				item.OOMKilled = item.OOMKilled || current.oom
			}
			if item.Running() && item.Started != nil && sample.valid(*item.Started, now) {
				item.Usage = &sample
			}
		}
		if !item.valid(now) {
			return nil, errObservation
		}
		items = append(items, item)
	}
	f.previous = next
	return items, nil
}
