package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"time"

	"with-cloud-manager/internal/provider"
)

type ResourceAmount struct {
	CPUMilli       int64 `json:"cpu_milli"`
	MemoryBytes    int64 `json:"memory_bytes"`
	EphemeralBytes int64 `json:"ephemeral_bytes"`
}

func (r ResourceAmount) add(b ResourceAmount) ResourceAmount {
	return ResourceAmount{sumAmount(r.CPUMilli, b.CPUMilli), sumAmount(r.MemoryBytes, b.MemoryBytes),
		sumAmount(r.EphemeralBytes, b.EphemeralBytes)}
}

func sumAmount(a, b int64) int64 {
	if math.MaxInt64-a < b {
		return math.MaxInt64
	}
	return a + b
}

func (r ResourceAmount) max(b ResourceAmount) ResourceAmount {
	return ResourceAmount{max(r.CPUMilli, b.CPUMilli), max(r.MemoryBytes, b.MemoryBytes), max(r.EphemeralBytes, b.EphemeralBytes)}
}

func (r ResourceAmount) lessEqual(b ResourceAmount) bool {
	return r.CPUMilli <= b.CPUMilli && r.MemoryBytes <= b.MemoryBytes && r.EphemeralBytes <= b.EphemeralBytes
}

func (r ResourceAmount) remaining(used ResourceAmount) ResourceAmount {
	return ResourceAmount{max(0, r.CPUMilli-used.CPUMilli), max(0, r.MemoryBytes-used.MemoryBytes), max(0, r.EphemeralBytes-used.EphemeralBytes)}
}

func amounts(q map[string]string) ResourceAmount {
	return ResourceAmount{provider.KubernetesQuantityUnits(q["cpu"], 1000), provider.KubernetesQuantityUnits(q["memory"], 1),
		provider.KubernetesQuantityUnits(q["ephemeral-storage"], 1)}
}

type CapacityReport struct {
	PlanSHA            string         `json:"plan_sha256"`
	ClusterUID         string         `json:"cluster_uid,omitempty"`
	ObservedAt         time.Time      `json:"observed_at"`
	PodResourceVersion string         `json:"pod_resource_version,omitempty"`
	Unscheduled        int            `json:"unscheduled_pods"`
	OtherNodes         int            `json:"other_nodes"`
	Nodes              []NodeCapacity `json:"nodes"`
	AgentLoss          []AgentLoss    `json:"agent_loss"`
}

type NodeCapacity struct {
	Name                         string         `json:"name"`
	Role                         string         `json:"role"`
	AvailableForScheduling       bool           `json:"available_for_scheduling"`
	Capacity                     ResourceAmount `json:"capacity"`
	Allocatable                  ResourceAmount `json:"allocatable"`
	Requests                     ResourceAmount `json:"requests"`
	Limits                       ResourceAmount `json:"limits_sum"`
	Pods                         int            `json:"pods"`
	PodsWithPlacementConstraints int            `json:"pods_with_placement_constraints"`
	MovableRequests              ResourceAmount `json:"-"`
}

type AgentLoss struct {
	Node               string         `json:"node"`
	Remaining          ResourceAmount `json:"remaining_on_other_agents"`
	Displaced          ResourceAmount `json:"displaced_requests"`
	AggregateFits      bool           `json:"aggregate_fits"`
	ConstraintsToCheck int            `json:"constraints_to_check"`
}

type capacityResources struct {
	Requests map[string]string
	Limits   map[string]string
}

type capacityContainer struct {
	Resources     capacityResources
	RestartPolicy string
}

type capacityPod struct {
	Metadata struct {
		Annotations     map[string]string
		OwnerReferences []struct {
			APIVersion string
			Kind       string
			Controller bool
		}
	}
	Spec struct {
		NodeName                  string
		NodeSelector              map[string]string
		Affinity                  *json.RawMessage
		TopologySpreadConstraints []json.RawMessage
		Volumes                   []struct {
			PersistentVolumeClaim *json.RawMessage
			HostPath              *json.RawMessage
			EmptyDir              *json.RawMessage
		}
		Resources      *capacityResources
		Containers     []capacityContainer
		InitContainers []capacityContainer
		Overhead       map[string]string
	}
	Status struct{ Phase string }
}

func (p capacityPod) compute(limits bool) ResourceAmount {
	value := func(resources capacityResources) ResourceAmount {
		if limits {
			return amounts(resources.Limits)
		}
		return amounts(resources.Requests)
	}
	var app, sidecars, init ResourceAmount
	for _, container := range p.Spec.Containers {
		app = app.add(value(container.Resources))
	}
	for _, container := range p.Spec.InitContainers {
		resources := value(container.Resources)
		if container.RestartPolicy == "Always" {
			sidecars = sidecars.add(resources)
			init = init.max(sidecars)
		} else {
			init = init.max(sidecars.add(resources))
		}
	}
	total := app.add(sidecars).max(init)
	if p.Spec.Resources != nil {
		podLevel := p.Spec.Resources.Requests
		if limits {
			podLevel = p.Spec.Resources.Limits
		}
		if cpu := podLevel["cpu"]; cpu != "" {
			total.CPUMilli = provider.KubernetesQuantityUnits(cpu, 1000)
		}
		if memory := podLevel["memory"]; memory != "" {
			total.MemoryBytes = provider.KubernetesQuantityUnits(memory, 1)
		}
	}
	return total.add(amounts(p.Spec.Overhead))
}

