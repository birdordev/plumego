package kubernetes

import (
	"context"
	"errors"
	"time"

	"with-cloud-manager/internal/provider"
)

type NodeMetric struct {
	Name        string
	MeasuredAt  time.Time
	Window      time.Duration
	CPUMilli    int64
	MemoryBytes int64
}

func (s *Site) ReadNodeMetrics(ctx context.Context) ([]NodeMetric, error) {
	if err := s.checkIdentity(ctx); err != nil {
		return nil, err
	}
	var response struct {
		typeMeta
		Metadata listMetadata `json:"metadata"`
		Items    []struct {
			Metadata  objectMeta        `json:"metadata"`
			Timestamp time.Time         `json:"timestamp"`
			Window    string            `json:"window"`
			Usage     map[string]string `json:"usage"`
		} `json:"items"`
	}
	version := "metrics.k8s.io/v1"
	err := s.get(ctx, "/apis/"+version+"/nodes", nil, 2<<20, nil, &response)
	var failure *provider.Failure
	if errors.As(err, &failure) && failure.Kind == provider.Absent {
		version = "metrics.k8s.io/v1beta1"
		err = s.get(ctx, "/apis/"+version+"/nodes", nil, 2<<20, nil, &response)
	}
	if err != nil {
		return nil, err
	}
	if response.Version != version || response.Kind != "NodeMetricsList" || response.Metadata.Continue != "" ||
		response.Items == nil || len(response.Items) > provider.MaxClusterNodes {
		return nil, &provider.Failure{Kind: provider.InvalidResponse}
	}
	metrics := make([]NodeMetric, 0, len(response.Items))
	seen := make(map[string]bool, len(response.Items))
	for _, sample := range response.Items {
		name := sample.Metadata.Name
		window, err := time.ParseDuration(sample.Window)
		cpu, cpuOK := provider.KubernetesQuantityInt(sample.Usage["cpu"], 1000)
		mem, memOK := provider.KubernetesQuantityInt(sample.Usage["memory"], 1)
		if err != nil || window < time.Millisecond || window > 5*time.Minute || sample.Timestamp.IsZero() ||
			!cpuOK || !memOK || !provider.ValidWorkloadName(name) || sample.Metadata.Namespace != "" || seen[name] {
			return nil, &provider.Failure{Kind: provider.InvalidResponse}
		}
		seen[name] = true
		metrics = append(metrics, NodeMetric{Name: name, MeasuredAt: sample.Timestamp.UTC(), Window: window, CPUMilli: cpu, MemoryBytes: mem})
	}
	if err := s.checkIdentity(ctx); err != nil {
		return nil, err
	}
	return metrics, nil
}
