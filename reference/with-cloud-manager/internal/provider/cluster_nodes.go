package provider

import (
	"context"
	"regexp"
	"slices"
	"strings"
)

const MaxClusterNodes = 2000

type ClusterNode struct {
	UID           string         `json:"uid"`
	Name          string         `json:"name"`
	Ready         string         `json:"ready"`
	Unschedulable bool           `json:"unschedulable"`
	Kubelet       string         `json:"kubelet_version,omitempty"`
	Capacity      NodeResources  `json:"capacity,omitzero"`
	Allocatable   NodeResources  `json:"allocatable,omitzero"`
	Conditions    NodeConditions `json:"conditions,omitzero"`
}

type NodeConditions struct {
	MemoryPressure     string `json:"memory_pressure,omitempty"`
	DiskPressure       string `json:"disk_pressure,omitempty"`
	PIDPressure        string `json:"pid_pressure,omitempty"`
	NetworkUnavailable string `json:"network_unavailable,omitempty"`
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
		validNodeCondition(n.Ready) && (n.Kubelet == "" || ValidKubernetesGitVersion(n.Kubelet)) &&
		n.Capacity.valid() && n.Allocatable.valid() && n.Conditions.valid()
}

func validNodeCondition(value string) bool {
	return value == "True" || value == "False" || value == "Unknown"
}

func (c NodeConditions) valid() bool {
	for _, value := range [...]string{c.MemoryPressure, c.DiskPressure, c.PIDPressure, c.NetworkUnavailable} {
		if value != "" && !validNodeCondition(value) {
			return false
		}
	}
	return true
}

func (r NodeResources) valid() bool {
	for _, value := range [...]string{r.CPU, r.Memory, r.Pods, r.Storage} {
		if value != "" && (len(value) > 64 || !nodeQuantity.MatchString(value)) {
			return false
		}
	}
	return true
}
