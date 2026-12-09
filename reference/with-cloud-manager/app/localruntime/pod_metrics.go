package localruntime

import (
	"context"
	"net/http"
	"time"

	"with-cloud-manager/app/podmonitor"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

func (a agent) pollPodUsage(ctx context.Context, feed *podFeed) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	source, err := loadKubernetesSource(feed.path)
	if err != nil || !source.PodMonitor || !source.PodMetrics || source.IdentityUID != feed.cluster {
		return errConfig
	}
	client, err := kubernetes.NewClient(source.Config)
	if err != nil {
		return errObservation
	}
	defer client.CloseIdleConnections()
	samples, err := client.ReadPodMetrics(ctx, feed.namespace)
	if provider.IsFailure(err, provider.Absent) {
		return nil
	}
	if err != nil {
		return errObservation
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	at := feed.endpoint.JoinPath("usage")
	for start := 0; ; start += podmonitor.MetricBatchSize {
		end := min(start+podmonitor.MetricBatchSize, len(samples))
		batch := podmonitor.MetricsReport{At: now, Complete: end == len(samples), Samples: make([]podmonitor.Metric, 0, end-start)}
		for _, sample := range samples[start:end] {
			if sample.Time.Before(now.Add(-3*time.Minute)) || sample.Time.After(now.Add(30*time.Second)) {
				continue
			}
			batch.Samples = append(batch.Samples, podmonitor.Metric{Name: sample.Name, Container: sample.Container, Sampled: sample.Time,
				WindowMS: sample.Window.Milliseconds(), CPU: sample.CPU, Memory: sample.Memory})
		}
		if len(batch.Samples) > 0 || batch.Complete {
			var ack map[string]int
			if err := a.podRequest(ctx, http.MethodPut, at, batch, &ack); err != nil {
				return err
			}
		}
		if batch.Complete {
			return nil
		}
	}
}
