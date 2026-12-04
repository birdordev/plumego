package kubernetes

import (
	"context"

	"with-cloud-manager/internal/provider"
)

type ingressPortObservation struct {
	report    provider.ServiceEndpoints
	addresses map[string]endpointAddressState
}

func (s *Site) observeIngressServiceRoutes(ctx context.Context, budget *observationBudget, namespace string,
	ingresses []provider.ClusterIngress, limits *endpointInventoryLimit, maximumServices int,
) (int, error) {
	backends, err := ingressServiceBackends(ingresses)
	if err != nil || len(backends) == 0 {
		return 0, err
	}
	services, err := s.readSiteServices(ctx, budget, namespace, maximumServices)
	if err != nil {
		return 0, err
	}

	observations := make(map[string]map[string]*ingressPortObservation)
	matches := make([]provider.ClusterService, 0)
	for _, service := range services {
		targets := backends[service.Name]
		if len(targets) == 0 {
			continue
		}
		ports := bindIngressService(service, targets)
		if len(ports) != 0 {
			observations[service.UID] = ports
			matches = append(matches, service)
		}
	}
	if err := s.visitServiceEndpointSlices(ctx, budget, namespace, matches, limits, func(service *provider.ClusterService, document siteEndpointSliceDocument) error {
		return observeIngressPorts(document, service, observations[service.UID], limits)
	}); err != nil {
		return 0, err
	}
	for _, ports := range observations {
		for _, port := range ports {
			countEndpointStates(&port.report, port.addresses)
		}
	}
	for _, targets := range backends {
		for _, backend := range targets {
			if backend.Endpoints != nil {
				backend.State = provider.IngressEndpointState(*backend.Endpoints)
			}
		}
	}
	return len(services), nil
}

func ingressServiceBackends(ingresses []provider.ClusterIngress) (map[string][]*provider.IngressServiceBackend, error) {
	backends := make(map[string][]*provider.IngressServiceBackend)
	for _, ingress := range ingresses {
		for _, route := range ingress.Routes {
			if route.Service == nil {
				continue
			}
			if route.Resource != nil || !route.Service.ValidReference() {
				return nil, &provider.Failure{Kind: provider.InvalidResponse}
			}
			route.Service.State = provider.IngressServiceMissing
			backends[route.Service.Name] = append(backends[route.Service.Name], route.Service)
		}
	}
	return backends, nil
}

func bindIngressService(service provider.ClusterService, targets []*provider.IngressServiceBackend) map[string]*ingressPortObservation {
	ports := make(map[string]*ingressPortObservation)
	for _, target := range targets {
		target.ServiceUID = service.UID
		target.PublishNotReadyAddresses = service.PublishNotReadyAddresses
		if service.Type == "ExternalName" {
			target.State = provider.IngressExternalName
			continue
		}
		port, found := resolveIngressServicePort(service.Ports, target)
		if !found {
			target.State = provider.IngressServicePortMissing
			continue
		}
		observation := ports[port.Name]
		if observation == nil {
			observation = &ingressPortObservation{addresses: make(map[string]endpointAddressState)}
			ports[port.Name] = observation
		}
		target.Endpoints = &observation.report
	}
	return ports
}

func resolveIngressServicePort(ports []provider.ServicePort, target *provider.IngressServiceBackend) (provider.ServicePort, bool) {
	var result provider.ServicePort
	matches := 0
	for _, port := range ports {
		if port.Protocol == "TCP" &&
			((target.PortName != "" && target.PortName == port.Name) || (target.Port != 0 && target.Port == port.Port)) {
			result = port
			matches++
		}
	}
	return result, matches == 1
}

type endpointPortMatch uint8

const (
	portUnrelated endpointPortMatch = iota
	portUnverified
	portVerified
)

func observeIngressPorts(document siteEndpointSliceDocument, service *provider.ClusterService,
	ports map[string]*ingressPortObservation, limits *endpointInventoryLimit,
) error {
	owned := document.belongsTo(service)
	for name, observation := range ports {
		match := matchIngressEndpointPort(document.Ports, name)
		if match == portUnrelated {
			continue
		}
		if !owned || match == portUnverified {
			observation.report.UnverifiedSlices++
			continue
		}
		observation.report.Slices++
		if err := document.recordAddresses(observation.addresses, limits); err != nil {
			return err
		}
	}
	return nil
}

func matchIngressEndpointPort(ports []siteEndpointPort, name string) endpointPortMatch {
	if len(ports) == 0 || len(ports) > 100 {
		return portUnverified
	}
	found := false
	for _, port := range ports {
		if port.Name != name || (port.Protocol != "" && port.Protocol != "TCP") {
			continue
		}
		if found || port.Port == nil || *port.Port < 1 || *port.Port > 65535 {
			return portUnverified
		}
		found = true
	}
	if found {
		return portVerified
	}
	return portUnrelated
}
