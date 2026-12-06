package kubernetes

import (
	"context"
	"net/url"
	"slices"

	"with-cloud-manager/internal/provider"
)

const maxDrainBudgetsPerNamespace = 128

type drainBudget struct {
	typeMeta
	Metadata struct {
		objectMeta
		Generation int64 `json:"generation"`
	} `json:"metadata"`
	Spec struct {
		Selector                *drainSelector `json:"selector"`
		UnhealthyEvictionPolicy string         `json:"unhealthyPodEvictionPolicy"`
	} `json:"spec"`
	Status struct {
		ObservedGeneration int64  `json:"observedGeneration"`
		DisruptionsAllowed int    `json:"disruptionsAllowed"`
		CurrentHealthy     *int32 `json:"currentHealthy"`
		DesiredHealthy     *int32 `json:"desiredHealthy"`
	} `json:"status"`
	reservedHealthy int32
}

type drainSelector struct {
	MatchLabels      map[string]string `json:"matchLabels"`
	MatchExpressions []drainExpression `json:"matchExpressions"`
}

type drainExpression struct {
	Key      string   `json:"key"`
	Operator string   `json:"operator"`
	Values   []string `json:"values"`
}

func (s *Site) applyDrainBudgets(ctx context.Context, budget *observationBudget, preview *provider.NodeDrainPreview, pods []drainPod) error {
	byUID := make(map[string]*drainPod, len(pods))
	for i := range pods {
		byUID[pods[i].Metadata.UID] = &pods[i]
	}
	byNamespace := make(map[string][]drainBudget)
	for i := range preview.Pods {
		pod := &preview.Pods[i]
		if pod.Disposition != provider.DrainEligible {
			continue
		}
		remote := byUID[pod.UID]
		switch remote.Status.Phase {
		case "Pending", "Succeeded", "Failed":
			pod.Reason = "pod_phase_no_disruption_budget"
			continue
		}
		budgets, found := byNamespace[pod.Namespace]
		if !found {
			var err error
			budgets, err = s.readDrainBudgets(ctx, budget, pod.Namespace)
			if err != nil {
				return err
			}
			byNamespace[pod.Namespace] = budgets
		}
		allowed, reason := reserveDrainBudget(budgets, remote)
		pod.Reason = reason
		if !allowed {
			pod.Disposition = provider.DrainBlocked
		}
	}
	return nil
}

func (s *Site) readDrainBudgets(ctx context.Context, budget *observationBudget, namespace string) ([]drainBudget, error) {
	policies, err := readSiteCollection[drainBudget](ctx, s.Client, budget, "/apis/policy/v1/namespaces/"+namespace+"/poddisruptionbudgets",
		"policy/v1", "PodDisruptionBudgetList", make(url.Values), maxDrainBudgetsPerNamespace)
	if err != nil {
		return nil, err
	}
	names := make(map[string]struct{}, len(policies))
	uids := make(map[string]struct{}, len(policies))
	for _, policy := range policies {
		meta := policy.Metadata
		_, duplicateName := names[meta.Name]
		_, duplicateUID := uids[meta.UID]
		if meta.Namespace != namespace || !provider.ValidWorkloadName(meta.Name) || !provider.ValidWorkloadUID(meta.UID) ||
			duplicateName || duplicateUID || meta.Generation <= 0 || policy.Status.DisruptionsAllowed < 0 ||
			policy.Status.ObservedGeneration < 0 || policy.Status.ObservedGeneration > meta.Generation ||
			(policy.Status.CurrentHealthy != nil && *policy.Status.CurrentHealthy < 0) ||
			(policy.Status.DesiredHealthy != nil && *policy.Status.DesiredHealthy < 0) ||
			(policy.Kind != "" && policy.Kind != "PodDisruptionBudget") || (policy.Version != "" && policy.Version != "policy/v1") ||
			!policy.Spec.Selector.valid() {
			return nil, &provider.Failure{Kind: provider.InvalidResponse}
		}
		names[meta.Name] = struct{}{}
		uids[meta.UID] = struct{}{}
	}
	return policies, nil
}

func reserveDrainBudget(policies []drainBudget, pod *drainPod) (bool, string) {
	var matched *drainBudget
	for index := range policies {
		policy := &policies[index]
		if !policy.Spec.Selector.matches(pod.Metadata.Labels) {
			continue
		}
		if matched != nil {
			return false, "overlapping_disruption_budgets"
		}
		matched = policy
	}
	if matched == nil {
		return true, ""
	}
	unready := drainPodRunningUnready(pod)
	if unready {
		switch matched.Spec.UnhealthyEvictionPolicy {
		case provider.DisruptionAlwaysAllow:
			return true, "unhealthy_eviction_always_allow"
		case "", provider.DisruptionIfHealthyBudget:
		default:
			return false, "disruption_budget_policy_unverified"
		}
	}
	if matched.Status.ObservedGeneration != matched.Metadata.Generation {
		return false, "disruption_budget_stale"
	}
	if unready && matched.Status.CurrentHealthy != nil && matched.Status.DesiredHealthy != nil && *matched.Status.DesiredHealthy > 0 &&
		*matched.Status.CurrentHealthy-matched.reservedHealthy >= *matched.Status.DesiredHealthy {
		return true, "unhealthy_eviction_healthy_budget"
	}
	if matched.Status.DisruptionsAllowed == 0 {
		return false, "disruption_budget_exhausted"
	}
	matched.Status.DisruptionsAllowed--
	if !unready {
		matched.reservedHealthy++
	}
	return true, ""
}

func drainPodRunningUnready(pod *drainPod) bool {
	if pod.Status.Phase != "Running" {
		return false
	}
	var readyCondition bool
	for _, condition := range pod.Status.Conditions {
		if condition.Type != "Ready" {
			continue
		}
		if readyCondition || (condition.Status != "False" && condition.Status != "Unknown") {
			return false
		}
		readyCondition = true
	}
	return true
}

func (s *drainSelector) valid() bool {
	if s == nil {
		return true
	}
	for key := range s.MatchLabels {
		if key == "" {
			return false
		}
	}
	for _, item := range s.MatchExpressions {
		if item.Key == "" {
			return false
		}
		switch item.Operator {
		case "In", "NotIn":
			if len(item.Values) == 0 {
				return false
			}
		case "Exists", "DoesNotExist":
			if len(item.Values) != 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (s *drainSelector) matches(labels map[string]string) bool {
	if s == nil {
		return false
	}
	for key, value := range s.MatchLabels {
		got, found := labels[key]
		if !found || got != value {
			return false
		}
	}
	for _, item := range s.MatchExpressions {
		value, found := labels[item.Key]
		switch item.Operator {
		case "In":
			if !found || !slices.Contains(item.Values, value) {
				return false
			}
		case "NotIn":
			if found && slices.Contains(item.Values, value) {
				return false
			}
		case "Exists":
			if !found {
				return false
			}
		case "DoesNotExist":
			if found {
				return false
			}
		default:
			return false
		}
	}
	return true
}
