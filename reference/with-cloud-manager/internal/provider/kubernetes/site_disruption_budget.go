package kubernetes

import (
	"encoding/json"
	"strconv"

	"with-cloud-manager/internal/provider"
)

func projectSiteDisruption(namespace string, doc siteDisruptionDocument) (provider.ClusterWorkloadPolicy, error) {
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if !validSiteCollectionObject(doc.typeMeta, doc.Metadata.objectMeta, namespace, disruptionBudgetVersion, provider.WorkloadPolicyPDB) ||
		doc.Metadata.Generation <= 0 || doc.Status.ObservedGeneration < 0 || doc.Status.ObservedGeneration > doc.Metadata.Generation ||
		!doc.Spec.Selector.valid() {
		return provider.ClusterWorkloadPolicy{}, invalid
	}
	minimum, err := disruptionThreshold(doc.Spec.MinAvailable)
	if err != nil {
		return provider.ClusterWorkloadPolicy{}, err
	}
	maximum, err := disruptionThreshold(doc.Spec.MaxUnavailable)
	if err != nil {
		return provider.ClusterWorkloadPolicy{}, err
	}
	selector := provider.DisruptionSelectNone
	if selected := doc.Spec.Selector; selected != nil {
		selector = provider.DisruptionSelectAll
		if len(selected.MatchLabels) > 0 || len(selected.MatchExpressions) > 0 {
			selector = provider.DisruptionSelectFiltered
		}
	}
	unhealthy := doc.Spec.UnhealthyEvictionPolicy
	if unhealthy == "" {
		unhealthy = provider.DisruptionIfHealthyBudget
	}
	budget := &provider.DisruptionBudget{Selector: selector, MinAvailable: minimum, MaxUnavailable: maximum, UnhealthyEvictionPolicy: unhealthy}
	status := doc.Status
	for _, count := range [...]*int32{status.Allowed, status.CurrentHealthy, status.DesiredHealthy, status.ExpectedPods} {
		if count != nil && *count < 0 {
			return provider.ClusterWorkloadPolicy{}, invalid
		}
	}
	if status.ObservedGeneration == doc.Metadata.Generation && status.Allowed != nil && status.CurrentHealthy != nil &&
		status.DesiredHealthy != nil && status.ExpectedPods != nil {
		budget.Status = &provider.DisruptionStatus{
			Allowed: *status.Allowed, CurrentHealthy: *status.CurrentHealthy, DesiredHealthy: *status.DesiredHealthy, ExpectedPods: *status.ExpectedPods,
		}
	}
	return provider.ClusterWorkloadPolicy{
		UID: doc.Metadata.UID, Namespace: namespace, Name: doc.Metadata.Name, Kind: provider.WorkloadPolicyPDB,
		Observed: budget.Status != nil, Disruption: budget,
	}, nil
}

func disruptionThreshold(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	if raw[0] == '"' {
		var value string
		if len(raw) > 72 || json.Unmarshal(raw, &value) != nil || len(value) < 2 || value[len(value)-1] != '%' {
			return "", invalid
		}
		return value, nil
	}
	number, err := strconv.ParseInt(string(raw), 10, 32)
	if err != nil || number < 0 {
		return "", invalid
	}
	return strconv.FormatInt(number, 10), nil
}
