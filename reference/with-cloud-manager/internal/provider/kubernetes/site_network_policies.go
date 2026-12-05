package kubernetes

import (
	"context"
	"encoding/json"
	"net/netip"
	"net/url"

	"with-cloud-manager/internal/provider"
)

const siteNetworkPolicyVersion = "networking.k8s.io/v1"

type siteNetworkPolicyDocument struct {
	typeMeta
	Metadata objectMeta             `json:"metadata"`
	Spec     *siteNetworkPolicySpec `json:"spec"`
}

type siteNetworkPolicySpec struct {
	PodSelector *drainSelector           `json:"podSelector"`
	PolicyTypes []string                 `json:"policyTypes"`
	Ingress     []siteNetworkIngressRule `json:"ingress"`
	Egress      []siteNetworkEgressRule  `json:"egress"`
}

type siteNetworkIngressRule struct {
	Ports []siteNetworkPolicyPort `json:"ports"`
	From  []siteNetworkPolicyPeer `json:"from"`
}

type siteNetworkEgressRule struct {
	Ports []siteNetworkPolicyPort `json:"ports"`
	To    []siteNetworkPolicyPeer `json:"to"`
}

type siteNetworkPolicyPort struct {
	Protocol *string         `json:"protocol"`
	Port     json.RawMessage `json:"port"`
	End      *int            `json:"endPort"`
}

type siteNetworkPolicyPeer struct {
	NamespaceSelector *drainSelector `json:"namespaceSelector"`
	PodSelector       *drainSelector `json:"podSelector"`
	IPBlock           *struct {
		CIDR   string   `json:"cidr"`
		Except []string `json:"except"`
	} `json:"ipBlock"`
}

