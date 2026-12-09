package kubernetes

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"slices"
	"strconv"
	"time"

	"with-cloud-manager/internal/provider"
)

const monitorPodWatchLimit = 32

type podMonitorObject struct {
	typeMeta
	Metadata struct {
		objectMeta
		Annotations map[string]string
		Created     time.Time  `json:"creationTimestamp"`
		Deleted     *time.Time `json:"deletionTimestamp"`
		Owners      []struct {
			UID, Kind, Name string
			Controller      *bool `json:"controller"`
		} `json:"ownerReferences"`
	} `json:"metadata"`
	Spec struct {
		NodeName   string                `json:"nodeName"`
		Containers []podMonitorContainer `json:"containers"`
		Init       []podMonitorContainer `json:"initContainers"`
	} `json:"spec"`
	Status struct {
		Phase, Reason string
		Conditions    []struct{ Type, Status string }
		Containers    []podMonitorStatus `json:"containerStatuses"`
		Init          []podMonitorStatus `json:"initContainerStatuses"`
	} `json:"status"`
}

type podMonitorContainer struct {
	Name      string
	Resources struct{ Requests, Limits map[string]string }
}

type podMonitorStatus struct {
	Name     string
	Ready    bool
	Restarts int32 `json:"restartCount"`
	State    struct {
		Waiting    *struct{ Reason string }
		Running    *struct{}
		Terminated *struct{ Reason string }
	}
	LastState struct{ Terminated *struct{ Reason string } }
}

func (obj podMonitorObject) project(namespace string) (provider.MonitoredPod, error) {
	bad := &provider.Failure{Kind: provider.InvalidResponse}
	meta := obj.Metadata
	if !validSiteCollectionObject(obj.typeMeta, meta.objectMeta, namespace, "v1", "Pod") {
		return provider.MonitoredPod{}, bad
	}
	pod := provider.MonitoredPod{UID: meta.UID, Name: meta.Name, Node: obj.Spec.NodeName, CreatedAt: meta.Created,
		Deleting: meta.Deleted != nil, Phase: obj.Status.Phase, Reason: obj.Status.Reason,
		Containers: make([]provider.MonitoredContainer, 0, len(obj.Spec.Init)+len(obj.Spec.Containers))}
	if operation := meta.Annotations[releaseOperationAnnotation]; provider.ValidWorkloadUID(operation) {
		pod.ReleaseOperation = operation
	}

	if pod.Phase == "" {
		pod.Phase = "Pending"
	}
	for _, condition := range obj.Status.Conditions {
		if condition.Type == "Ready" {
			pod.Ready = condition.Status == "True"
			break
		}
	}
	for _, owner := range meta.Owners {
		if owner.Controller != nil && *owner.Controller {
			if pod.Owner != nil {
				return provider.MonitoredPod{}, bad
			}
			pod.Owner = &provider.PodOwner{UID: owner.UID, Kind: owner.Kind, Name: owner.Name}
		}
	}
	for _, group := range []struct {
		init       bool
		containers []podMonitorContainer
		statuses   []podMonitorStatus
	}{
		{true, obj.Spec.Init, obj.Status.Init}, {false, obj.Spec.Containers, obj.Status.Containers},
	} {
		statuses := make(map[string]podMonitorStatus, len(group.statuses))
		for _, status := range group.statuses {
			statuses[status.Name] = status
		}
		for _, container := range group.containers {
			status := statuses[container.Name]
			row := provider.MonitoredContainer{Name: container.Name, Init: group.init, Ready: status.Ready, RestartCount: status.Restarts, State: "unknown",
				CPURequest: podQuantity(container.Resources.Requests["cpu"], 1000), CPULimit: podQuantity(container.Resources.Limits["cpu"], 1000),
				MemoryRequest: podQuantity(container.Resources.Requests["memory"], 1), MemoryLimit: podQuantity(container.Resources.Limits["memory"], 1)}
			switch {
			case status.State.Waiting != nil:
				row.State, row.Reason = "waiting", status.State.Waiting.Reason
			case status.State.Running != nil:
				row.State = "running"
			case status.State.Terminated != nil:
				row.State, row.Reason = "terminated", status.State.Terminated.Reason
			}
			if status.LastState.Terminated != nil {
				row.LastExit = status.LastState.Terminated.Reason
			}
			pod.Containers = append(pod.Containers, row)
		}
	}
	if !pod.Valid() {
		return provider.MonitoredPod{}, bad
	}
	return pod, nil
}

