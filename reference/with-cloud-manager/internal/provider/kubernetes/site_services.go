package kubernetes

import (
	"context"
	"net/netip"
	"net/url"

	"with-cloud-manager/internal/provider"
)

type siteServiceDocument struct {
	typeMeta
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		Type                     string            `json:"type"`
		ClusterIP                string            `json:"clusterIP"`
		ExternalIPs              []string          `json:"externalIPs"`
		PublishNotReadyAddresses bool              `json:"publishNotReadyAddresses"`
		Ports                    []siteServicePort `json:"ports"`
	} `json:"spec"`
	Status struct {
		LoadBalancer struct {
			Ingress []siteServiceIngress `json:"ingress"`
		} `json:"loadBalancer"`
	} `json:"status"`
}

type siteServicePort struct {
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
	NodePort int    `json:"nodePort"`
}

type siteServiceIngress struct {
	IP       string `json:"ip"`
	Hostname string `json:"hostname"`
}

func (s *Site) ReadClusterServices(ctx context.Context, scope provider.Scope, clusterID string) ([]provider.ClusterService, error) {
	if scope.Provider != provider.KubernetesSite || scope.Kind != provider.KubernetesCluster ||
		scope.RemoteIdentity != s.Identity() || scope.Region != s.site || clusterID != s.config.IdentityUID {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	if err := s.checkIdentity(ctx); err != nil {
		return nil, err
	}
	budget := newObservationBudget()
	limits := endpointInventoryLimit{}
	items := make([]provider.ClusterService, 0)
	for _, namespace := range s.config.Namespaces {
		documents, err := readSiteCollection[siteServiceDocument](ctx, s.Client, budget, "/api/v1/namespaces/"+namespace+"/services",
			"v1", "ServiceList", make(url.Values), provider.MaxClusterServices-len(items))
		if err != nil {
			return nil, err
		}
		from := len(items)
		for _, document := range documents {
			item, err := projectSiteService(namespace, document)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		if err := s.inventoryServiceEndpoints(ctx, budget, namespace, items[from:], &limits); err != nil {
			return nil, err
		}
	}
	if err := s.checkIdentity(ctx); err != nil {
		return nil, err
	}
	if err := provider.NormalizeClusterServices(items); err != nil {
		return nil, err
	}
	return items, nil
}

func projectSiteService(namespace string, document siteServiceDocument) (provider.ClusterService, error) {
	meta := document.Metadata
	if meta.Namespace != namespace || !provider.ValidWorkloadName(meta.Name) || !provider.ValidWorkloadUID(meta.UID) ||
		!validResourceVersion(meta.ResourceVersion) || (document.Version != "" && document.Version != "v1") ||
		(document.Kind != "" && document.Kind != "Service") {
		return provider.ClusterService{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	item := provider.ClusterService{
		UID: meta.UID, Namespace: namespace, Name: meta.Name, Type: document.Spec.Type,
		Headless: document.Spec.ClusterIP == "None", PublishNotReadyAddresses: document.Spec.PublishNotReadyAddresses,
	}
	if item.Type == "" {
		item.Type = "ClusterIP"
	}
	if item.Type != "ExternalName" {
		item.Endpoints = &provider.ServiceEndpoints{}
	}
	for _, spec := range document.Spec.Ports {
		protocol := spec.Protocol
		if protocol == "" {
			protocol = "TCP"
		}
		item.Ports = append(item.Ports, provider.ServicePort{Name: spec.Name, Protocol: protocol, Port: spec.Port, NodePort: spec.NodePort})
	}
	published, err := servicePublishedAddresses(document)
	if err != nil {
		return provider.ClusterService{}, err
	}
	item.ExternalIPs, item.LoadBalancerIngress = published.externalIPs, published.ingress
	return item, nil
}

type serviceAddressCounts struct {
	externalIPs int
	ingress     int
}

func servicePublishedAddresses(document siteServiceDocument) (serviceAddressCounts, error) {
	if len(document.Spec.ExternalIPs) > provider.MaxServicePublishedAddresses ||
		len(document.Status.LoadBalancer.Ingress) > provider.MaxServicePublishedAddresses {
		return serviceAddressCounts{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	external := make(map[netip.Addr]struct{}, len(document.Spec.ExternalIPs))
	for _, value := range document.Spec.ExternalIPs {
		address, err := netip.ParseAddr(value)
		if err != nil || address.Zone() != "" || address.Is4In6() {
			return serviceAddressCounts{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		external[address] = struct{}{}
	}
	ingress := make(map[string]struct{}, len(document.Status.LoadBalancer.Ingress))
	for _, published := range document.Status.LoadBalancer.Ingress {
		if published.IP != "" {
			address, err := netip.ParseAddr(published.IP)
			if err != nil || address.Zone() != "" || address.Is4In6() {
				return serviceAddressCounts{}, &provider.Failure{Kind: provider.InvalidResponse}
			}
			ingress[address.String()] = struct{}{}
		}
		if published.Hostname != "" {
			name, valid := canonicalEndpointAddress("FQDN", published.Hostname)
			if !valid {
				return serviceAddressCounts{}, &provider.Failure{Kind: provider.InvalidResponse}
			}
			ingress[name] = struct{}{}
		}
	}
	if len(ingress) > provider.MaxServicePublishedAddresses {
		return serviceAddressCounts{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return serviceAddressCounts{externalIPs: len(external), ingress: len(ingress)}, nil
}
