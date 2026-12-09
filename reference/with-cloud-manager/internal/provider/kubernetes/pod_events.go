package kubernetes

import (
	"context"
	"net/url"
	"slices"
	"time"

	"with-cloud-manager/internal/provider"
)

type monitorEvent struct {
	typeMeta
	Metadata struct {
		objectMeta
		Created time.Time `json:"creationTimestamp"`
	}
	Involved      struct{ UID, Name, Kind, Namespace string } `json:"involvedObject"`
	Type, Reason  string
	Count         int32
	EventTime     time.Time
	LastTimestamp time.Time
	Series        *struct {
		Count            int32
		LastObservedTime time.Time
	}
}

func (c *Client) ReadPodEvents(ctx context.Context, namespace string) ([]provider.PodEvent, error) {
	if !slices.Contains(c.config.Namespaces, namespace) {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	if err := c.checkIdentity(ctx); err != nil {
		return nil, err
	}
	raw, err := readSiteCollection[monitorEvent](ctx, c, newObservationBudget(), "/api/v1/namespaces/"+namespace+"/events", "v1", "EventList",
		url.Values{"fieldSelector": {"involvedObject.kind=Pod"}}, 1200)
	if err != nil {
		return nil, err
	}
	result := []provider.PodEvent{}
	seen := map[string]bool{}
	for _, event := range raw {
		if event.Metadata.Namespace != namespace || event.Involved.Namespace != namespace || event.Involved.Kind != "Pod" || seen[event.Metadata.UID] {
			return nil, &provider.Failure{Kind: provider.InvalidResponse}
		}
		seen[event.Metadata.UID] = true
		at := event.EventTime
		for _, candidate := range []time.Time{event.LastTimestamp, event.Metadata.Created} {
			if candidate.After(at) {
				at = candidate
			}
		}
		count := max(event.Count, 1)
		if event.Series != nil {
			count = max(count, event.Series.Count)
			if event.Series.LastObservedTime.After(at) {
				at = event.Series.LastObservedTime
			}
		}
		item := provider.PodEvent{UID: event.Metadata.UID, PodUID: event.Involved.UID, PodName: event.Involved.Name,
			Reason: event.Reason, Type: event.Type, Count: count, At: at}
		if item.Valid() {
			result = append(result, item)
		}
	}
	if err := c.checkIdentity(ctx); err != nil {
		return nil, err
	}
	return result, nil
}
