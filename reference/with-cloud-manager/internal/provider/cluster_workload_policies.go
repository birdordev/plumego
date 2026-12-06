package provider

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const MaxClusterWorkloadPolicies = 512

const (
	WorkloadPolicyHPA = "HorizontalPodAutoscaler"
	WorkloadPolicyPDB = "PodDisruptionBudget"

	DisruptionSelectNone      = "none"
	DisruptionSelectAll       = "all"
	DisruptionSelectFiltered  = "filtered"
	DisruptionIfHealthyBudget = "IfHealthyBudget"
	DisruptionAlwaysAllow     = "AlwaysAllow"
)

type ClusterWorkloadPolicyReader interface {
	ReadClusterWorkloadPolicies(ctx context.Context, scope Scope, clusterID string) ([]ClusterWorkloadPolicy, error)
}

type ClusterWorkloadPolicy struct {
	UID        string            `json:"uid"`
	Namespace  string            `json:"namespace"`
	Name       string            `json:"name"`
	Kind       string            `json:"kind"`
	Observed   bool              `json:"observed"`
	Autoscaler *PolicyAutoscaler `json:"autoscaler,omitempty"`
	Disruption *DisruptionBudget `json:"disruption_budget,omitempty"`
}

type PolicyAutoscaler struct {
	TargetAPIVersion string `json:"target_api_version,omitempty"`
	TargetKind       string `json:"target_kind"`
	TargetName       string `json:"target_name"`
	MinReplicas      int32  `json:"min_replicas"`
	MaxReplicas      int32  `json:"max_replicas"`
	CurrentReplicas  *int32 `json:"current_replicas,omitempty"`
	DesiredReplicas  *int32 `json:"desired_replicas,omitempty"`
}

type DisruptionBudget struct {
	Selector                string            `json:"selector"`
	MinAvailable            string            `json:"min_available,omitempty"`
	MaxUnavailable          string            `json:"max_unavailable,omitempty"`
	UnhealthyEvictionPolicy string            `json:"unhealthy_eviction_policy"`
	Status                  *DisruptionStatus `json:"status,omitempty"`
}

type DisruptionStatus struct {
	Allowed        int32 `json:"allowed"`
	CurrentHealthy int32 `json:"current_healthy"`
	DesiredHealthy int32 `json:"desired_healthy"`
	ExpectedPods   int32 `json:"expected_pods"`
}

var scaleTargetKind = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{0,127}$`)

func NormalizeClusterWorkloadPolicies(items []ClusterWorkloadPolicy) error {
	if items == nil || len(items) > MaxClusterWorkloadPolicies {
		return &Failure{Kind: InvalidResponse}
	}
	uids := make(map[string]struct{}, len(items))
	names := make(map[[3]string]struct{}, len(items))
	for _, item := range items {
		name := [3]string{item.Namespace, item.Kind, item.Name}
		_, duplicateUID := uids[item.UID]
		_, duplicateName := names[name]
		if duplicateUID || duplicateName || !ValidWorkloadUID(item.UID) || !ValidWorkloadNamespace(item.Namespace) ||
			!ValidWorkloadName(item.Name) || !item.valid() {
			return &Failure{Kind: InvalidResponse}
		}
		uids[item.UID], names[name] = struct{}{}, struct{}{}
	}
	slices.SortFunc(items, func(a, b ClusterWorkloadPolicy) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name))
	})
	return nil
}

func (p ClusterWorkloadPolicy) valid() bool {
	switch p.Kind {
	case WorkloadPolicyHPA:
		return p.Disruption == nil && p.Autoscaler != nil && p.Autoscaler.valid(p.Observed)
	case WorkloadPolicyPDB:
		return p.Autoscaler == nil && p.Disruption != nil && p.Disruption.valid(p.Observed)
	default:
		return false
	}
}

func (a PolicyAutoscaler) valid(observed bool) bool {
	if !ValidWorkloadName(a.TargetName) || !scaleTargetKind.MatchString(a.TargetKind) || a.MinReplicas < 0 ||
		a.MaxReplicas <= 0 || a.MaxReplicas < a.MinReplicas ||
		(a.CurrentReplicas != nil && *a.CurrentReplicas < 0) || (a.DesiredReplicas != nil && *a.DesiredReplicas < 0) ||
		(observed && (a.CurrentReplicas == nil || a.DesiredReplicas == nil)) {
		return false
	}
	if a.TargetAPIVersion == "" {
		return true
	}
	group, version, qualified := strings.Cut(a.TargetAPIVersion, "/")
	if !qualified {
		return ValidWorkloadNamespace(group)
	}
	return ValidWorkloadName(group) && ValidWorkloadNamespace(version)
}

func (b DisruptionBudget) valid(observed bool) bool {
	switch b.Selector {
	case DisruptionSelectNone, DisruptionSelectAll, DisruptionSelectFiltered:
	default:
		return false
	}
	if b.UnhealthyEvictionPolicy != DisruptionIfHealthyBudget && b.UnhealthyEvictionPolicy != DisruptionAlwaysAllow {
		return false
	}
	if !validDisruptionThreshold(b.MinAvailable) || !validDisruptionThreshold(b.MaxUnavailable) ||
		(b.MinAvailable != "" && b.MaxUnavailable != "") || observed != (b.Status != nil) {
		return false
	}
	return !observed || (b.Status.Allowed >= 0 && b.Status.CurrentHealthy >= 0 && b.Status.DesiredHealthy >= 0 &&
		b.Status.ExpectedPods >= 0)
}

func validDisruptionThreshold(value string) bool {
	if value == "" {
		return true
	}
	digits, percent := strings.CutSuffix(value, "%")
	if len(digits) == 0 || len(digits) > 10 {
		return false
	}
	for _, digit := range digits {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	count, err := strconv.ParseInt(digits, 10, 32)
	return err == nil && (!percent || count <= 100)
}
