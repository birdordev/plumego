package cloud

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

type snapshotCountReader func(context.Context, *kubernetes.Site, provider.Scope, string) (int, error)

type siteSnapshotReader struct {
	path       string
	maxObjects int
	count      snapshotCountReader
}

func siteSnapshotCount[T any](read func(*kubernetes.Site, context.Context, provider.Scope, string) ([]T, error)) snapshotCountReader {
	return func(ctx context.Context, site *kubernetes.Site, scope provider.Scope, target string) (int, error) {
		items, err := read(site, ctx, scope, target)
		return len(items), err
	}
}

func (profile KubernetesSiteProfile) snapshotReader(kind provider.Kind) siteSnapshotReader {
	switch kind {
	case controller.NodeScheduleKind:
		return siteSnapshotReader{profile.NodeReader, provider.MaxClusterNodes, siteSnapshotCount((*kubernetes.Site).ReadClusterNodes)}
	case controller.VolumeSnapshotScheduleKind:
		return siteSnapshotReader{profile.VolumeSnapshotReader, provider.MaxClusterVolumeSnapshots, siteSnapshotCount((*kubernetes.Site).ReadClusterVolumeSnapshots)}
	case controller.StorageClassScheduleKind:
		return siteSnapshotReader{profile.StorageClassReader, provider.MaxClusterStorageClasses, siteSnapshotCount((*kubernetes.Site).ReadClusterStorageClasses)}
	case controller.ClaimScheduleKind:
		return siteSnapshotReader{profile.StorageReader, provider.MaxClusterClaims, siteSnapshotCount((*kubernetes.Site).ReadClusterClaims)}
	case controller.ServiceScheduleKind:
		return siteSnapshotReader{profile.ServiceReader, provider.MaxClusterServices, siteSnapshotCount((*kubernetes.Site).ReadClusterServices)}
	case controller.IngressScheduleKind:
		return siteSnapshotReader{profile.IngressReader, provider.MaxClusterIngresses, siteSnapshotCount((*kubernetes.Site).ReadClusterIngresses)}
	case controller.NamespacePolicyScheduleKind:
		return siteSnapshotReader{profile.NamespacePolicyReader, provider.MaxClusterNamespacePolicies, siteSnapshotCount((*kubernetes.Site).ReadClusterNamespacePolicies)}
	case controller.WorkloadPolicyScheduleKind:
		return siteSnapshotReader{profile.WorkloadPolicyReader, provider.MaxClusterWorkloadPolicies, siteSnapshotCount((*kubernetes.Site).ReadClusterWorkloadPolicies)}
	case controller.NetworkPolicyScheduleKind:
		return siteSnapshotReader{profile.NetworkPolicyReader, provider.MaxClusterNetworkPolicies, siteSnapshotCount((*kubernetes.Site).ReadClusterNetworkPolicies)}
	default:
		return siteSnapshotReader{}
	}
}

func KubernetesSiteSnapshotLimit(kind provider.Kind) int {
	return (KubernetesSiteProfile{}).snapshotReader(kind).maxObjects
}

func ProbeKubernetesSiteSnapshot(ctx context.Context, profile KubernetesSiteProfile, scope provider.Scope, kind provider.Kind,
	beforeRead func(context.Context, bool) error,
) (int, error) {
	reader := profile.snapshotReader(kind)
	config, err := loadIndependentSiteReader(profile, reader.path)
	if err != nil {
		return 0, err
	}
	client, err := kubernetes.NewSiteWithReadBudget(config, profile.Site, profile.Name, beforeRead)
	if err != nil {
		return 0, err
	}
	defer client.CloseIdleConnections()
	return reader.count(ctx, client, scope, profile.IdentityUID)
}

func connectScheduledSiteSnapshotReader(ctx context.Context, db *sql.DB, task controller.Task, path string) (*kubernetes.Site, error) {
	profile, err := loadScheduledKubernetesSite(ctx, db, task, path)
	if err != nil {
		return nil, err
	}
	if task.TargetID != profile.IdentityUID {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	config, err := loadIndependentSiteReader(profile, profile.snapshotReader(provider.Kind(task.ScheduleKind)).path)
	if err != nil {
		return nil, err
	}
	return scheduledKubernetesSite(db, task, profile, config)
}
