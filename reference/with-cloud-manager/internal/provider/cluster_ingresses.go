package provider

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxClusterIngresses = 512
const MaxClusterIngressRoutes = 2048
const MaxIngressRoutes = 128
const MaxIngressTLSHosts = 128

const (
	IngressServiceMissing      = "service_missing"
	IngressServicePortMissing  = "service_port_missing"
	IngressExternalName        = "external_name"
	IngressEndpointsUnverified = "endpoints_unverified"
	IngressNoReadyAddresses    = "no_ready_addresses"
	IngressReportedReady       = "reported_ready"
)

type ClusterIngressReader interface {
	ReadClusterIngresses(ctx context.Context, scope Scope, clusterID string) ([]ClusterIngress, error)
}

type ClusterIngress struct {
	UID                   string                   `json:"uid"`
	Namespace             string                   `json:"namespace"`
	Name                  string                   `json:"name"`
	ClassName             string                   `json:"class_name,omitempty"`
	ClassObservation      *IngressClassObservation `json:"class_observation,omitempty"`
	TLSConfigured         bool                     `json:"tls_configured"`
	TLSHosts              []string                 `json:"tls_hosts,omitempty"`
	LoadBalancerAddresses int                      `json:"load_balancer_ingress_count"`
	Routes                []IngressRoute           `json:"routes"`
}

type IngressRoute struct {
	Host           string                  `json:"host,omitempty"`
	Path           string                  `json:"path,omitempty"`
	PathType       string                  `json:"path_type,omitempty"`
	DefaultBackend bool                    `json:"default_backend"`
	Service        *IngressServiceBackend  `json:"service,omitempty"`
	Resource       *IngressResourceBackend `json:"resource,omitempty"`
}

type IngressServiceBackend struct {
	Name                     string            `json:"name"`
	PortName                 string            `json:"port_name,omitempty"`
	Port                     int               `json:"port,omitempty"`
	ServiceUID               string            `json:"service_uid,omitempty"`
	State                    string            `json:"state"`
	PublishNotReadyAddresses bool              `json:"publish_not_ready_addresses,omitempty"`
	Endpoints                *ServiceEndpoints `json:"endpoints,omitempty"`
}

type IngressResourceBackend struct {
	APIGroup string `json:"api_group,omitempty"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
}

var ingressResourceKind = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9]{0,62}$`)

func NormalizeClusterIngresses(items []ClusterIngress) error {
	if items == nil || len(items) > MaxClusterIngresses {
		return &Failure{Kind: InvalidResponse}
	}
	uids := make(map[string]struct{}, len(items))
	names := make(map[[2]string]struct{}, len(items))
	routes := 0
	for index := range items {
		item := &items[index]
		key := [2]string{item.Namespace, item.Name}
		_, uidUsed := uids[item.UID]
		_, nameUsed := names[key]
		if uidUsed || nameUsed || !item.valid() || routes+len(item.Routes) > MaxClusterIngressRoutes {
			return &Failure{Kind: InvalidResponse}
		}
		routes += len(item.Routes)
		uids[item.UID], names[key] = struct{}{}, struct{}{}
		slices.Sort(item.TLSHosts)
		item.TLSHosts = slices.Compact(item.TLSHosts)
	}
	slices.SortFunc(items, func(a, b ClusterIngress) int {
		if order := cmp.Compare(a.Namespace, b.Namespace); order != 0 {
			return order
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return nil
}

func (i ClusterIngress) valid() bool {
	if !ValidWorkloadUID(i.UID) || !ValidWorkloadNamespace(i.Namespace) || !ValidWorkloadName(i.Name) ||
		(i.ClassName != "" && !ValidWorkloadName(i.ClassName)) ||
		(i.ClassObservation != nil && (i.ClassName == "" || !i.ClassObservation.Valid())) ||
		i.LoadBalancerAddresses < 0 || i.LoadBalancerAddresses > MaxServicePublishedAddresses ||
		len(i.TLSHosts) > MaxIngressTLSHosts || (!i.TLSConfigured && len(i.TLSHosts) != 0) || i.Routes == nil || len(i.Routes) > MaxIngressRoutes {
		return false
	}
	for _, host := range i.TLSHosts {
		if !validIngressHost(host) {
			return false
		}
	}
	defaultSeen := false
	for _, route := range i.Routes {
		if !route.valid() || (route.DefaultBackend && defaultSeen) {
			return false
		}
		defaultSeen = defaultSeen || route.DefaultBackend
	}
	return true
}

func validIngressHost(host string) bool {
	return len(host) <= 253 && ValidWorkloadName(strings.TrimPrefix(host, "*."))
}

func (r IngressRoute) valid() bool {
	if !r.validMatch() {
		return false
	}
	if r.Service != nil {
		return r.Resource == nil && r.Service.ValidReference() && r.Service.validState()
	}
	return r.Resource != nil && ValidWorkloadName(r.Resource.Name) &&
		(r.Resource.APIGroup == "" || ValidWorkloadName(r.Resource.APIGroup)) && ingressResourceKind.MatchString(r.Resource.Kind)
}

func (r IngressRoute) validMatch() bool {
	if r.DefaultBackend {
		return r.Host == "" && r.Path == "" && r.PathType == ""
	}
	if (r.Host != "" && !validIngressHost(r.Host)) || len(r.Path) > 1024 ||
		!utf8.ValidString(r.Path) || strings.ContainsFunc(r.Path, unicode.IsControl) {
		return false
	}
	switch r.PathType {
	case "Exact", "Prefix":
		return strings.HasPrefix(r.Path, "/") && !strings.ContainsAny(r.Path, "?#")
	case "ImplementationSpecific":
		return true
	default:
		return false
	}
}

func (s IngressServiceBackend) ValidReference() bool {
	if !ValidWorkloadName(s.Name) {
		return false
	}
	if s.PortName != "" {
		return s.Port == 0 && ValidWorkloadNamespace(s.PortName)
	}
	return s.Port > 0 && s.Port <= 65535
}

func (s IngressServiceBackend) validState() bool {
	if s.State == IngressServiceMissing {
		return s.ServiceUID == "" && s.Endpoints == nil && !s.PublishNotReadyAddresses
	}
	if !ValidWorkloadUID(s.ServiceUID) {
		return false
	}
	switch s.State {
	case IngressServicePortMissing, IngressExternalName:
		return s.Endpoints == nil
	case IngressReportedReady, IngressNoReadyAddresses, IngressEndpointsUnverified:
		return s.Endpoints != nil && s.Endpoints.valid() && s.State == IngressEndpointState(*s.Endpoints)
	default:
		return false
	}
}

func IngressEndpointState(report ServiceEndpoints) string {
	switch {
	case report.Ready > 0:
		return IngressReportedReady
	case report.UnverifiedSlices > 0:
		return IngressEndpointsUnverified
	default:
		return IngressNoReadyAddresses
	}
}
