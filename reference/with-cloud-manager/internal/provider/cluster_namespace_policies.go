package provider

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"
)

const MaxClusterNamespacePolicies = 512
const MaxPolicyResources = 128
const MaxPolicyScopes = 32
const MaxLimitRangeItems = 32
const MaxNamespacePolicyResourceRows = 4096

const (
	PolicyKindResourceQuota = "ResourceQuota"
	PolicyKindLimitRange    = "LimitRange"

	QuotaPendingLimit = "limit_pending"
	QuotaUnknownUsage = "usage_unreported"
	QuotaWithinLimit  = "within_limit"
	QuotaAtLimit      = "at_limit"
	QuotaOverLimit    = "over_limit"
)

type ClusterNamespacePolicyReader interface {
	ReadClusterNamespacePolicies(ctx context.Context, scope Scope, clusterID string) ([]ClusterNamespacePolicy, error)
}

type ClusterNamespacePolicy struct {
	UID        string                `json:"uid"`
	Namespace  string                `json:"namespace"`
	Name       string                `json:"name"`
	Kind       string                `json:"kind"`
	Quota      *NamespaceQuota       `json:"quota,omitempty"`
	LimitRange []NamespaceLimitRange `json:"limit_range,omitempty"`
}

type NamespaceQuota struct {
	Scopes        []string              `json:"scopes,omitempty"`
	ScopeSelector []NamespaceQuotaScope `json:"scope_selector,omitempty"`
	Resources     []NamespaceQuotaUsage `json:"resources"`
}

type NamespaceQuotaScope struct {
	Scope    string   `json:"scope"`
	Operator string   `json:"operator"`
	Values   []string `json:"values,omitempty"`
}

type NamespaceQuotaUsage struct {
	Resource   string `json:"resource"`
	Configured string `json:"configured,omitempty"`
	Hard       string `json:"hard,omitempty"`
	Used       string `json:"used,omitempty"`
	State      string `json:"state"`
}

type NamespaceLimitRange struct {
	Type      string                   `json:"type"`
	Resources []NamespaceResourceLimit `json:"resources"`
}

type NamespaceResourceLimit struct {
	Resource             string `json:"resource"`
	Min                  string `json:"min,omitempty"`
	Max                  string `json:"max,omitempty"`
	Default              string `json:"default,omitempty"`
	DefaultRequest       string `json:"default_request,omitempty"`
	MaxLimitRequestRatio string `json:"max_limit_request_ratio,omitempty"`
}

var policyNameSegment = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9_.-]{0,61}[A-Za-z0-9])?$`)

func NormalizeClusterNamespacePolicies(items []ClusterNamespacePolicy) error {
	invalid := &Failure{Kind: InvalidResponse}
	if items == nil || len(items) > MaxClusterNamespacePolicies {
		return invalid
	}
	uids := make(map[string]struct{}, len(items))
	names := make(map[[3]string]struct{}, len(items))
	var resources int
	for index := range items {
		item := &items[index]
		name := [3]string{item.Namespace, item.Kind, item.Name}
		_, usedUID := uids[item.UID]
		_, usedName := names[name]
		if usedUID || usedName || !ValidWorkloadUID(item.UID) ||
			!ValidWorkloadNamespace(item.Namespace) || !ValidWorkloadName(item.Name) {
			return invalid
		}
		count, valid := item.normalize()
		if !valid || resources+count > MaxNamespacePolicyResourceRows {
			return invalid
		}
		resources += count
		uids[item.UID], names[name] = struct{}{}, struct{}{}
	}
	slices.SortFunc(items, func(a, b ClusterNamespacePolicy) int {
		if comparison := cmp.Compare(a.Namespace, b.Namespace); comparison != 0 {
			return comparison
		}
		if comparison := cmp.Compare(a.Kind, b.Kind); comparison != 0 {
			return comparison
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return nil
}

func (p ClusterNamespacePolicy) normalize() (int, bool) {
	switch p.Kind {
	case PolicyKindResourceQuota:
		if p.Quota == nil || len(p.LimitRange) != 0 || !p.Quota.normalize() {
			return 0, false
		}
		return len(p.Quota.Resources), true
	case PolicyKindLimitRange:
		if p.Quota != nil || len(p.LimitRange) == 0 || len(p.LimitRange) > MaxLimitRangeItems {
			return 0, false
		}
		count := 0
		for _, item := range p.LimitRange {
			if !item.normalize() {
				return 0, false
			}
			count += len(item.Resources)
		}
		return count, true
	default:
		return 0, false
	}
}

func validPolicyResource(name string) bool {
	prefix, suffix, qualified := strings.Cut(name, "/")
	if qualified {
		return ValidWorkloadName(prefix) && policyNameSegment.MatchString(suffix)
	}
	return policyNameSegment.MatchString(name)
}
