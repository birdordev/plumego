package kubernetes

import (
	"context"
	"slices"
	"time"

	"with-cloud-manager/internal/provider"
)

type PodMetric struct {
	Name, Container string
	Time            time.Time
	Window          time.Duration
	CPU, Memory     int64
}

func (c *Client) ReadPodMetrics(ctx context.Context, namespace string) ([]PodMetric, error) {
	if !slices.Contains(c.config.Namespaces, namespace) {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	if err := c.checkIdentity(ctx); err != nil {
		return nil, err
	}
	var response struct {
		typeMeta
		Metadata listMetadata
		Items    []struct {
			Metadata   objectMeta
			Timestamp  time.Time
			Window     string
			Containers []struct {
				Name  string
				Usage map[string]string
			}
		}
	}
	version := "metrics.k8s.io/v1"
	suffix := "/namespaces/" + namespace + "/pods"
	err := c.get(ctx, "/apis/"+version+suffix, nil, 12<<20, nil, &response)
	if provider.IsFailure(err, provider.Absent) {
		version = "metrics.k8s.io/v1beta1"
		err = c.get(ctx, "/apis/"+version+suffix, nil, 12<<20, nil, &response)
	}
	if err != nil {
		return nil, err
	}
	bad := &provider.Failure{Kind: provider.InvalidResponse}
	if response.Version != version || response.Kind != "PodMetricsList" || response.Items == nil || len(response.Items) > provider.MaxMonitoredPods ||
		response.Metadata.Continue != "" {
		return nil, bad
	}
	result := []PodMetric{}
	names := make(map[string]bool, len(response.Items))
	for _, pod := range response.Items {
		window, err := time.ParseDuration(pod.Window)
		if err != nil || window < time.Millisecond || window > 5*time.Minute || pod.Timestamp.IsZero() || pod.Metadata.Namespace != namespace ||
			!provider.ValidWorkloadName(pod.Metadata.Name) || names[pod.Metadata.Name] || len(pod.Containers) > 64 {
			return nil, bad
		}
		names[pod.Metadata.Name] = true
		seen := make(map[string]bool, len(pod.Containers))
		for _, item := range pod.Containers {
			cpu, validCPU := provider.KubernetesQuantityInt(item.Usage["cpu"], 1000)
			mem, validMem := provider.KubernetesQuantityInt(item.Usage["memory"], 1)
			if !validCPU || !validMem || cpu > 100000000 || mem >= 1<<53 || !provider.ValidWorkloadNamespace(item.Name) || seen[item.Name] {
				return nil, bad
			}
			seen[item.Name] = true
			result = append(result, PodMetric{Name: pod.Metadata.Name, Container: item.Name, Time: pod.Timestamp, Window: window, CPU: cpu, Memory: mem})
			if len(result) > 50000 {
				return nil, bad
			}
		}
	}
	if err := c.checkIdentity(ctx); err != nil {
		return nil, err
	}
	return result, nil
}
