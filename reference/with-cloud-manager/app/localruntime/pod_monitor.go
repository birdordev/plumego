package localruntime

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/podmonitor"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

type podFeed struct {
	collectEvents, collectLogs bool
	collectMetrics             bool
	path, namespace            string
	endpoint                   *url.URL
	cluster                    string
	generation                 int64
	version                    string
	sourceBinding              [32]byte
	lastHeartbeat              time.Time
}

func (a agent) podFeeds() ([]*podFeed, error) {
	var feeds []*podFeed
	seen := map[podmonitor.Key]bool{}
	for _, path := range a.config.KubernetesProfiles {
		source, err := loadKubernetesSource(path)
		if err != nil {
			return nil, err
		}
		if !source.PodMonitor {
			continue
		}
		for _, namespace := range source.Namespaces {
			key := podmonitor.Key{Cluster: source.IdentityUID, Namespace: namespace}
			if !key.Valid() || seen[key] || len(feeds) >= 32 {
				return nil, errConfig
			}
			seen[key] = true
			base := a.target.JoinPath("..", "..", "pod-monitor", "clusters", source.IdentityUID, "namespaces", namespace)
			feeds = append(feeds, &podFeed{path: path, namespace: namespace, cluster: source.IdentityUID, endpoint: base, collectMetrics: source.PodMetrics, collectEvents: source.PodEvents, collectLogs: source.PodLogs})
		}
	}
	return feeds, nil
}

func (a agent) pollPods(ctx context.Context, feed *podFeed) error {
	ctx, cancel := context.WithTimeout(ctx, 70*time.Second)
	defer cancel()
	source, err := loadKubernetesSource(feed.path)
	if err != nil || !source.PodMonitor || source.IdentityUID != feed.cluster || !slices.Contains(source.Namespaces, feed.namespace) {
		return errConfig
	}
	client, err := kubernetes.NewClient(source.Config)
	if err != nil {
		return errObservation
	}
	defer client.CloseIdleConnections()
	binding := client.ObservationBinding()
	if feed.version == "" || feed.sourceBinding != binding {
		if err := a.publishPodBaseline(ctx, client, feed); err != nil {
			return err
		}
		feed.sourceBinding = binding
		return nil
	}
	changes, err := client.WatchPodBatch(ctx, feed.namespace, feed.version)
	if provider.IsFailure(err, provider.ExpiredCursor) {
		feed.version = ""
		return nil
	}
	if err != nil {
		return errObservation
	}
	if len(changes) == 0 && time.Since(feed.lastHeartbeat) < time.Minute {
		return nil
	}
	if len(changes) == 0 {
		return a.publishPodDelta(ctx, feed, nil)
	}
	for start := 0; start < len(changes); start += 8 {
		if err := a.publishPodDelta(ctx, feed, changes[start:min(start+8, len(changes))]); err != nil {
			// 对账失败时保留中央可见版本，下轮以完整清单恢复。
			feed.version = ""
			return err
		}
	}
	return nil
}

func (a agent) publishPodBaseline(ctx context.Context, client *kubernetes.Client, feed *podFeed) error {
	snapshot, err := client.ReadPodBaseline(ctx, feed.namespace)
	if err != nil {
		return errObservation
	}
	at := feed.endpoint.JoinPath("reports")
	var cursor podmonitor.Cursor
	if err := a.podRequest(ctx, http.MethodPost, at, map[string]string{"id": rand.Text()}, &cursor); err != nil {
		return err
	}
	if cursor.Generation <= 0 || cursor.NextPart != 0 {
		return errObservation
	}
	for part, start := 0, 0; ; part++ {
		end := min(start+podmonitor.BatchSize, len(snapshot.Items))
		batch := podmonitor.Batch{Generation: cursor.Generation, Part: part, Version: snapshot.Version, Complete: end == len(snapshot.Items)}
		for {
			batch.Pods = snapshot.Items[start:end]
			raw, err := json.Marshal(batch)
			if err != nil {
				return err
			}
			if len(raw) <= podmonitor.MaxBatchBytes {
				break
			}
			if end-start <= 1 {
				return errObservation
			}
			end = start + (end-start)/2
			batch.Complete = false
		}
		var ack podmonitor.Cursor
		if err := a.podRequest(ctx, http.MethodPut, at, batch, &ack); err != nil {
			return err
		}
		if ack.Generation != cursor.Generation || ack.NextPart != part+1 {
			return errObservation
		}
		if batch.Complete {
			break
		}
		start = end
	}
	feed.version, feed.generation, feed.lastHeartbeat = snapshot.Version, cursor.Generation, time.Now()
	return nil
}

func (a agent) publishPodDelta(ctx context.Context, feed *podFeed, changes []kubernetes.PodChange) error {
	last := map[string]kubernetes.PodChange{}
	version := feed.version
	for _, change := range changes {
		last[change.Pod.UID] = change
		version = change.Version
	}
	delta := podmonitor.Delta{Generation: feed.generation, Previous: feed.version, Version: version}
	for _, uid := range slices.Sorted(maps.Keys(last)) {
		change := last[uid]
		if change.Deleted {
			delta.Removed = append(delta.Removed, uid)
		} else {
			delta.Pods = append(delta.Pods, change.Pod)
		}
	}
	var ack podmonitor.Cursor
	if err := a.podRequest(ctx, http.MethodPut, feed.endpoint.JoinPath("delta"), delta, &ack); err != nil {
		return err
	}
	if ack.Generation != feed.generation {
		return errObservation
	}
	feed.version, feed.lastHeartbeat = version, time.Now()
	return nil
}

func (a agent) podRequest(ctx context.Context, method string, target *url.URL, body, out any) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	limit := projecthttp.Request{Target: target, Method: method, Status: http.StatusOK, Body: raw}
	var response bytes.Buffer
	if err := projecthttp.Run(ctx, limit, token, nil, &response, a.transport); err != nil {
		var status *projecthttp.StatusError
		if errors.As(err, &status) || ctx.Err() != nil {
			return err
		}
		response.Reset()
		if err := projecthttp.Run(ctx, limit, token, nil, &response, a.transport); err != nil {
			return err
		}
	}
	if json.Unmarshal(response.Bytes(), out) != nil {
		return errObservation
	}
	return nil
}
