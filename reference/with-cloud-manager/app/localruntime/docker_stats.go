package localruntime

import (
	"context"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"
)

type dockerCPUStats struct {
	CPUUsage struct {
		Total  *uint64  `json:"total_usage"`
		PerCPU []uint64 `json:"percpu_usage"`
	} `json:"cpu_usage"`
	System uint64 `json:"system_cpu_usage"`
	Online uint64 `json:"online_cpus"`
}

type dockerStats struct {
	Read     time.Time      `json:"read"`
	PreRead  time.Time      `json:"preread"`
	CPU      dockerCPUStats `json:"cpu_stats"`
	Previous dockerCPUStats `json:"precpu_stats"`
	Memory   struct {
		Usage *int64           `json:"usage"`
		Stats map[string]int64 `json:"stats"`
	} `json:"memory_stats"`
	Networks map[string]dockerNetworkStats `json:"networks"`
}

func (stats dockerStats) utilization() *Utilization {
	window := stats.Read.Sub(stats.PreRead)
	cpu := stats.CPU.milli(stats.Previous, window)
	memory := stats.workingSet()
	if cpu == nil || memory == nil {
		return nil
	}
	u := &Utilization{Source: "docker-engine", MeasuredAt: stats.Read.UTC(), WindowMS: window.Milliseconds(),
		CPUMilli: *cpu, MemoryBytes: *memory}
	if !u.ValidFor("container") {
		return nil
	}
	return u
}

func (current dockerCPUStats) milli(previous dockerCPUStats, window time.Duration) *int64 {
	if window < time.Millisecond || window > 5*time.Minute || previous.System == 0 ||
		current.System <= previous.System || current.CPUUsage.Total == nil || previous.CPUUsage.Total == nil || *current.CPUUsage.Total < *previous.CPUUsage.Total {
		return nil
	}
	ncpu := current.Online
	if ncpu == 0 {
		ncpu = uint64(len(current.CPUUsage.PerCPU))
	}
	if ncpu == 0 || ncpu > 100000 {
		return nil
	}
	cpu := float64(*current.CPUUsage.Total-*previous.CPUUsage.Total) /
		float64(current.System-previous.System) * float64(ncpu) * 1000
	if cpu > float64(ncpu)*1000 {
		return nil
	}
	value := int64(math.Round(cpu))
	return &value
}

func (stats dockerStats) workingSet() *int64 {
	if stats.Memory.Usage == nil {
		return nil
	}
	inactive, ok := stats.Memory.Stats["total_inactive_file"]
	if !ok {
		inactive = stats.Memory.Stats["inactive_file"]
	}
	if inactive < 0 || inactive > *stats.Memory.Usage {
		return nil
	}
	value := *stats.Memory.Usage - inactive
	return &value
}

func sampleDockerStats(ctx context.Context, client *http.Client, base string, items []Resource, kiri bool) {
	const maxContainers = 32
	var indices []int
	for index, item := range items {
		if item.Kind == "container" && item.State == "running" {
			if len(indices) == maxContainers {
				break
			}
			indices = append(indices, index)
		}
	}

	var tasks sync.WaitGroup
	workers := min(4, len(indices))
	for offset := range workers {
		tasks.Go(func() {
			for at := offset; at < len(indices); at += workers {
				item := &items[indices[at]]
				last := strings.LastIndexByte(item.ID, ':')
				if last < 0 {
					continue
				}
				container := item.ID[last+1:]
				if len(container) != 64 || !validSHA(container) {
					continue
				}
				if kiri {
					item.Utilization = kiriUsage(ctx, client, base, container)
					continue
				}
				var stats dockerStats
				if dockerGet(ctx, client, base, "/containers/"+container+"/stats", "stream=false", &stats) == nil {
					item.Utilization = stats.utilization()
				}
			}
		})
	}
	tasks.Wait()
}

// Kiri 的双样本响应可能共享同一时间戳。使用两个独立的单次读数，并核对启动代次。
func kiriUsage(ctx context.Context, client *http.Client, base, id string) *Utilization {
	path := "/containers/" + id
	var before, after dockerInspect
	var first, second dockerStats
	const query = "stream=false&one-shot=true"
	if dockerGet(ctx, client, base, path+"/json", "", &before) != nil || before.ID != id || before.State.StartedAt.IsZero() ||
		dockerGet(ctx, client, base, path+"/stats", query, &first) != nil || first.Read.Before(before.State.StartedAt) {
		return nil
	}
	select {
	case <-ctx.Done():
		return nil
	case <-time.After(500 * time.Millisecond):
	}
	if dockerGet(ctx, client, base, path+"/stats", query, &second) != nil ||
		dockerGet(ctx, client, base, path+"/json", "", &after) != nil || after.ID != id || !before.State.StartedAt.Equal(after.State.StartedAt) {
		return nil
	}
	second.PreRead, second.Previous = first.Read, first.CPU
	return second.utilization()
}
