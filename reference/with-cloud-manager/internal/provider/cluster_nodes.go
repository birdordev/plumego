package provider

import (
	"context"
	"regexp"
	"slices"
	"strings"
)

const MaxClusterNodes = 2000

type ClusterNode struct {
	UID           string        `json:"uid"`
	Name          string        `json:"name"`
	Ready         string        `json:"ready"`
	Unschedulable bool          `json:"unschedulable"`
	Kubelet       string        `json:"kubelet_version,omitempty"`
	Capacity      NodeResources `json:"capacity,omitzero"`
	Allocatable   NodeResources `json:"allocatable,omitzero"`
}

type NodeResources struct {
	CPU     string `json:"cpu,omitempty"`
	Memory  string `json:"memory,omitempty"`
	Pods    string `json:"pods,omitempty"`
	Storage string `json:"ephemeral_storage,omitempty"`
}

type ClusterNodeReader interface {
	ReadClusterNodes(ctx context.Context, scope Scope, clusterID string) ([]ClusterNode, error)
}

var nodeQuantity = regexp.MustCompile(`^(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+|[KMGTPE]i|[numkMGTPE])?$`)

func NormalizeClusterNodes(nodes []ClusterNode) error {
	invalid := &Failure{Kind: InvalidResponse}
	if nodes == nil || len(nodes) > MaxClusterNodes {
		return invalid
	}
	seen := make(map[string]struct{}, len(nodes))
	for _, node := range nodes {
		if _, duplicate := seen[node.UID]; duplicate || !node.Valid() {
			return invalid
		}
		seen[node.UID] = struct{}{}
	}
	slices.SortFunc(nodes, func(a, b ClusterNode) int { return strings.Compare(a.Name, b.Name) })
	for index := 1; index < len(nodes); index++ {
		if nodes[index-1].Name == nodes[index].Name {
			return invalid
		}
	}
	return nil
}

func (n ClusterNode) Valid() bool {
	return ValidWorkloadUID(n.UID) && ValidWorkloadName(n.Name) &&
		(n.Ready == "True" || n.Ready == "False" || n.Ready == "Unknown") &&
		(n.Kubelet == "" || ValidKubernetesGitVersion(n.Kubelet)) && n.Capacity.valid() && n.Allocatable.valid()
}

func (r NodeResources) valid() bool {
	for _, value := range [...]string{r.CPU, r.Memory, r.Pods, r.Storage} {
		if value != "" && (len(value) > 64 || !nodeQuantity.MatchString(value)) {
			return false
		}
	}
	return true
}
