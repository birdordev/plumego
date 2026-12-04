package commands

import (
	"context"
	"slices"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

const preflightKubernetesList = "list"
const preflightKubernetesWatch = "watch"

type kubernetesSitePreflightSpec struct {
	GitVersion       string                  `json:"git_version"`
	Namespaces       []string                `json:"namespaces"`
	WorkloadProbe    string                  `json:"workload_probe"`
	MinimumWorkloads *int                    `json:"minimum_workloads"`
	InventoryProbes  []siteSnapshotPreflight `json:"inventory_probes,omitempty"`
}

type kubernetesSitePreflightResult struct {
	GitVersion      string                        `json:"git_version"`
	NamespaceCount  int                           `json:"namespace_count"`
	WorkloadProbe   string                        `json:"workload_probe"`
	Workloads       int                           `json:"workloads"`
	InventoryProbes []siteSnapshotPreflightResult `json:"inventory_probes,omitempty"`
}

func (c cloudPreflightCase) validKubernetesScope(manifestVersion int) bool {
	if c.Provider != provider.KubernetesSite {
		return c.Kubernetes == nil
	}
	spec := c.Kubernetes
	site, _, ok := provider.KubernetesSiteCoordinates(c.ExpectedIdentity)
	return manifestVersion == 3 && ok && site == c.Region && spec != nil &&
		provider.ValidKubernetesGitVersion(spec.GitVersion) && kubernetes.ValidNamespaceScope(spec.Namespaces) &&
		(spec.WorkloadProbe == preflightKubernetesList || spec.WorkloadProbe == preflightKubernetesWatch) &&
		spec.MinimumWorkloads != nil && *spec.MinimumWorkloads >= 0 && *spec.MinimumWorkloads <= provider.MaxClusterWorkloads &&
		validSiteSnapshotProbes(spec.InventoryProbes)
}

func (c cloudPreflightCase) requestLimit() int {
	if c.Provider == provider.KubernetesSite {
		// 覆盖完整命名空间列表、并行订阅和过期资源版本的重列举。
		return 1024
	}
	return 256
}

func (spec *kubernetesSitePreflightSpec) matchesNamespaces(namespaces []string) bool {
	return len(namespaces) == len(spec.Namespaces) && !slices.ContainsFunc(spec.Namespaces, func(namespace string) bool {
		return !slices.Contains(namespaces, namespace)
	})
}

func probeKubernetesSitePreflight(ctx context.Context, profile cloud.KubernetesSiteProfile, entry cloudPreflightCase,
	budget *preflightRequestBudget, result *cloudPreflightResult,
) string {
	config, err := profile.WithResolvedBearerToken()
	if err != nil {
		return preflightIssue(err)
	}
	profile.Config = config
	beforeRead := func(ctx context.Context, _ bool) error { return budget.take(ctx) }
	client, err := kubernetes.NewSiteWithReadBudget(config, profile.Site, profile.Name, beforeRead)
	if err != nil {
		return preflightIssue(err)
	}
	defer client.CloseIdleConnections()
	scope := provider.Scope{Provider: entry.Provider, RemoteIdentity: entry.ExpectedIdentity, Region: entry.Region, Kind: entry.Kind}
	spec := entry.Kubernetes
	if issue := checkKubernetesSiteVersion(ctx, client, scope, spec.GitVersion); issue != "" {
		return issue
	}
	var count int
	if spec.WorkloadProbe == preflightKubernetesWatch {
		observation, err := client.ObserveWorkloads(ctx, provider.WorkloadObservation{})
		if err != nil {
			return preflightIssue(err)
		}
		count = len(observation.Items)
	} else {
		items, err := client.ReadWorkloads(ctx)
		if err != nil {
			return preflightIssue(err)
		}
		count = len(items)
	}
	observed := &kubernetesSitePreflightResult{GitVersion: spec.GitVersion, NamespaceCount: len(spec.Namespaces),
		WorkloadProbe: spec.WorkloadProbe, Workloads: count}
	if count >= *spec.MinimumWorkloads {
		var issue string
		observed.InventoryProbes, issue = probeSiteSnapshots(ctx, profile, scope, spec.InventoryProbes, beforeRead)
		if issue != "" {
			result.Kubernetes = observed
			return issue
		}
	}
	if issue := checkKubernetesSiteVersion(ctx, client, scope, spec.GitVersion); issue != "" {
		return issue
	}
	result.Objects, result.Pages, result.Completed = 1, 1, true
	result.Kubernetes = observed
	if count < *spec.MinimumWorkloads {
		return "minimum_workloads_not_met"
	}
	return ""
}

func checkKubernetesSiteVersion(ctx context.Context, client *kubernetes.Site, scope provider.Scope, expected string) string {
	page, err := client.Discover(ctx, scope, "")
	if err != nil {
		return preflightIssue(err)
	}
	if page.Validate("") != nil || len(page.Objects) != 1 || page.Objects[0].Cluster == nil {
		return string(provider.InvalidResponse)
	}
	if page.Objects[0].Cluster.Version != expected {
		return "cluster_version_mismatch"
	}
	return ""
}

func kubernetesSitePreflightVerified(spec *kubernetesSitePreflightSpec, observed *kubernetesSitePreflightResult) bool {
	if spec == nil {
		return observed == nil
	}
	return observed != nil && observed.GitVersion == spec.GitVersion && observed.NamespaceCount == len(spec.Namespaces) &&
		observed.WorkloadProbe == spec.WorkloadProbe && observed.Workloads >= *spec.MinimumWorkloads && observed.Workloads <= provider.MaxClusterWorkloads &&
		siteSnapshotProbesVerified(spec.InventoryProbes, observed.InventoryProbes)
}
