package kubernetes

import (
	"context"
	"encoding/json"
	"net/url"

	"with-cloud-manager/internal/provider"
)

const siteAutoscalerVersion = "autoscaling/v2"
const disruptionBudgetVersion = "policy/v1"

type sitePolicyMeta struct {
	objectMeta
	Generation int64 `json:"generation"`
}

type siteAutoscalerDocument struct {
	typeMeta
	Metadata sitePolicyMeta `json:"metadata"`
	Spec     struct {
		Target      autoscalerTarget `json:"scaleTargetRef"`
		MinReplicas *int32           `json:"minReplicas"`
		MaxReplicas int32            `json:"maxReplicas"`
	} `json:"spec"`
	Status struct {
		ObservedGeneration int64  `json:"observedGeneration"`
		CurrentReplicas    *int32 `json:"currentReplicas"`
		DesiredReplicas    *int32 `json:"desiredReplicas"`
	} `json:"status"`
}

type siteDisruptionDocument struct {
	typeMeta
	Metadata sitePolicyMeta `json:"metadata"`
	Spec     struct {
		Selector                *drainSelector  `json:"selector"`
		MinAvailable            json.RawMessage `json:"minAvailable"`
		MaxUnavailable          json.RawMessage `json:"maxUnavailable"`
		UnhealthyEvictionPolicy string          `json:"unhealthyPodEvictionPolicy"`
	} `json:"spec"`
	Status struct {
		ObservedGeneration int64  `json:"observedGeneration"`
		Allowed            *int32 `json:"disruptionsAllowed"`
		CurrentHealthy     *int32 `json:"currentHealthy"`
		DesiredHealthy     *int32 `json:"desiredHealthy"`
		ExpectedPods       *int32 `json:"expectedPods"`
	} `json:"status"`
}

func (s *Site) ReadClusterWorkloadPolicies(ctx context.Context, scope provider.Scope, clusterID string) ([]provider.ClusterWorkloadPolicy, error) {
	if scope.Provider != provider.KubernetesSite || scope.Kind != provider.KubernetesCluster ||
		scope.RemoteIdentity != s.Identity() || scope.Region != s.site || clusterID != s.config.IdentityUID {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	if err := s.checkIdentity(ctx); err != nil {
		return nil, err
	}
	budget := newObservationBudget()
	items := make([]provider.ClusterWorkloadPolicy, 0)
	for _, namespace := range s.config.Namespaces {
		autoscalers, err := readSiteCollection[siteAutoscalerDocument](ctx, s.Client, budget,
			"/apis/"+siteAutoscalerVersion+"/namespaces/"+namespace+"/horizontalpodautoscalers", siteAutoscalerVersion,
			provider.WorkloadPolicyHPA+"List", make(url.Values), provider.MaxClusterWorkloadPolicies-len(items))
		if err != nil {
			return nil, err
		}
		for _, autoscaler := range autoscalers {
			item, err := projectSiteAutoscaler(namespace, autoscaler)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		disruptions, err := readSiteCollection[siteDisruptionDocument](ctx, s.Client, budget,
			"/apis/"+disruptionBudgetVersion+"/namespaces/"+namespace+"/poddisruptionbudgets", disruptionBudgetVersion,
			provider.WorkloadPolicyPDB+"List", make(url.Values), provider.MaxClusterWorkloadPolicies-len(items))
		if err != nil {
			return nil, err
		}
		for _, disruption := range disruptions {
			item, err := projectSiteDisruption(namespace, disruption)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
	}
	if err := s.checkIdentity(ctx); err != nil {
		return nil, err
	}
	if err := provider.NormalizeClusterWorkloadPolicies(items); err != nil {
		return nil, err
	}
	return items, nil
}

func projectSiteAutoscaler(namespace string, doc siteAutoscalerDocument) (provider.ClusterWorkloadPolicy, error) {
	generation, status := doc.Metadata.Generation, doc.Status
	if !validSiteCollectionObject(doc.typeMeta, doc.Metadata.objectMeta, namespace, siteAutoscalerVersion, provider.WorkloadPolicyHPA) ||
		generation < 0 || status.ObservedGeneration < 0 || (generation > 0 && status.ObservedGeneration > generation) {
		return provider.ClusterWorkloadPolicy{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	minimum := int32(1)
	if doc.Spec.MinReplicas != nil {
		minimum = *doc.Spec.MinReplicas
	}
	ref := doc.Spec.Target
	return provider.ClusterWorkloadPolicy{
		UID: doc.Metadata.UID, Namespace: namespace, Name: doc.Metadata.Name, Kind: provider.WorkloadPolicyHPA,
		Observed: generation > 0 && status.ObservedGeneration == generation && status.CurrentReplicas != nil && status.DesiredReplicas != nil,
		Autoscaler: &provider.PolicyAutoscaler{
			TargetAPIVersion: ref.Version, TargetKind: ref.Kind, TargetName: ref.Name, MinReplicas: minimum, MaxReplicas: doc.Spec.MaxReplicas,
			CurrentReplicas: status.CurrentReplicas, DesiredReplicas: status.DesiredReplicas,
		},
	}, nil
}
