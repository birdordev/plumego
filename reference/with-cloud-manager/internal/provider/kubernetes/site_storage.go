package kubernetes

import (
	"context"
	"net/url"

	"with-cloud-manager/internal/provider"
)

type claimCapacity struct {
	Storage string `json:"storage"`
}

type siteClaimDocument struct {
	typeMeta
	Metadata persistentVolumeMeta `json:"metadata"`
	Spec     struct {
		StorageClass string   `json:"storageClassName"`
		VolumeName   string   `json:"volumeName"`
		VolumeMode   string   `json:"volumeMode"`
		AccessModes  []string `json:"accessModes"`
		Resources    struct {
			Requests claimCapacity `json:"requests"`
		} `json:"resources"`
	} `json:"spec"`
	Status struct {
		Phase    string        `json:"phase"`
		Capacity claimCapacity `json:"capacity"`
	} `json:"status"`
}

func (s *Site) ReadClusterClaims(ctx context.Context, scope provider.Scope, clusterID string) ([]provider.ClusterClaim, error) {
	if scope.Provider != provider.KubernetesSite || scope.Kind != provider.KubernetesCluster ||
		scope.RemoteIdentity != s.Identity() || scope.Region != s.site || clusterID != s.config.IdentityUID {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	if err := s.checkIdentity(ctx); err != nil {
		return nil, err
	}
	budget := newObservationBudget()
	items := make([]provider.ClusterClaim, 0)
	for _, namespace := range s.config.Namespaces {
		documents, err := readSiteCollection[siteClaimDocument](ctx, s.Client, budget, "/api/v1/namespaces/"+namespace+"/persistentvolumeclaims",
			"v1", "PersistentVolumeClaimList", make(url.Values), provider.MaxClusterClaims-len(items))
		if err != nil {
			return nil, err
		}
		for _, document := range documents {
			item, err := s.projectClusterClaim(ctx, budget, namespace, document)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
	}
	if err := s.checkIdentity(ctx); err != nil {
		return nil, err
	}
	if err := provider.NormalizeClusterClaims(items); err != nil {
		return nil, err
	}
	return items, nil
}

func (s *Site) projectClusterClaim(ctx context.Context, budget *observationBudget, namespace string, document siteClaimDocument) (provider.ClusterClaim, error) {
	meta := document.Metadata
	if meta.Namespace != namespace || !provider.ValidWorkloadName(meta.Name) || !provider.ValidWorkloadUID(meta.UID) ||
		!validResourceVersion(meta.ResourceVersion) || (document.Version != "" && document.Version != "v1") ||
		(document.Kind != "" && document.Kind != "PersistentVolumeClaim") {
		return provider.ClusterClaim{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	item := provider.ClusterClaim{
		UID: meta.UID, Name: meta.Name, Namespace: meta.Namespace, Deleting: meta.DeletionTimestamp != "",
		Phase: document.Status.Phase, StorageClass: document.Spec.StorageClass, VolumeMode: document.Spec.VolumeMode,
		RequestedStorage: document.Spec.Resources.Requests.Storage, Capacity: document.Status.Capacity.Storage,
		AccessModes: document.Spec.AccessModes,
	}
	if item.Phase == "" {
		item.Phase = "Unknown"
	}
	if item.Phase != "Bound" || item.Deleting {
		return item, nil
	}
	if !provider.ValidWorkloadName(document.Spec.VolumeName) {
		return provider.ClusterClaim{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	volume, err := s.readBoundPersistentVolume(ctx, budget, meta.objectMeta, document.Spec.VolumeName)
	if err != nil {
		return provider.ClusterClaim{}, err
	}
	item.Volume = &provider.ClaimVolume{Name: volume.Metadata.Name, NodeBound: volume.nodeBound(), ReclaimPolicy: volume.Spec.ReclaimPolicy}
	return item, nil
}
