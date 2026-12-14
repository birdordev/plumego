package localruntime

import (
	"cmp"
	"math"
	"slices"
)

func summarizeProcesses(previous, current processCounters, frequency uint64) *HostProcessSnapshot {
	items := make([]HostProcess, 0, len(current.items))
	for _, counter := range current.items {
		item := counter.HostProcess
		if old, ok := previous.items[item.PID]; ok {
			item.CPUMilli = processCPU(old, counter, frequency)
		}
		items = append(items, item)
	}
	snapshot := &HostProcessSnapshot{State: current.state, Truncated: len(items) > maxHostProcesses, Items: items}
	if snapshot.Truncated {
		snapshot.Items = keepHostProcesses(items)
	}
	slices.SortFunc(snapshot.Items, func(a, b HostProcess) int { return cmp.Compare(a.PID, b.PID) })
	return snapshot
}

func processCPU(old, now processCounter, frequency uint64) *int64 {
	elapsed := now.at.Sub(old.at).Seconds()
	if frequency == 0 || elapsed <= 0 || elapsed > 5 || old.ticks > now.ticks ||
		old.PID != now.PID || old.StartTicks != now.StartTicks || old.Name != now.Name {
		return nil
	}
	milli := math.Round(float64(now.ticks-old.ticks) * 1000 / (float64(frequency) * elapsed))
	if milli > 100_000_000 {
		return nil
	}
	value := int64(milli)
	return &value
}

func keepHostProcesses(items []HostProcess) []HostProcess {
	const topCPU = maxHostProcesses / 2
	cpu := func(item HostProcess) int64 {
		if item.CPUMilli == nil {
			return -1
		}
		return *item.CPUMilli
	}
	slices.SortFunc(items, func(a, b HostProcess) int {
		if order := cmp.Compare(cpu(b), cpu(a)); order != 0 {
			return order
		}
		return cmp.Compare(a.PID, b.PID)
	})
	result := make([]HostProcess, 0, maxHostProcesses)
	picked := make(map[int64]struct{}, topCPU)
	for _, candidate := range items[:topCPU] {
		if candidate.CPUMilli == nil {
			break
		}
		result = append(result, candidate)
		picked[candidate.PID] = struct{}{}
	}
	slices.SortFunc(items, func(a, b HostProcess) int {
		if order := cmp.Compare(b.RSSBytes, a.RSSBytes); order != 0 {
			return order
		}
		return cmp.Compare(a.PID, b.PID)
	})
	for _, candidate := range items {
		if _, exists := picked[candidate.PID]; exists {
			continue
		}
		result = append(result, candidate)
		if len(result) == maxHostProcesses {
			break
		}
	}
	return result
}