func (s *Site) ReadClusterNetworkPolicies(ctx context.Context, scope provider.Scope, clusterID string) ([]provider.ClusterNetworkPolicy, error) {
	if scope.Provider != provider.KubernetesSite || scope.Kind != provider.KubernetesCluster || scope.RemoteIdentity != s.Identity() ||
		scope.Region != s.site || clusterID != s.config.IdentityUID {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	if err := s.checkIdentity(ctx); err != nil {
		return nil, err
	}
	budget := newObservationBudget()
	items := make([]provider.ClusterNetworkPolicy, 0)
	for _, ns := range s.config.Namespaces {
		docs, err := readSiteCollection[siteNetworkPolicyDocument](ctx, s.Client, budget,
			"/apis/"+siteNetworkPolicyVersion+"/namespaces/"+ns+"/networkpolicies", siteNetworkPolicyVersion,
			"NetworkPolicyList", make(url.Values), provider.MaxClusterNetworkPolicies-len(items))
		if err != nil {
			return nil, err
		}
		for _, doc := range docs {
			item, err := projectSiteNetworkPolicy(ns, doc)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
	}
	if err := s.checkIdentity(ctx); err != nil {
		return nil, err
	}
	if err := provider.NormalizeClusterNetworkPolicies(items); err != nil {
		return nil, err
	}
	return items, nil
}

func projectSiteNetworkPolicy(namespace string, doc siteNetworkPolicyDocument) (provider.ClusterNetworkPolicy, error) {
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	spec := doc.Spec
	if !validSiteCollectionObject(doc.typeMeta, doc.Metadata, namespace, siteNetworkPolicyVersion, "NetworkPolicy") ||
		spec == nil || !spec.PodSelector.valid() || len(spec.Ingress) > provider.MaxNetworkPolicyRules || len(spec.Egress) > provider.MaxNetworkPolicyRules {
		return provider.ClusterNetworkPolicy{}, invalid
	}
	item := provider.ClusterNetworkPolicy{UID: doc.Metadata.UID, Namespace: namespace, Name: doc.Metadata.Name,
		PodSelector: networkSelectorMode(spec.PodSelector)}
	ingress, egress, valid := siteNetworkPolicyDirections(spec)
	if !valid {
		return provider.ClusterNetworkPolicy{}, invalid
	}
	if ingress {
		item.Ingress = &provider.NetworkPolicyDirection{Rules: make([]provider.NetworkPolicyRule, 0, len(spec.Ingress))}
		for _, rule := range spec.Ingress {
			projected, ok := projectNetworkPolicyRule(rule.Ports, rule.From)
			if !ok {
				return provider.ClusterNetworkPolicy{}, invalid
			}
			item.Ingress.Rules = append(item.Ingress.Rules, projected)
		}
	}
	if egress {
		item.Egress = &provider.NetworkPolicyDirection{Rules: make([]provider.NetworkPolicyRule, 0, len(spec.Egress))}
		for _, rule := range spec.Egress {
			projected, ok := projectNetworkPolicyRule(rule.Ports, rule.To)
			if !ok {
				return provider.ClusterNetworkPolicy{}, invalid
			}
			item.Egress.Rules = append(item.Egress.Rules, projected)
		}
	}
	return item, nil
}

func siteNetworkPolicyDirections(spec *siteNetworkPolicySpec) (ingress, egress, valid bool) {
	if len(spec.PolicyTypes) == 0 {
		return true, len(spec.Egress) > 0, true
	}
	for _, direction := range spec.PolicyTypes {
		switch {
		case direction == "Ingress" && !ingress:
			ingress = true
		case direction == "Egress" && !egress:
			egress = true
		default:
			return false, false, false
		}
	}
	return ingress, egress, (ingress || len(spec.Ingress) == 0) && (egress || len(spec.Egress) == 0)
}

func networkSelectorMode(selector *drainSelector) string {
	if selector == nil || (len(selector.MatchLabels) == 0 && len(selector.MatchExpressions) == 0) {
		return provider.NetworkSelectorAll
	}
	return provider.NetworkSelectorFiltered
}

func projectNetworkPolicyRule(ports []siteNetworkPolicyPort, peers []siteNetworkPolicyPeer) (provider.NetworkPolicyRule, bool) {
	if len(ports) > provider.MaxNetworkPolicyEntries || len(peers) > provider.MaxNetworkPolicyEntries {
		return provider.NetworkPolicyRule{}, false
	}
	item := provider.NetworkPolicyRule{Ports: make([]provider.NetworkPolicyPort, len(ports)), Peers: make([]provider.NetworkPolicyPeer, len(peers))}
	for i, port := range ports {
		var ok bool
		if item.Ports[i], ok = projectNetworkPolicyPort(port); !ok {
			return provider.NetworkPolicyRule{}, false
		}
	}
	for i, peer := range peers {
		var ok bool
		if item.Peers[i], ok = projectNetworkPolicyPeer(peer); !ok {
			return provider.NetworkPolicyRule{}, false
		}
	}
	return item, true
}

func projectNetworkPolicyPort(wire siteNetworkPolicyPort) (provider.NetworkPolicyPort, bool) {
	port := provider.NetworkPolicyPort{Protocol: "TCP"}
	if wire.Protocol != nil {
		port.Protocol = *wire.Protocol
	}
	if len(wire.Port) > 0 && string(wire.Port) != "null" {
		if wire.Port[0] == '"' {
			if json.Unmarshal(wire.Port, &port.Name) != nil || port.Name == "" {
				return provider.NetworkPolicyPort{}, false
			}
		} else if json.Unmarshal(wire.Port, &port.Number) != nil || port.Number <= 0 {
			return provider.NetworkPolicyPort{}, false
		}
	}
	if wire.End != nil {
		if *wire.End <= 0 {
			return provider.NetworkPolicyPort{}, false
		}
		port.End = *wire.End
	}
	return port, port.Valid()
}

func projectNetworkPolicyPeer(peer siteNetworkPolicyPeer) (provider.NetworkPolicyPeer, bool) {
	if peer.IPBlock != nil {
		if peer.PodSelector != nil || peer.NamespaceSelector != nil || len(peer.IPBlock.Except) > provider.MaxNetworkPolicyEntries {
			return provider.NetworkPolicyPeer{}, false
		}
		base, err := netip.ParsePrefix(peer.IPBlock.CIDR)
		if err != nil || base.Addr().Is4In6() {
			return provider.NetworkPolicyPeer{}, false
		}
		for _, excluded := range peer.IPBlock.Except {
			subnet, err := netip.ParsePrefix(excluded)
			if err != nil || subnet.Bits() <= base.Bits() || !base.Contains(subnet.Addr()) {
				return provider.NetworkPolicyPeer{}, false
			}
		}
		family := "IPv6"
		if base.Addr().Is4() {
			family = "IPv4"
		}
		return provider.NetworkPolicyPeer{AddressFamily: family, ExcludedCIDRs: len(peer.IPBlock.Except)}, true
	}
	if (peer.PodSelector == nil && peer.NamespaceSelector == nil) || !peer.PodSelector.valid() || !peer.NamespaceSelector.valid() {
		return provider.NetworkPolicyPeer{}, false
	}
	namespace := provider.NetworkNamespaceLocal
	if peer.NamespaceSelector != nil {
		namespace = networkSelectorMode(peer.NamespaceSelector)
	}
	return provider.NetworkPolicyPeer{NamespaceSelector: namespace, PodSelector: networkSelectorMode(peer.PodSelector)}, true
}
