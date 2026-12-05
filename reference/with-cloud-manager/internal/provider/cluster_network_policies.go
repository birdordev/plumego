package provider

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"
)

const (
	MaxClusterNetworkPolicies = 512
	MaxNetworkPolicyRules     = 128
	MaxNetworkPolicyEntries   = 128
	maxNetworkSnapshotRules   = 2048
	maxNetworkSnapshotEntries = 16384
)

const (
	NetworkSelectorAll      = "all"
	NetworkSelectorFiltered = "filtered"
	NetworkNamespaceLocal   = "local"
)

type ClusterNetworkPolicyReader interface {
	ReadClusterNetworkPolicies(context.Context, Scope, string) ([]ClusterNetworkPolicy, error)
}

type ClusterNetworkPolicy struct {
	UID         string                  `json:"uid"`
	Namespace   string                  `json:"namespace"`
	Name        string                  `json:"name"`
	PodSelector string                  `json:"pod_selector"`
	Ingress     *NetworkPolicyDirection `json:"ingress,omitempty"`
	Egress      *NetworkPolicyDirection `json:"egress,omitempty"`
}

type NetworkPolicyDirection struct {
	Rules []NetworkPolicyRule `json:"rules"`
}

type NetworkPolicyRule struct {
	Ports []NetworkPolicyPort `json:"ports"`
	Peers []NetworkPolicyPeer `json:"peers"`
}

type NetworkPolicyPort struct {
	Protocol string `json:"protocol"`
	Number   int    `json:"number,omitempty"`
	End      int    `json:"end,omitempty"`
	Name     string `json:"name,omitempty"`
}

type NetworkPolicyPeer struct {
	NamespaceSelector string `json:"namespace_selector,omitempty"`
	PodSelector       string `json:"pod_selector,omitempty"`
	AddressFamily     string `json:"address_family,omitempty"`
	ExcludedCIDRs     int    `json:"excluded_cidrs,omitempty"`
}

var networkPolicyPortName = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,13}[a-z0-9])?$`)

func NormalizeClusterNetworkPolicies(items []ClusterNetworkPolicy) error {
	invalid := &Failure{Kind: InvalidResponse}
	if items == nil || len(items) > MaxClusterNetworkPolicies {
		return invalid
	}
	uids := make(map[string]struct{}, len(items))
	names := make(map[[2]string]struct{}, len(items))
	rules, entries := 0, 0
	for _, item := range items {
		key := [2]string{item.Namespace, item.Name}
		_, duplicateUID := uids[item.UID]
		_, duplicateName := names[key]
		if duplicateUID || duplicateName || !ValidWorkloadUID(item.UID) || !ValidWorkloadNamespace(item.Namespace) ||
			!ValidWorkloadName(item.Name) || !validNetworkSelector(item.PodSelector) || (item.Ingress == nil && item.Egress == nil) {
			return invalid
		}
		uids[item.UID], names[key] = struct{}{}, struct{}{}
		for _, direction := range []*NetworkPolicyDirection{item.Ingress, item.Egress} {
			if direction == nil {
				continue
			}
			rules += len(direction.Rules)
			if direction.Rules == nil || len(direction.Rules) > MaxNetworkPolicyRules || rules > maxNetworkSnapshotRules {
				return invalid
			}
			for _, rule := range direction.Rules {
				entries += len(rule.Peers) + len(rule.Ports)
				if !rule.valid() || entries > maxNetworkSnapshotEntries {
					return invalid
				}
			}
		}
	}
	slices.SortFunc(items, func(a, b ClusterNetworkPolicy) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
	})
	return nil
}

func validNetworkSelector(selector string) bool {
	return selector == NetworkSelectorAll || selector == NetworkSelectorFiltered
}

func (r NetworkPolicyRule) valid() bool {
	if r.Ports == nil || r.Peers == nil || len(r.Ports) > MaxNetworkPolicyEntries || len(r.Peers) > MaxNetworkPolicyEntries {
		return false
	}
	for _, port := range r.Ports {
		if !port.Valid() {
			return false
		}
	}
	for _, peer := range r.Peers {
		if !peer.valid() {
			return false
		}
	}
	return true
}

func (p NetworkPolicyPort) Valid() bool {
	if p.Protocol != "TCP" && p.Protocol != "UDP" && p.Protocol != "SCTP" {
		return false
	}
	if p.Name != "" {
		return p.Number == 0 && p.End == 0 && networkPolicyPortName.MatchString(p.Name) &&
			strings.ContainsAny(p.Name, "abcdefghijklmnopqrstuvwxyz") && !strings.Contains(p.Name, "--")
	}
	return p.Number >= 0 && p.Number <= 65535 &&
		(p.End == 0 || (p.Number > 0 && p.End >= p.Number && p.End <= 65535))
}

func (p NetworkPolicyPeer) valid() bool {
	if p.AddressFamily != "" {
		return (p.AddressFamily == "IPv4" || p.AddressFamily == "IPv6") && p.NamespaceSelector == "" && p.PodSelector == "" &&
			p.ExcludedCIDRs >= 0 && p.ExcludedCIDRs <= MaxNetworkPolicyEntries
	}
	return p.ExcludedCIDRs == 0 && (p.NamespaceSelector == NetworkNamespaceLocal || validNetworkSelector(p.NamespaceSelector)) &&
		validNetworkSelector(p.PodSelector)
}