func (p capacityPod) boundedByPlacement() bool {
	if len(p.Spec.NodeSelector) != 0 || p.Spec.Affinity != nil || len(p.Spec.TopologySpreadConstraints) != 0 {
		return true
	}
	for _, volume := range p.Spec.Volumes {
		if volume.PersistentVolumeClaim != nil || volume.HostPath != nil || volume.EmptyDir != nil {
			return true
		}
	}
	return false
}

func (p capacityPod) displaced() bool {
	if p.Metadata.Annotations["kubernetes.io/config.mirror"] != "" {
		return false
	}
	for _, owner := range p.Metadata.OwnerReferences {
		if owner.Controller && owner.APIVersion == "apps/v1" && owner.Kind == "DaemonSet" {
			return false
		}
	}
	return true
}

func (s Station) Capacity(ctx context.Context) (CapacityReport, error) {
	out := CapacityReport{PlanSHA: s.Plan.digest(), ObservedAt: time.Now().UTC()}
	server := s.Plan.Nodes[0]
	nodes, err := s.clusterNodes(ctx, server, true)
	if err != nil {
		return out, err
	}
	out.ClusterUID, err = s.kubeUIDAt(ctx, server, "namespace", "", "kube-system")
	if err != nil {
		return out, err
	}
	out.Nodes = make([]NodeCapacity, 0, len(s.Plan.Nodes))
	counters := map[string]*NodeCapacity{}
	for _, planned := range s.Plan.Nodes {
		node, ok := nodes[planned.Name]
		if !ok || !node.matches(planned) {
			return out, fmt.Errorf("missing or mismatched node %s", planned.Name)
		}
		out.Nodes = append(out.Nodes, NodeCapacity{Name: planned.Name, Role: planned.Role,
			AvailableForScheduling: node.Ready() && !node.Spec.Unschedulable,
			Capacity:               amounts(node.Status.Capacity), Allocatable: amounts(node.Status.Allocatable)})
		counters[planned.Name] = &out.Nodes[len(out.Nodes)-1]
	}
	out.OtherNodes = len(nodes) - len(out.Nodes)
	err = s.readCapacityPods(ctx, server, &out.PodResourceVersion, func(p capacityPod) {
		if p.Status.Phase == "Succeeded" || p.Status.Phase == "Failed" {
			return
		}
		counter := counters[p.Spec.NodeName]
		if counter == nil {
			if p.Spec.NodeName == "" {
				out.Unscheduled++
			}
			return
		}
		requests := p.compute(false)
		counter.Requests = counter.Requests.add(requests)
		counter.Limits = counter.Limits.add(p.compute(true))
		counter.Pods++
		if p.displaced() {
			counter.MovableRequests = counter.MovableRequests.add(requests)
			if p.boundedByPlacement() {
				counter.PodsWithPlacementConstraints++
			}
		}
	})
	if err != nil {
		return out, err
	}
	uid, err := s.kubeUIDAt(ctx, server, "namespace", "", "kube-system")
	if err != nil || uid != out.ClusterUID {
		return out, errors.New("cluster identity changed during capacity check")
	}
	for _, n := range out.Nodes {
		if n.Role != "agent" {
			continue
		}
		var free ResourceAmount
		for _, candidate := range out.Nodes {
			if candidate.Name != n.Name && candidate.Role == "agent" && candidate.AvailableForScheduling {
				free = free.add(candidate.Allocatable.remaining(candidate.Requests))
			}
		}
		out.AgentLoss = append(out.AgentLoss, AgentLoss{Node: n.Name, Remaining: free, Displaced: n.MovableRequests,
			AggregateFits: n.MovableRequests.lessEqual(free), ConstraintsToCheck: n.PodsWithPlacementConstraints})
	}
	return out, nil
}

func (s Station) readCapacityPods(ctx context.Context, server Node, revision *string, consume func(capacityPod)) error {
	var next string
	for page := 0; page < 120; page++ {
		params := url.Values{"limit": {strconv.Itoa(50)}}
		if next != "" {
			params.Set("continue", next)
		}
		data, err := s.Kubernetes(ctx, server, nil, "get", "--raw=/api/v1/pods?"+params.Encode(), "--server="+s.Plan.Endpoint)
		var result struct {
			Metadata struct {
				Continue        string
				ResourceVersion string
			}
			Items []capacityPod
		}
		if err != nil || json.Unmarshal(data, &result) != nil || result.Metadata.ResourceVersion == "" ||
			(*revision != "" && *revision != result.Metadata.ResourceVersion) || result.Items == nil {
			return errors.New("cannot read consistent pod capacity snapshot")
		}
		*revision = result.Metadata.ResourceVersion
		for _, pod := range result.Items {
			consume(pod)
		}
		if result.Metadata.Continue == "" {
			return nil
		}
		if result.Metadata.Continue == next {
			break
		}
		next = result.Metadata.Continue
	}
	return errors.New("pod capacity pagination limit reached")
}
