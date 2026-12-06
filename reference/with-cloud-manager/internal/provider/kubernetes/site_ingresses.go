package kubernetes

import (
	"context"
	"net/url"

	"with-cloud-manager/internal/provider"
)

const ingressAPIVersion = "networking.k8s.io/v1"

type siteIngressDocument struct {
	typeMeta
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		ClassName string              `json:"ingressClassName"`
		Default   *siteIngressBackend `json:"defaultBackend"`
		Rules     []struct {
			Host string `json:"host"`
			HTTP *struct {
				Paths []struct {
					Path     string             `json:"path"`
					PathType string             `json:"pathType"`
					Backend  siteIngressBackend `json:"backend"`
				} `json:"paths"`
			} `json:"http"`
		} `json:"rules"`
		TLS []struct {
			Hosts []string `json:"hosts"`
		} `json:"tls"`
	} `json:"spec"`
	Status struct {
		LoadBalancer struct {
			Ingress []siteServiceIngress `json:"ingress"`
		} `json:"loadBalancer"`
	} `json:"status"`
}

type siteIngressBackend struct {
	Service *struct {
		Name string `json:"name"`
		Port struct {
			Name   string `json:"name"`
			Number int    `json:"number"`
		} `json:"port"`
	} `json:"service"`
	Resource *struct {
		APIGroup string `json:"apiGroup"`
		Kind     string `json:"kind"`
		Name     string `json:"name"`
	} `json:"resource"`
}

func (s *Site) ReadClusterIngresses(ctx context.Context, scope provider.Scope, clusterID string) ([]provider.ClusterIngress, error) {
	if scope.Provider != provider.KubernetesSite || scope.Kind != provider.KubernetesCluster ||
		scope.RemoteIdentity != s.Identity() || scope.Region != s.site || clusterID != s.config.IdentityUID {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	if err := s.checkIdentity(ctx); err != nil {
		return nil, err
	}
	budget := newObservationBudget()
	limits := endpointInventoryLimit{}
	items := make([]provider.ClusterIngress, 0)
	serviceCount, routeCount := 0, 0
	for _, namespace := range s.config.Namespaces {
		documents, err := readSiteCollection[siteIngressDocument](ctx, s.Client, budget, "/apis/"+ingressAPIVersion+"/namespaces/"+namespace+"/ingresses",
			ingressAPIVersion, "IngressList", make(url.Values), provider.MaxClusterIngresses-len(items))
		if err != nil {
			return nil, err
		}
		start := len(items)
		for _, document := range documents {
			item, err := projectSiteIngress(namespace, document)
			if err != nil {
				return nil, err
			}
			routeCount += len(item.Routes)
			if routeCount > provider.MaxClusterIngressRoutes {
				return nil, &provider.Failure{Kind: provider.InvalidResponse}
			}
			items = append(items, item)
		}
		serviceReads, err := s.observeIngressServiceRoutes(ctx, budget, namespace, items[start:], &limits, provider.MaxClusterServices-serviceCount)
		if err != nil {
			return nil, err
		}
		serviceCount += serviceReads
	}
	if s.config.ObserveIngressClasses {
		if err := s.observeIngressClasses(ctx, budget, items); err != nil {
			return nil, err
		}
	}
	if err := s.checkIdentity(ctx); err != nil {
		return nil, err
	}
	if err := provider.NormalizeClusterIngresses(items); err != nil {
		return nil, err
	}
	return items, nil
}

func projectSiteIngress(namespace string, document siteIngressDocument) (provider.ClusterIngress, error) {
	meta := document.Metadata
	if meta.Namespace != namespace || !provider.ValidWorkloadName(meta.Name) || !provider.ValidWorkloadUID(meta.UID) ||
		!validResourceVersion(meta.ResourceVersion) || (document.Version != "" && document.Version != ingressAPIVersion) ||
		(document.Kind != "" && document.Kind != "Ingress") {
		return provider.ClusterIngress{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	addresses, err := countLoadBalancerIngress(document.Status.LoadBalancer.Ingress)
	if err != nil {
		return provider.ClusterIngress{}, err
	}
	item := provider.ClusterIngress{
		UID: meta.UID, Namespace: namespace, Name: meta.Name, ClassName: document.Spec.ClassName,
		TLSConfigured: len(document.Spec.TLS) != 0, LoadBalancerAddresses: addresses, Routes: make([]provider.IngressRoute, 0),
	}
	for _, tls := range document.Spec.TLS {
		if len(item.TLSHosts)+len(tls.Hosts) > provider.MaxIngressTLSHosts {
			return provider.ClusterIngress{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		item.TLSHosts = append(item.TLSHosts, tls.Hosts...)
	}
	if document.Spec.Default != nil {
		item.Routes = append(item.Routes, projectIngressBackend(provider.IngressRoute{DefaultBackend: true}, *document.Spec.Default))
	}
	for _, rule := range document.Spec.Rules {
		if rule.HTTP == nil {
			continue
		}
		if len(item.Routes)+len(rule.HTTP.Paths) > provider.MaxIngressRoutes {
			return provider.ClusterIngress{}, &provider.Failure{Kind: provider.InvalidResponse}
		}
		for _, path := range rule.HTTP.Paths {
			item.Routes = append(item.Routes, projectIngressBackend(provider.IngressRoute{Host: rule.Host, Path: path.Path, PathType: path.PathType}, path.Backend))
		}
	}
	return item, nil
}

func projectIngressBackend(route provider.IngressRoute, backend siteIngressBackend) provider.IngressRoute {
	if service := backend.Service; service != nil {
		route.Service = &provider.IngressServiceBackend{Name: service.Name, PortName: service.Port.Name, Port: service.Port.Number}
	}
	if resource := backend.Resource; resource != nil {
		route.Resource = &provider.IngressResourceBackend{APIGroup: resource.APIGroup, Kind: resource.Kind, Name: resource.Name}
	}
	return route
}
