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
	if !m.PreRead.Before(m.started) {
		result.CPU = m.CPU.milli(m.Previous, m.Read.Sub(m.PreRead))
	}
	window := m.Read.Sub(previous.Read)
	if m.started.Equal(previous.started) && window >= time.Millisecond && window <= 5*time.Minute {
		if result.CPU == nil {
			result.CPU = m.CPU.milli(previous.CPU, window)
		}
		if m.podman && previous.podman && m.CPU.System == 0 && previous.CPU.System == 0 && previous.CPU.CPUUsage.Total > 0 && m.CPU.CPUUsage.Total >= previous.CPU.CPUUsage.Total {
			milli := int64(math.Round(float64(m.CPU.CPUUsage.Total-previous.CPU.CPUUsage.Total) * 1000 / float64(window)))
			result.CPU = &milli
		}
		result.RX, result.TX = networkRates(previous.Networks, m.Networks, window)
	}
	if result.CPU == nil && result.Memory == nil && result.RX == nil && result.TX == nil {
		return nil
	}
	return result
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
