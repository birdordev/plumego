package provider

import (
	"cmp"
	"slices"
)

func (q *NamespaceQuota) normalize() bool {
	if len(q.Scopes) > MaxPolicyScopes || len(q.ScopeSelector) > MaxPolicyScopes ||
		q.Resources == nil || len(q.Resources) > MaxPolicyResources {
		return false
	}
	for _, scope := range q.Scopes {
		if !policyNameSegment.MatchString(scope) {
			return false
		}
	}
	for index := range q.ScopeSelector {
		term := &q.ScopeSelector[index]
		if !term.valid() {
			return false
		}
		slices.Sort(term.Values)
	}
	for index := range q.Resources {
		resource := &q.Resources[index]
		if !resource.evaluate() {
			return false
		}
	}
	slices.Sort(q.Scopes)
	slices.SortFunc(q.Resources, func(a, b NamespaceQuotaUsage) int { return cmp.Compare(a.Resource, b.Resource) })
	for index := 1; index < len(q.Resources); index++ {
		if q.Resources[index-1].Resource == q.Resources[index].Resource {
			return false
		}
	}
	return true
}

func (s NamespaceQuotaScope) valid() bool {
	if !policyNameSegment.MatchString(s.Scope) || len(s.Values) > MaxPolicyScopes {
		return false
	}
	switch s.Operator {
	case "Exists", "DoesNotExist":
		return len(s.Values) == 0
	case "In", "NotIn":
		if len(s.Values) == 0 {
			return false
		}
	default:
		return false
	}
	for _, value := range s.Values {
		if value != "" && !ValidWorkloadName(value) {
			return false
		}
	}
	return true
}

func (u *NamespaceQuotaUsage) evaluate() bool {
	if !validPolicyResource(u.Resource) || (u.Configured == "" && u.Hard == "" && u.Used == "") {
		return false
	}
	wanted, validWanted := parseKubernetesQuantity(u.Configured)
	hard, validHard := parseKubernetesQuantity(u.Hard)
	used, validUsed := parseKubernetesQuantity(u.Used)
	if (u.Configured != "" && !validWanted) || (u.Hard != "" && !validHard) || (u.Used != "" && !validUsed) {
		return false
	}
	switch {
	case wanted == nil || hard == nil || wanted.Cmp(hard) != 0:
		u.State = QuotaPendingLimit
	case used == nil:
		u.State = QuotaUnknownUsage
	default:
		switch used.Cmp(hard) {
		case -1:
			u.State = QuotaWithinLimit
		case 0:
			u.State = QuotaAtLimit
		case 1:
			u.State = QuotaOverLimit
		}
	}
	return true
}

func (r NamespaceLimitRange) normalize() bool {
	switch r.Type {
	case "Pod", "Container", "PersistentVolumeClaim":
	default:
		return false
	}
	if r.Resources == nil || len(r.Resources) > MaxPolicyResources {
		return false
	}
	for _, resource := range r.Resources {
		if !resource.valid() {
			return false
		}
	}
	slices.SortFunc(r.Resources, func(a, b NamespaceResourceLimit) int { return cmp.Compare(a.Resource, b.Resource) })
	for index := 1; index < len(r.Resources); index++ {
		if r.Resources[index-1].Resource == r.Resources[index].Resource {
			return false
		}
	}
	return true
}

func (r NamespaceResourceLimit) valid() bool {
	if !validPolicyResource(r.Resource) {
		return false
	}
	reported := false
	for _, value := range [...]string{r.Min, r.Max, r.Default, r.DefaultRequest, r.MaxLimitRequestRatio} {
		if value != "" {
			if _, valid := parseKubernetesQuantity(value); !valid {
				return false
			}
			reported = true
		}
	}
	return reported
}
