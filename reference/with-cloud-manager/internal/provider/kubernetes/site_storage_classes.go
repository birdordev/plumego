package kubernetes

import (
	"context"
	"net/url"

	"with-cloud-manager/internal/provider"
)

const siteStorageClassVersion = "storage.k8s.io/v1"

type siteStorageClassDocument struct {
	typeMeta
	Metadata struct {
		objectMeta
		Annotations struct {
			Default       string `json:"storageclass.kubernetes.io/is-default-class"`
			LegacyDefault string `json:"storageclass.beta.kubernetes.io/is-default-class"`
		} `json:"annotations"`
	} `json:"metadata"`
	Provisioner       string     `json:"provisioner"`
	ReclaimPolicy     *string    `json:"reclaimPolicy"`
	VolumeBindingMode *string    `json:"volumeBindingMode"`
	AllowExpansion    bool       `json:"allowVolumeExpansion"`
	AllowedTopologies []struct{} `json:"allowedTopologies"`
}

func (s *Site) ReadClusterStorageClasses(ctx context.Context, scope provider.Scope, clusterID string) ([]provider.ClusterStorageClass, error) {
	if scope.Provider != provider.KubernetesSite || scope.Kind != provider.KubernetesCluster || scope.RemoteIdentity != s.Identity() ||
		scope.Region != s.site || clusterID != s.config.IdentityUID {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	if err := s.checkIdentity(ctx); err != nil {
		return nil, err
	}
	documents, err := readSiteCollection[siteStorageClassDocument](ctx, s.Client, newObservationBudget(),
		"/apis/"+siteStorageClassVersion+"/storageclasses", siteStorageClassVersion, "StorageClassList", make(url.Values), provider.MaxClusterStorageClasses)
	if err != nil {
		return nil, err
	}
	items := make([]provider.ClusterStorageClass, 0, len(documents))
	for _, document := range documents {
		if !validSiteCollectionObject(document.typeMeta, document.Metadata.objectMeta, "", siteStorageClassVersion, "StorageClass") {
			return nil, &provider.Failure{Kind: provider.InvalidResponse}
		}
		item := provider.ClusterStorageClass{
			UID: document.Metadata.UID, Name: document.Metadata.Name, Provisioner: document.Provisioner,
			ReclaimPolicy: "Delete", VolumeBindingMode: "Immediate",
			Default:        document.Metadata.Annotations.Default == "true" || document.Metadata.Annotations.LegacyDefault == "true",
			AllowExpansion: document.AllowExpansion, TopologyLimited: len(document.AllowedTopologies) > 0,
		}
		if document.ReclaimPolicy != nil {
			item.ReclaimPolicy = *document.ReclaimPolicy
			if item.ReclaimPolicy == "" {
				item.ReclaimPolicy = "unspecified"
			}
		}
		if document.VolumeBindingMode != nil {
			item.VolumeBindingMode = *document.VolumeBindingMode
		}
		items = append(items, item)
	}
	if err := s.checkIdentity(ctx); err != nil {
		return nil, err
	}
	if err := provider.NormalizeClusterStorageClasses(items); err != nil {
		return nil, err
	}
	return items, nil
}
