package kubernetes

import (
	"context"
	"maps"
	"net/url"
	"slices"

	"with-cloud-manager/internal/provider"
)

type siteQuotaDocument struct {
	typeMeta
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		Hard          map[string]string `json:"hard"`
		Scopes        []string          `json:"scopes"`
		ScopeSelector struct {
			Terms []struct {
				Name     string   `json:"scopeName"`
				Operator string   `json:"operator"`
				Values   []string `json:"values"`
			} `json:"matchExpressions"`
		} `json:"scopeSelector"`
	} `json:"spec"`
	Status struct {
		Hard map[string]string `json:"hard"`
		Used map[string]string `json:"used"`
	} `json:"status"`
}

type siteLimitRangeDocument struct {
	typeMeta
	Metadata objectMeta `json:"metadata"`
	Spec     struct {
		Limits []struct {
			Type                 string            `json:"type"`
			Min                  map[string]string `json:"min"`
			Max                  map[string]string `json:"max"`
			Default              map[string]string `json:"default"`
			DefaultRequest       map[string]string `json:"defaultRequest"`
			MaxLimitRequestRatio map[string]string `json:"maxLimitRequestRatio"`
		} `json:"limits"`
	} `json:"spec"`
}

func (s *Site) ReadClusterNamespacePolicies(ctx context.Context, scope provider.Scope, clusterID string) ([]provider.ClusterNamespacePolicy, error) {
	if scope.Provider != provider.KubernetesSite || scope.Kind != provider.KubernetesCluster ||
		scope.RemoteIdentity != s.Identity() || scope.Region != s.site || clusterID != s.config.IdentityUID {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	if err := s.checkIdentity(ctx); err != nil {
		return nil, err
	}
	budget := newObservationBudget()
	items := make([]provider.ClusterNamespacePolicy, 0)
	remaining := provider.MaxNamespacePolicyResourceRows
	for _, namespace := range s.config.Namespaces {
		quotas, err := readSiteCollection[siteQuotaDocument](ctx, s.Client, budget, "/api/v1/namespaces/"+namespace+"/resourcequotas",
			"v1", "ResourceQuotaList", make(url.Values), provider.MaxClusterNamespacePolicies-len(items))
		if err != nil {
			return nil, err
		}
		for _, quota := range quotas {
			item, err := projectNamespaceQuota(namespace, quota)
			if err != nil {
				return nil, err
			}
			remaining -= len(item.Quota.Resources)
			if remaining < 0 {
				return nil, &provider.Failure{Kind: provider.InvalidResponse}
			}
			items = append(items, item)
		}
		limits, err := readSiteCollection[siteLimitRangeDocument](ctx, s.Client, budget, "/api/v1/namespaces/"+namespace+"/limitranges",
			"v1", "LimitRangeList", make(url.Values), provider.MaxClusterNamespacePolicies-len(items))
		if err != nil {
			return nil, err
		}
		for _, limit := range limits {
			item, err := projectNamespaceLimitRange(namespace, limit)
			if err != nil {
				return nil, err
			}
			for _, limit := range item.LimitRange {
				remaining -= len(limit.Resources)
			}
			if remaining < 0 {
				return nil, &provider.Failure{Kind: provider.InvalidResponse}
			}
			items = append(items, item)
		}
	}
	if err := s.checkIdentity(ctx); err != nil {
		return nil, err
	}
	if err := provider.NormalizeClusterNamespacePolicies(items); err != nil {
		return nil, err
	}
	return items, nil
}

func projectNamespaceQuota(namespace string, doc siteQuotaDocument) (provider.ClusterNamespacePolicy, error) {
	item, err := projectNamespacePolicy(namespace, provider.PolicyKindResourceQuota, doc.typeMeta, doc.Metadata)
	if err != nil {
		return provider.ClusterNamespacePolicy{}, err
	}
	if len(doc.Spec.Scopes) > provider.MaxPolicyScopes || len(doc.Spec.ScopeSelector.Terms) > provider.MaxPolicyScopes {
		return provider.ClusterNamespacePolicy{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	names, err := namespacePolicyResourceNames(doc.Spec.Hard, doc.Status.Hard, doc.Status.Used)
	if err != nil {
		return provider.ClusterNamespacePolicy{}, err
	}
	quota := &provider.NamespaceQuota{Scopes: doc.Spec.Scopes, Resources: make([]provider.NamespaceQuotaUsage, 0, len(names))}
	for _, term := range doc.Spec.ScopeSelector.Terms {
		quota.ScopeSelector = append(quota.ScopeSelector, provider.NamespaceQuotaScope{
			Scope: term.Name, Operator: term.Operator, Values: term.Values,
		})
	}
	for _, name := range names {
		quota.Resources = append(quota.Resources, provider.NamespaceQuotaUsage{
			Resource: name, Configured: doc.Spec.Hard[name], Hard: doc.Status.Hard[name], Used: doc.Status.Used[name],
		})
	}
	item.Quota = quota
	return item, nil
}

func projectNamespaceLimitRange(namespace string, doc siteLimitRangeDocument) (provider.ClusterNamespacePolicy, error) {
	item, err := projectNamespacePolicy(namespace, provider.PolicyKindLimitRange, doc.typeMeta, doc.Metadata)
	if err != nil {
		return provider.ClusterNamespacePolicy{}, err
	}
	if len(doc.Spec.Limits) > provider.MaxLimitRangeItems {
		return provider.ClusterNamespacePolicy{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	for _, limit := range doc.Spec.Limits {
		names, err := namespacePolicyResourceNames(limit.Min, limit.Max, limit.Default, limit.DefaultRequest, limit.MaxLimitRequestRatio)
		if err != nil {
			return provider.ClusterNamespacePolicy{}, err
		}
		rangeItem := provider.NamespaceLimitRange{Type: limit.Type, Resources: make([]provider.NamespaceResourceLimit, 0, len(names))}
		for _, name := range names {
			rangeItem.Resources = append(rangeItem.Resources, provider.NamespaceResourceLimit{
				Resource: name, Min: limit.Min[name], Max: limit.Max[name], Default: limit.Default[name],
				DefaultRequest: limit.DefaultRequest[name], MaxLimitRequestRatio: limit.MaxLimitRequestRatio[name],
			})
		}
		item.LimitRange = append(item.LimitRange, rangeItem)
	}
	return item, nil
}

func projectNamespacePolicy(namespace, kind string, typ typeMeta, meta objectMeta) (provider.ClusterNamespacePolicy, error) {
	if meta.Namespace != namespace || !provider.ValidWorkloadName(meta.Name) || !provider.ValidWorkloadUID(meta.UID) ||
		!validResourceVersion(meta.ResourceVersion) || (typ.Version != "" && typ.Version != "v1") ||
		(typ.Kind != "" && typ.Kind != kind) {
		return provider.ClusterNamespacePolicy{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return provider.ClusterNamespacePolicy{UID: meta.UID, Namespace: namespace, Name: meta.Name, Kind: kind}, nil
}

func namespacePolicyResourceNames(sources ...map[string]string) ([]string, error) {
	keys := make(map[string]struct{})
	for _, source := range sources {
		if len(source) > provider.MaxPolicyResources {
			return nil, &provider.Failure{Kind: provider.InvalidResponse}
		}
		for name, value := range source {
			if value == "" {
				return nil, &provider.Failure{Kind: provider.InvalidResponse}
			}
			keys[name] = struct{}{}
		}
	}
	if len(keys) > provider.MaxPolicyResources {
		return nil, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return slices.Sorted(maps.Keys(keys)), nil
}
