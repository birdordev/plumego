package provider

import (
	"regexp"
	"strings"
)

const (
	IngressClassResolved = "resolved"
	IngressClassMissing  = "missing"
)

type IngressClassObservation struct {
	State           string `json:"state"`
	UID             string `json:"uid,omitempty"`
	Controller      string `json:"controller,omitempty"`
	Default         *bool  `json:"default,omitempty"`
	ParametersScope string `json:"parameters_scope,omitempty"`
}

var ingressControllerPath = regexp.MustCompile(`^[A-Za-z0-9/._~%!$&'()*+,;=:\-]+$`)

func (o IngressClassObservation) Valid() bool {
	switch o.State {
	case IngressClassMissing:
		return o.UID == "" && o.Controller == "" && o.Default == nil && o.ParametersScope == ""
	case IngressClassResolved:
		domain, path, ok := strings.Cut(o.Controller, "/")
		return ValidWorkloadUID(o.UID) && o.Default != nil && len(o.Controller) <= 250 &&
			ok && ValidWorkloadName(domain) && ingressControllerPath.MatchString(path) &&
			(o.ParametersScope == "" || o.ParametersScope == "Cluster" || o.ParametersScope == "Namespace")
	default:
		return false
	}
}
