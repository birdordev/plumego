package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"time"

	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

type kubernetesSource struct {
	PodEvents   bool   `json:"pod_events,omitempty"`
	PodLogs     bool   `json:"pod_logs,omitempty"`
	PodMetrics  bool   `json:"pod_metrics,omitempty"`
	PodMonitor  bool   `json:"pod_monitor,omitempty"`
	NodeMetrics bool   `json:"node_metrics,omitempty"`
	Site        string `json:"site"`
	kubernetes.Config
}

func loadKubernetesSource(path string) (kubernetesSource, error) {
	raw, err := privateFile(path, 40<<10)
	if err != nil {
		return kubernetesSource{}, err
	}
	var source kubernetesSource
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var extra json.RawMessage
	if dec.Decode(&source) != nil || dec.Decode(&extra) != io.EOF || !validLabel.MatchString(source.Site) ||
		source.Token != "" || !cleanAbsolute(source.TokenFile) || source.ServiceAccount == nil ||
		len(source.EndpointNetworks) == 0 {
		return kubernetesSource{}, errConfig
	}
	return source, nil
}

func collectKubernetes(ctx context.Context, source kubernetesSource) ([]Resource, error) {
	site, err := kubernetes.NewSite(source.Config, source.Site, "")
	if err != nil {
		return nil, errObservation
	}
	defer site.CloseIdleConnections()
	scope := provider.Scope{Provider: provider.KubernetesSite, RemoteIdentity: site.Identity(), Region: source.Site, Kind: provider.KubernetesCluster}
	cluster, err := site.Discover(ctx, scope, "")
	if err != nil || len(cluster.Objects) != 1 || cluster.Objects[0].Cluster == nil {
		return nil, errObservation
	}
	nodes, err := site.ReadClusterNodes(ctx, scope, source.IdentityUID)
	if err != nil {
		return nil, errObservation
	}
	workloads, err := site.ReadWorkloads(ctx)
	if err != nil || 1+len(source.Namespaces)+len(nodes)+len(workloads) > MaxResources {
		return nil, errObservation
	}
	parent := "kube:" + digest([]byte(source.IdentityUID))
	items := []Resource{{ID: parent, Kind: "kubernetes-cluster", Name: source.Site, State: "running",
		Runtime: cluster.Objects[0].Cluster.Version}}
	namespaces := make(map[string]string, len(source.Namespaces))
	for _, name := range source.Namespaces {
		id := parent + ":ns:" + name
		namespaces[name] = id
		items = append(items, Resource{ID: id, Parent: parent, Kind: "kubernetes-namespace", Name: name, State: "unknown"})
	}
	measurements := make(map[string]*Utilization)
	if source.NodeMetrics {
		sampling, cancel := context.WithTimeout(ctx, 3*time.Second)
		samples, err := site.ReadNodeMetrics(sampling)
		cancel()
		if err == nil {
			for _, sample := range samples {
				u := &Utilization{Source: "kubernetes-metrics", MeasuredAt: sample.MeasuredAt, WindowMS: sample.Window.Milliseconds(),
					CPUMilli: sample.CPUMilli, MemoryBytes: sample.MemoryBytes}
				if u.ValidFor("kubernetes-node") {
					measurements[sample.Name] = u
				}
			}
		}
	}
	for _, node := range nodes {
		state := "unknown"
		switch node.Ready {
		case "True":
			state = "running"
		case "False":
			state = "degraded"
		}
		items = append(items, Resource{ID: parent + ":node:" + digest([]byte(node.UID)), Parent: parent,
			Kind: "kubernetes-node", Name: node.Name, State: state, Runtime: node.Kubelet, Utilization: measurements[node.Name],
			CPUMilli:    provider.KubernetesQuantityUnits(node.Allocatable.CPU, 1000),
			MemoryBytes: provider.KubernetesQuantityUnits(node.Allocatable.Memory, 1),
			DiskBytes:   provider.KubernetesQuantityUnits(node.Allocatable.Storage, 1)})
	}
	for _, workload := range workloads {
		parentNS, found := namespaces[workload.Namespace]
		if !found {
			return nil, errObservation
		}
		items = append(items, Resource{ID: parent + ":workload:" + digest([]byte(workload.UID)), Parent: parentNS,
			Kind: "kubernetes-workload", Name: workload.Name, State: workloadState(workload), Runtime: workload.Kind})
	}
	return items, nil
}

func workloadState(item provider.ClusterWorkload) string {
	switch {
	case item.RolloutState == provider.WorkloadRolloutDeadlineExceeded:
		return "degraded"
	case item.Suspended != nil && *item.Suspended:
		return "stopped"
	case item.Desired != nil && *item.Desired == 0:
		return "stopped"
	case item.Ready != nil && item.Desired != nil && *item.Ready < *item.Desired:
		return "degraded"
	case item.Ready != nil && *item.Ready > 0 || item.Succeeded != nil && *item.Succeeded > 0:
		return "running"
	default:
		return "unknown"
	}
}
