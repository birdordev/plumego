package localruntime

import (
	"context"
	"errors"
	"sync"
	"time"
)

type containerLimitObservation struct {
	State      string                 `json:"state"`
	ObservedAt time.Time              `json:"observed_at"`
	Hierarchy  *PodmanHierarchyLimits `json:"hierarchy,omitempty"`
}

// 观测随运行状态变化，不能参与审批配置比较。
func (t containerLifecycleTarget) matchesConfig(other containerLifecycleTarget) bool {
	t.Observation, other.Observation = nil, nil
	return t == other
}

func (t containerLifecycleTarget) observable() bool {
	return t.Runtime == "podman" && t.Limits != (ContainerResourceLimits{})
}

func (t containerLifecycleTarget) validObservation() bool {
	o := t.Observation
	if o == nil {
		return true
	}
	if !t.observable() || o.ObservedAt.IsZero() || o.ObservedAt.After(time.Now().Add(time.Minute)) {
		return false
	}
	h := o.Hierarchy
	switch o.State {
	case "absent", "created", "exited", "unavailable":
		return h == nil
	case "running", "paused":
		if h == nil {
			return false
		}
	default:
		return false
	}
	q, p := h.CPUQuotaUS, h.CPUPeriodUS
	if t.Limits.CPUMillis == 0 {
		if q != 0 || p != 0 || h.CPUConstrained {
			return false
		}
	} else {
		if q <= 0 || q > 32_000_000 || p <= 0 || p > 1_000_000 {
			return false
		}
		ceiling := int64(t.Limits.CPUMillis) * p
		if q*1000 > ceiling || h.CPUConstrained != (q*1000 < ceiling) {
			return false
		}
	}
	if t.Limits.MemoryMiB == 0 {
		return h.MemoryBytes == nil && !h.MemoryConstrained
	}
	maxBytes := int64(t.Limits.MemoryMiB) << 20
	return h.MemoryBytes != nil && *h.MemoryBytes >= 0 && *h.MemoryBytes <= maxBytes && h.MemoryConstrained == (*h.MemoryBytes < maxBytes)
}

type containerLimitCache struct {
	mu      sync.Mutex
	samples containerLifecycleTargets
}

func (c *containerLimitCache) attach(targets containerLifecycleTargets) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, t := range targets {
		sample, ok := c.samples[key]
		if ok && t.matchesConfig(sample) && time.Since(sample.Observation.ObservedAt) < time.Minute {
			targets[key] = sample
		}
	}
}

func (c *containerLimitCache) collect(ctx context.Context, cfg collectorConfig) error {
	targets, paths, err := containerLifecycleCatalog(cfg)
	if err != nil {
		return err
	}
	c.mu.Lock()
	if c.samples == nil {
		c.samples = make(containerLifecycleTargets)
	}
	for key, sample := range c.samples {
		if !sample.matchesConfig(targets[key]) {
			delete(c.samples, key)
		}
	}
	c.mu.Unlock()
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	var failures error
	for key, t := range targets {
		if !t.observable() {
			continue
		}
		select {
		case <-ctx.Done():
			wg.Wait()
			return errors.Join(failures, ctx.Err())
		case slots <- struct{}{}:
		}
		wg.Go(func() {
			defer func() { <-slots }()
			probe, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			status, err := inspectContainerLifecycle(probe, paths[key], t.Generation)
			t.Observation = &containerLimitObservation{ObservedAt: time.Now().UTC(), State: lifecycleControlStatus(status.State), Hierarchy: status.HierarchyLimits}
			if err != nil || !t.validObservation() {
				t.Observation.State = "unavailable"
				t.Observation.Hierarchy = nil
				err = errors.Join(ErrConflict, err)
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			c.samples[key] = t
			failures = errors.Join(failures, err)
		})
	}
	wg.Wait()
	return failures
}
