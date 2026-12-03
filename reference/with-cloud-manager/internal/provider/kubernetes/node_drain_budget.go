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
		Selector *drainSelector `json:"selector"`
	} `json:"spec"`
	Status struct {
		ObservedGeneration int64 `json:"observedGeneration"`
		DisruptionsAllowed int   `json:"disruptionsAllowed"`
	} `json:"status"`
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
	labels := make(map[string]map[string]string, len(pods))
	for _, pod := range pods {
		labels[pod.Metadata.UID] = pod.Metadata.Labels
	}
	byNamespace := make(map[string][]drainBudget)
	for i := range preview.Pods {
		pod := &preview.Pods[i]
		if pod.Disposition != provider.DrainEligible {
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
		if reason := reserveDrainBudget(budgets, labels[pod.UID]); reason != "" {
			pod.Disposition, pod.Reason = provider.DrainBlocked, reason
		}
	}
	return nil
}

func (s *Site) readDrainBudgets(ctx context.Context, budget *observationBudget, namespace string) ([]drainBudget, error) {
	policies, err := readDrainCollection[drainBudget](ctx, s.Client, budget, "/apis/policy/v1/namespaces/"+namespace+"/poddisruptionbudgets",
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
			(policy.Kind != "" && policy.Kind != "PodDisruptionBudget") || (policy.Version != "" && policy.Version != "policy/v1") ||
			!policy.Spec.Selector.valid() {
			return nil, &provider.Failure{Kind: provider.InvalidResponse}
		}
		names[meta.Name] = struct{}{}
		uids[meta.UID] = struct{}{}
	}
	return policies, nil
}

func reserveDrainBudget(policies []drainBudget, labels map[string]string) string {
	var matched *drainBudget
	for index := range policies {
		policy := &policies[index]
		if !policy.Spec.Selector.matches(labels) {
			continue
		}
		if matched != nil {
			return "overlapping_disruption_budgets"
		}
		matched = policy
	}
	if matched == nil {
		return ""
	}
	if matched.Status.ObservedGeneration != matched.Metadata.Generation {
		return "disruption_budget_stale"
	}
	if matched.Status.DisruptionsAllowed == 0 {
		return "disruption_budget_exhausted"
	}
	matched.Status.DisruptionsAllowed--
	return ""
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
