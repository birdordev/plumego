package kubernetes

import (
	"context"
	"net/netip"
	"net/url"
	"strings"

	"with-cloud-manager/internal/provider"
)

const endpointSliceServiceLabel = "kubernetes.io/service-name"

type siteEndpointSliceDocument struct {
	typeMeta
	Metadata struct {
		objectMeta
		Labels map[string]string `json:"labels"`
		Owners []struct {
			Kind       string `json:"kind"`
			APIVersion string `json:"apiVersion"`
			Name       string `json:"name"`
			UID        string `json:"uid"`
		} `json:"ownerReferences"`
	} `json:"metadata"`
	AddressType string `json:"addressType"`
	Endpoints   []struct {
		Addresses  []string `json:"addresses"`
		Conditions struct {
			Ready       *bool `json:"ready"`
			Terminating bool  `json:"terminating"`
		} `json:"conditions"`
	} `json:"endpoints"`
}

type endpointInventoryLimit struct {
	slices    int
	addresses int
}

type endpointAddressState struct {
	ready       bool
	terminating bool
}

func (s *Site) inventoryServiceEndpoints(ctx context.Context, budget *observationBudget, namespace string, services []provider.ClusterService, limits *endpointInventoryLimit) error {
	byName := make(map[string]*provider.ClusterService, len(services))
	for index := range services {
		item := &services[index]
		if item.Endpoints != nil {
			byName[item.Name] = item
		}
	}
	if len(byName) == 0 {
		return nil
	}
	documents, err := readSiteCollection[siteEndpointSliceDocument](ctx, s.Client, budget, "/apis/discovery.k8s.io/v1/namespaces/"+namespace+"/endpointslices",
		"discovery.k8s.io/v1", "EndpointSliceList", make(url.Values), provider.MaxClusterEndpointSlices-limits.slices)
	if err != nil {
		return err
	}
	limits.slices += len(documents)
	seenNames := make(map[string]struct{}, len(documents))
	seenUIDs := make(map[string]struct{}, len(documents))
	byService := make(map[string]map[string]endpointAddressState, len(byName))
	for _, document := range documents {
		metadata := document.Metadata.objectMeta
		if metadata.Namespace != namespace || !provider.ValidWorkloadName(metadata.Name) ||
			!provider.ValidWorkloadUID(metadata.UID) || !validResourceVersion(metadata.ResourceVersion) ||
			(document.Version != "" && document.Version != "discovery.k8s.io/v1") ||
			(document.Kind != "" && document.Kind != "EndpointSlice") {
			return &provider.Failure{Kind: provider.InvalidResponse}
		}
		_, duplicateName := seenNames[metadata.Name]
		_, duplicateUID := seenUIDs[metadata.UID]
		if duplicateName || duplicateUID {
			return &provider.Failure{Kind: provider.InvalidResponse}
		}
		seenNames[metadata.Name], seenUIDs[metadata.UID] = struct{}{}, struct{}{}
		service := byName[document.Metadata.Labels[endpointSliceServiceLabel]]
		if service == nil {
			continue
		}
		if !document.belongsTo(service) {
			service.Endpoints.UnverifiedSlices++
			continue
		}
		service.Endpoints.Slices++
		addresses := byService[service.UID]
		if addresses == nil {
			addresses = make(map[string]endpointAddressState)
			byService[service.UID] = addresses
		}
		if err := document.recordAddresses(addresses, limits); err != nil {
			return err
		}
	}
	for _, service := range byName {
		for _, state := range byService[service.UID] {
			service.Endpoints.Addresses++
			switch {
			case state.terminating:
				service.Endpoints.Terminating++
			case state.ready:
				service.Endpoints.Ready++
			}
		}
	}
	return nil
}

func (d siteEndpointSliceDocument) belongsTo(service *provider.ClusterService) bool {
	owners := 0
	exact := false
	for _, owner := range d.Metadata.Owners {
		if owner.Kind != "Service" {
			continue
		}
		owners++
		exact = owner.APIVersion == "v1" && owner.Name == service.Name && owner.UID == service.UID
	}
	return owners == 1 && exact
}

func (d siteEndpointSliceDocument) recordAddresses(addresses map[string]endpointAddressState, limits *endpointInventoryLimit) error {
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if len(d.Endpoints) > 1000 || (d.AddressType != "IPv4" && d.AddressType != "IPv6" && d.AddressType != "FQDN") {
		return invalid
	}
	for _, endpoint := range d.Endpoints {
		if len(endpoint.Addresses) < 1 || len(endpoint.Addresses) > 100 ||
			limits.addresses+len(endpoint.Addresses) > provider.MaxClusterEndpointAddresses {
			return invalid
		}
		limits.addresses += len(endpoint.Addresses)
		for _, raw := range endpoint.Addresses {
			address, valid := canonicalEndpointAddress(d.AddressType, raw)
			if !valid {
				return invalid
			}
			state := endpointAddressState{ready: endpoint.Conditions.Ready == nil || *endpoint.Conditions.Ready,
				terminating: endpoint.Conditions.Terminating}
			if previous, seen := addresses[address]; seen {
				state.ready = state.ready && previous.ready
				state.terminating = state.terminating || previous.terminating
			}
			addresses[address] = state
		}
	}
	return nil
}

func canonicalEndpointAddress(kind, raw string) (string, bool) {
	if kind == "FQDN" {
		name := strings.ToLower(strings.TrimSuffix(raw, "."))
		return name, provider.ValidWorkloadName(name)
	}
	address, err := netip.ParseAddr(raw)
	if err != nil || address.Zone() != "" || address.Is4In6() ||
		(kind == "IPv4" && !address.Is4()) || (kind == "IPv6" && !address.Is6()) {
		return "", false
	}
	return address.String(), true
}