func podQuantity(value string, scale int64) *int64 {
	units, ok := provider.KubernetesQuantityInt(value, scale)
	if !ok {
		return nil
	}
	return &units
}

type PodBaseline struct {
	Version string
	Items   []provider.MonitoredPod
}

func (c *Client) ReadPodBaseline(ctx context.Context, namespace string) (PodBaseline, error) {
	if !slices.Contains(c.config.Namespaces, namespace) {
		return PodBaseline{}, &provider.Failure{Kind: provider.Unauthorized}
	}
	if err := c.checkIdentity(ctx); err != nil {
		return PodBaseline{}, err
	}
	params := url.Values{"limit": {strconv.Itoa(pageSize)}}
	seenCursor := map[string]bool{}
	seenUID := map[string]bool{}
	budget := newObservationBudget()
	result := PodBaseline{Items: []provider.MonitoredPod{}}
	bad := &provider.Failure{Kind: provider.InvalidResponse}
	for range provider.MaxMonitoredPods/pageSize + 1 {
		var page struct {
			typeMeta
			Metadata listMetadata
			Items    []podMonitorObject
		}
		err := c.get(ctx, "/api/v1/namespaces/"+namespace+"/pods", params, maxPageBytes, budget, &page)
		if err != nil {
			return PodBaseline{}, err
		}
		version := page.Metadata.ResourceVersion
		if page.Version != "v1" || page.Kind != "PodList" || !validResourceVersion(version) || result.Version != "" && result.Version != version ||
			page.Items == nil || len(page.Items) > pageSize || len(result.Items)+len(page.Items) > provider.MaxMonitoredPods {
			return PodBaseline{}, bad
		}
		result.Version = version
		for _, raw := range page.Items {
			pod, err := raw.project(namespace)
			if err != nil || seenUID[pod.UID] {
				return PodBaseline{}, bad
			}
			seenUID[pod.UID] = true
			result.Items = append(result.Items, pod)
		}
		if page.Metadata.Continue == "" {
			if err := c.checkIdentity(ctx); err != nil {
				return PodBaseline{}, err
			}
			return result, nil
		}
		if seenCursor[page.Metadata.Continue] || !validOpaque(page.Metadata.Continue, maxCursorSize) {
			return PodBaseline{}, bad
		}
		seenCursor[page.Metadata.Continue] = true
		params.Set("continue", page.Metadata.Continue)
	}
	return PodBaseline{}, bad
}

type PodChange struct {
	Version string
	Pod     provider.MonitoredPod
	Deleted bool
}

func (c *Client) WatchPodBatch(ctx context.Context, namespace, version string) ([]PodChange, error) {
	if !slices.Contains(c.config.Namespaces, namespace) || !validResourceVersion(version) {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	if err := c.checkIdentity(ctx); err != nil {
		return nil, err
	}
	params := url.Values{"watch": {"true"}, "resourceVersion": {version}, "timeoutSeconds": {"8"}}
	resp, err := c.openJSON(ctx, "/api/v1/namespaces/"+namespace+"/pods", params)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	reader := &io.LimitedReader{R: resp.Body, N: 16 << 20}
	dec := json.NewDecoder(reader)
	var result []PodChange
	for range monitorPodWatchLimit {
		var event struct {
			Type   string
			Object json.RawMessage
		}
		err := dec.Decode(&event)
		if err == io.EOF && reader.N > 0 {
			break
		}
		if err != nil || reader.N == 0 {
			return nil, &provider.Failure{Kind: provider.InvalidResponse}
		}
		if event.Type == "ERROR" {
			return nil, watchStatusError(event.Object)
		}
		switch event.Type {
		case "ADDED", "MODIFIED", "DELETED":
		default:
			return nil, &provider.Failure{Kind: provider.InvalidResponse}
		}
		var raw podMonitorObject
		if json.Unmarshal(event.Object, &raw) != nil {
			return nil, &provider.Failure{Kind: provider.InvalidResponse}
		}
		pod, err := raw.project(namespace)
		if err != nil {
			return nil, err
		}
		result = append(result, PodChange{Version: raw.Metadata.ResourceVersion, Pod: pod, Deleted: event.Type == "DELETED"})
	}
	if err := c.checkIdentity(ctx); err != nil {
		return nil, err
	}
	return result, nil
}
