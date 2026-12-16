package localruntime

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"
)

type dockerNetworkStats struct {
	RX uint64 `json:"rx_bytes"`
	TX uint64 `json:"tx_bytes"`
}

type dockerMeasurement struct {
	dockerStats
	started time.Time
	podman  bool
}

func collectContainerMeasurement(ctx context.Context, client *http.Client, base string, item dockerInspect, started time.Time) (dockerMeasurement, error) {
	result := dockerMeasurement{started: started}
	if err := dockerGet(ctx, client, base, "/containers/"+item.ID+"/stats", "stream=false&one-shot=true", &result.dockerStats); err != nil || result.Read.Before(started) {
		return dockerMeasurement{}, errors.Join(errObservation, err)
	}
	if item.HostConfig.NetworkMode == "host" || strings.HasPrefix(item.HostConfig.NetworkMode, "container:") {
		result.Networks = nil
	}
	// Discard samples across a restart between inspect and stats.
	var after struct {
		ID    string
		State struct{ StartedAt time.Time }
	}
	if err := dockerGet(ctx, client, base, "/containers/"+item.ID+"/json", "", &after); err != nil ||
		after.ID != item.ID || !after.State.StartedAt.Equal(started) {
		return dockerMeasurement{}, errors.Join(errObservation, err)
	}
	return result, nil
}

func (m dockerMeasurement) sample(previous dockerMeasurement) *ContainerSample {
	if m.Read.IsZero() {
		return nil
	}
	result := &ContainerSample{At: m.Read.UTC(), Memory: m.workingSet()}
	if !m.podman && !m.PreRead.Before(m.started) {
		result.CPU = m.CPU.milli(m.Previous, m.Read.Sub(m.PreRead))
	}
	window := m.Read.Sub(previous.Read)
	if m.started.Equal(previous.started) && window >= time.Millisecond && window <= 5*time.Minute {
		if m.podman && previous.podman {
			result.CPU = podmanMilli(previous.CPU.CPUUsage.Total, m.CPU.CPUUsage.Total, window)
		} else if !m.podman && !previous.podman && result.CPU == nil {
			result.CPU = m.CPU.milli(previous.CPU, window)
		}
		result.RX, result.TX = networkRates(previous.Networks, m.Networks, window)
	}
	if result.CPU == nil && result.Memory == nil && result.RX == nil && result.TX == nil {
		return nil
	}
	return result
}

// Podman 的系统计数不包含全部空闲时间，按容器消耗的纳秒数和实际采样间隔计算。
func podmanMilli(before, after *uint64, window time.Duration) *int64 {
	if before == nil || after == nil || *after < *before || window <= 0 {
		return nil
	}
	value := math.Round(float64(*after-*before) * 1000 / float64(window))
	if value > 100000000 {
		return nil
	}
	milli := int64(value)
	return &milli
}

func networkRates(previous, current map[string]dockerNetworkStats, window time.Duration) (*int64, *int64) {
	if len(current) == 0 || len(previous) != len(current) {
		return nil, nil
	}
	var rx, tx float64
	for name, data := range current {
		last, ok := previous[name]
		if !ok || data.RX < last.RX || data.TX < last.TX {
			return nil, nil
		}
		rx += float64(data.RX - last.RX)
		tx += float64(data.TX - last.TX)
	}
	rx, tx = rx/window.Seconds(), tx/window.Seconds()
	if rx >= 1<<45 || tx >= 1<<45 {
		return nil, nil
	}
	rxRate, txRate := int64(math.Round(rx)), int64(math.Round(tx))
	return &rxRate, &txRate
}
