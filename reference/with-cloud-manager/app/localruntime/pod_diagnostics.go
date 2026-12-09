package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/podmonitor"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

func (a agent) pollPodEvents(ctx context.Context, feed *podFeed) error {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	source, err := loadKubernetesSource(feed.path)
	if err != nil || !source.PodMonitor || !source.PodEvents || source.IdentityUID != feed.cluster {
		return errConfig
	}
	client, err := kubernetes.NewClient(source.Config)
	if err != nil {
		return errObservation
	}
	defer client.CloseIdleConnections()
	events, err := client.ReadPodEvents(ctx, feed.namespace)
	if err != nil {
		return errObservation
	}
	now := time.Now()
	for start := 0; start < len(events); start += podmonitor.EventBatchSize {
		keep := []provider.PodEvent{}
		for _, event := range events[start:min(start+podmonitor.EventBatchSize, len(events))] {
			if event.At.After(now.Add(-7*24*time.Hour)) && event.At.Before(now.Add(time.Minute)) {
				keep = append(keep, event)
			}
		}
		if len(keep) > 0 {
			var ack map[string]int
			if err := a.podRequest(ctx, http.MethodPut, feed.endpoint.JoinPath("events"), podmonitor.EventPage{Items: keep}, &ack); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a agent) pollPodLogs(ctx context.Context, feed *podFeed) error {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	source, err := loadKubernetesSource(feed.path)
	if err != nil || !source.PodMonitor || !source.PodLogs || source.IdentityUID != feed.cluster {
		return errConfig
	}
	token, err := a.token()
	if err != nil {
		return err
	}
	var data bytes.Buffer
	err = projecthttp.Run(ctx, projecthttp.Request{Target: feed.endpoint.JoinPath("logs", "claim"), Method: http.MethodPost, Status: http.StatusOK},
		token, nil, &data, a.transport)
	if err != nil {
		return err
	}
	var queue podmonitor.LogQueue
	if json.Unmarshal(data.Bytes(), &queue) != nil {
		return errObservation
	}
	if queue.Work == nil {
		return nil
	}
	job := queue.Work
	if !provider.ValidWorkloadUID(job.ID) || job.Status != "claimed" || !time.Now().Before(job.ExpiresAt) {
		return errObservation
	}
	receipt := podmonitor.LogReceipt{Status: "unavailable"}
	client, err := kubernetes.NewClient(source.Config)
	if err == nil {
		defer client.CloseIdleConnections()
		reading, cancel := context.WithTimeout(ctx, 12*time.Second)
		lines, err := client.ReadPodLog(reading, feed.namespace, job.PodName, job.UID, job.Container, job.Previous, job.Lines)
		cancel()
		if err == nil {
			receipt.Status, receipt.Lines = "ready", lines
		}
	}
	var ack map[string]string
	return a.podRequest(ctx, http.MethodPut, feed.endpoint.JoinPath("logs", "results", job.ID), receipt, &ack)
}
