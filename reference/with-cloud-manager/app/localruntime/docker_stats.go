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
		Total  uint64   `json:"total_usage"`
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
}

func (stats dockerStats) utilization() *Utilization {
	window := stats.Read.Sub(stats.PreRead)
	if stats.PreRead.IsZero() || window < time.Millisecond || window > 5*time.Minute ||
		stats.CPU.System <= stats.Previous.System || stats.CPU.CPUUsage.Total < stats.Previous.CPUUsage.Total || stats.Memory.Usage == nil {
		return nil
	}
	ncpu := stats.CPU.Online
	if ncpu == 0 {
		ncpu = uint64(len(stats.CPU.CPUUsage.PerCPU))
	}
	if ncpu == 0 || ncpu > 100000 {
		return nil
	}
	cpu := float64(stats.CPU.CPUUsage.Total-stats.Previous.CPUUsage.Total) /
		float64(stats.CPU.System-stats.Previous.System) * float64(ncpu) * 1000
	if cpu > float64(ncpu)*1000 {
		return nil
	}
	inactive, ok := stats.Memory.Stats["total_inactive_file"]
	if !ok {
		inactive = stats.Memory.Stats["inactive_file"]
	}
	if inactive < 0 || inactive > *stats.Memory.Usage {
		return nil
	}
	u := &Utilization{Source: "docker-engine", MeasuredAt: stats.Read.UTC(), WindowMS: window.Milliseconds(),
		CPUMilli: int64(math.Round(cpu)), MemoryBytes: *stats.Memory.Usage - inactive}
	if !u.ValidFor("container") {
		return nil
	}
	return u
}

func addDockerStats(ctx context.Context, client *http.Client, base string, items []Resource) {
	const maxContainers = 32
	var indices []int
	for index, item := range items {
		if item.Kind == "container" && item.State == "running" {
			if len(indices) == maxContainers {
				return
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
				var stats dockerStats
				if dockerGet(ctx, client, base, "/containers/"+container+"/stats", "stream=false", &stats) == nil {
					item.Utilization = stats.utilization()
				}
			}
		})
	}
	tasks.Wait()
}
