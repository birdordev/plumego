package provider

import (
	"cmp"
	"context"
	"slices"
)

const MaxClusterServices = 512
const MaxClusterEndpointSlices = 1024
const MaxClusterEndpointAddresses = 32768
const MaxServicePublishedAddresses = 128

type ClusterServiceReader interface {
	ReadClusterServices(ctx context.Context, scope Scope, clusterID string) ([]ClusterService, error)
}

type ClusterService struct {
	UID                      string            `json:"uid"`
	Namespace                string            `json:"namespace"`
	Name                     string            `json:"name"`
	Type                     string            `json:"type"`
	Headless                 bool              `json:"headless"`
	ExternalIPs              int               `json:"external_ip_count"`
	LoadBalancerIngress      int               `json:"load_balancer_ingress_count"`
	PublishNotReadyAddresses bool              `json:"publish_not_ready_addresses"`
	Ports                    []ServicePort     `json:"ports,omitempty"`
	Endpoints                *ServiceEndpoints `json:"endpoints,omitempty"`
}

type ServicePort struct {
	Name     string `json:"name,omitempty"`
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
	NodePort int    `json:"node_port,omitempty"`
}

type ServiceEndpoints struct {
	Slices           int `json:"slices"`
	UnverifiedSlices int `json:"unverified_slices"`
	Addresses        int `json:"addresses"`
	Ready            int `json:"ready"`
	Terminating      int `json:"terminating"`
}

func NormalizeClusterServices(items []ClusterService) error {
	if items == nil || len(items) > MaxClusterServices {
		return &Failure{Kind: InvalidResponse}
	}
	uids := make(map[string]struct{}, len(items))
	names := make(map[[2]string]struct{}, len(items))
	for index := range items {
		item := &items[index]
		key := [2]string{item.Namespace, item.Name}
		_, uidUsed := uids[item.UID]
		_, nameUsed := names[key]
		if uidUsed || nameUsed || !item.valid() {
			return &Failure{Kind: InvalidResponse}
		}
		uids[item.UID], names[key] = struct{}{}, struct{}{}
		slices.SortFunc(item.Ports, compareServicePorts)
	}
	slices.SortFunc(items, func(a, b ClusterService) int {
		if order := cmp.Compare(a.Namespace, b.Namespace); order != 0 {
			return order
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return nil
}

func (s ClusterService) valid() bool {
	if !ValidWorkloadUID(s.UID) || !ValidWorkloadNamespace(s.Namespace) || !ValidWorkloadName(s.Name) ||
		(s.Headless && s.Type != "ClusterIP") || len(s.Ports) > 128 ||
		s.ExternalIPs < 0 || s.ExternalIPs > MaxServicePublishedAddresses ||
		s.LoadBalancerIngress < 0 || s.LoadBalancerIngress > MaxServicePublishedAddresses {
		return false
	}
	switch s.Type {
	case "ExternalName":
		if s.Endpoints != nil {
			return false
		}
	case "ClusterIP", "NodePort", "LoadBalancer":
		if s.Endpoints == nil || !s.Endpoints.valid() {
			return false
		}
	default:
		return false
	}
	ports := make(map[struct {
		Protocol string
		Port     int
	}]struct{}, len(s.Ports))
	names := make(map[string]struct{}, len(s.Ports))
	for _, port := range s.Ports {
		if !port.valid() || (port.Name == "" && len(s.Ports) > 1) {
			return false
		}
		key := struct {
			Protocol string
			Port     int
		}{port.Protocol, port.Port}
		if _, duplicate := ports[key]; duplicate {
			return false
		}
		if _, duplicate := names[port.Name]; duplicate {
			return false
		}
		ports[key], names[port.Name] = struct{}{}, struct{}{}
	}
	return true
}

func (p ServicePort) valid() bool {
	if p.Port < 1 || p.Port > 65535 || p.NodePort < 0 || p.NodePort > 65535 ||
		(p.Name != "" && !ValidWorkloadNamespace(p.Name)) {
		return false
	}
	return p.Protocol == "TCP" || p.Protocol == "UDP" || p.Protocol == "SCTP"
}

func compareServicePorts(a, b ServicePort) int {
	if order := cmp.Compare(a.Protocol, b.Protocol); order != 0 {
		return order
	}
	return cmp.Compare(a.Port, b.Port)
}

func (e ServiceEndpoints) valid() bool {
	return e.Slices >= 0 && e.UnverifiedSlices >= 0 && e.Slices <= MaxClusterEndpointSlices &&
		e.UnverifiedSlices <= MaxClusterEndpointSlices-e.Slices &&
		e.Addresses >= 0 && e.Addresses <= MaxClusterEndpointAddresses &&
		e.Ready >= 0 && e.Ready <= e.Addresses && e.Terminating >= 0 && e.Terminating <= e.Addresses-e.Ready &&
		(e.Slices != 0 || e.Addresses == 0)
}
