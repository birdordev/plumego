package kubernetes

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"

	"with-cloud-manager/internal/provider"
)

const csiSnapshotVersion = "snapshot.storage.k8s.io/v1"

type siteVolumeSnapshotDocument struct {
	typeMeta
	Metadata persistentVolumeMeta `json:"metadata"`
	Spec     struct {
		Class  string `json:"volumeSnapshotClassName"`
		Source struct {
			Claim   *string `json:"persistentVolumeClaimName"`
			Content *string `json:"volumeSnapshotContentName"`
		} `json:"source"`
	} `json:"spec"`
	Status struct {
		Content     string              `json:"boundVolumeSnapshotContentName"`
		Ready       bool                `json:"readyToUse"`
		RestoreSize snapshotRestoreSize `json:"restoreSize"`
		Error       *struct{}           `json:"error"`
	} `json:"status"`
}

type snapshotRestoreSize string

func (s *snapshotRestoreSize) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*s = ""
		return nil
	}
	if len(data) != 0 && data[0] == '"' {
		var quantity string
		if err := json.Unmarshal(data, &quantity); err != nil {
			return err
		}
		*s = snapshotRestoreSize(strings.TrimPrefix(quantity, "+"))
		return nil
	}
	var size int64
	if err := json.Unmarshal(data, &size); err != nil {
		return err
	}
	*s = snapshotRestoreSize(strconv.FormatInt(size, 10))
	return nil
}

type siteVolumeSnapshotContentDocument struct {
	typeMeta
	Metadata persistentVolumeMeta `json:"metadata"`
	Spec     struct {
		Reference struct {
			APIVersion string `json:"apiVersion"`
			Kind       string `json:"kind"`
			Namespace  string `json:"namespace"`
			Name       string `json:"name"`
			UID        string `json:"uid"`
		} `json:"volumeSnapshotRef"`
		DeletionPolicy   string  `json:"deletionPolicy"`
		Driver           string  `json:"driver"`
		SourceVolumeMode *string `json:"sourceVolumeMode"`
		Source           struct {
			SnapshotHandle *string `json:"snapshotHandle"`
			VolumeHandle   *string `json:"volumeHandle"`
		} `json:"source"`
	} `json:"spec"`
	Status struct {
		Ready          bool      `json:"readyToUse"`
		SnapshotHandle string    `json:"snapshotHandle"`
		Error          *struct{} `json:"error"`
	} `json:"status"`
}

func (s *Site) ReadClusterVolumeSnapshots(ctx context.Context, scope provider.Scope, clusterID string) ([]provider.ClusterVolumeSnapshot, error) {
	if scope.Provider != provider.KubernetesSite || scope.Kind != provider.KubernetesCluster || scope.RemoteIdentity != s.Identity() ||
		scope.Region != s.site || clusterID != s.config.IdentityUID {
		return nil, &provider.Failure{Kind: provider.Unauthorized}
	}
	if err := s.checkIdentity(ctx); err != nil {
		return nil, err
	}
	budget := newObservationBudget()
	items := make([]provider.ClusterVolumeSnapshot, 0)
	for _, namespace := range s.config.Namespaces {
		documents, err := readSiteCollection[siteVolumeSnapshotDocument](ctx, s.Client, budget,
			"/apis/"+csiSnapshotVersion+"/namespaces/"+namespace+"/volumesnapshots", csiSnapshotVersion,
			"VolumeSnapshotList", make(url.Values), provider.MaxClusterVolumeSnapshots-len(items))
		if err != nil {
			return nil, err
		}
		for _, document := range documents {
			item, err := s.projectVolumeSnapshot(ctx, budget, namespace, document)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
	}
	if err := s.checkIdentity(ctx); err != nil {
		return nil, err
	}
	if err := provider.NormalizeClusterVolumeSnapshots(items); err != nil {
		return nil, err
	}
	return items, nil
}

func (s *Site) projectVolumeSnapshot(ctx context.Context, budget *observationBudget, namespace string,
	document siteVolumeSnapshotDocument,
) (provider.ClusterVolumeSnapshot, error) {
	invalid := &provider.Failure{Kind: provider.InvalidResponse}
	source := document.Spec.Source
	if !validSiteCollectionObject(document.typeMeta, document.Metadata.objectMeta, namespace, csiSnapshotVersion, "VolumeSnapshot") ||
		(source.Claim == nil) == (source.Content == nil) ||
		(source.Claim != nil && !provider.ValidWorkloadName(*source.Claim)) ||
		(source.Content != nil && !provider.ValidWorkloadName(*source.Content)) {
		return provider.ClusterVolumeSnapshot{}, invalid
	}
	item := provider.ClusterVolumeSnapshot{
		UID: document.Metadata.UID, Name: document.Metadata.Name, Namespace: namespace,
		SnapshotClass: document.Spec.Class, RestoreSize: string(document.Status.RestoreSize), State: provider.VolumeSnapshotPending,
	}
	if source.Claim != nil {
		item.SourceClaim = *source.Claim
	}
	if document.Metadata.DeletionTimestamp != "" {
		item.State = provider.VolumeSnapshotDeleting
		return item, nil
	}
	if document.Status.Error != nil {
		item.State = provider.VolumeSnapshotError
	}
	name := document.Status.Content
	if name == "" {
		if document.Status.Ready && document.Status.Error == nil {
			item.State = provider.VolumeSnapshotBindingUnverified
		}
		return item, nil
	}
	if !provider.ValidWorkloadName(name) {
		return provider.ClusterVolumeSnapshot{}, invalid
	}
	if source.Content != nil && name != *source.Content {
		item.State = provider.VolumeSnapshotBindingUnverified
		return item, nil
	}
	content, err := s.readVolumeSnapshotContent(ctx, name, budget)
	if provider.IsFailure(err, provider.Absent) {
		item.State = provider.VolumeSnapshotBindingUnverified
		return item, nil
	}
	if err != nil {
		return provider.ClusterVolumeSnapshot{}, err
	}
	if !content.boundTo(document) {
		item.State = provider.VolumeSnapshotBindingUnverified
		return item, nil
	}
	if content.Metadata.DeletionTimestamp != "" {
		item.State = provider.VolumeSnapshotDeleting
		return item, nil
	}
	item.Content = &provider.VolumeSnapshotContent{Name: name, Driver: content.Spec.Driver, DeletionPolicy: content.Spec.DeletionPolicy}
	switch {
	case content.Status.Error != nil:
		item.State = provider.VolumeSnapshotError
	case document.Status.Error == nil && document.Status.Ready && content.Status.Ready &&
		(content.Status.SnapshotHandle != "" || document.Spec.Source.Content != nil):
		item.State = provider.VolumeSnapshotReady
	}
	return item, nil
}

func (c *Client) readVolumeSnapshotContent(ctx context.Context, name string, budget *observationBudget) (siteVolumeSnapshotContentDocument, error) {
	var content siteVolumeSnapshotContentDocument
	if err := c.get(ctx, "/apis/"+csiSnapshotVersion+"/volumesnapshotcontents/"+name, nil, maxPageBytes, budget, &content); err != nil {
		return siteVolumeSnapshotContentDocument{}, err
	}
	if content.Version != csiSnapshotVersion || content.Kind != "VolumeSnapshotContent" ||
		!validSiteCollectionObject(content.typeMeta, content.Metadata.objectMeta, "", csiSnapshotVersion, "VolumeSnapshotContent") ||
		content.Metadata.Name != name {
		return siteVolumeSnapshotContentDocument{}, &provider.Failure{Kind: provider.InvalidResponse}
	}
	return content, nil
}

func (c siteVolumeSnapshotContentDocument) boundTo(snapshot siteVolumeSnapshotDocument) bool {
	ref, source := c.Spec.Reference, c.Spec.Source
	if ref.Namespace != snapshot.Metadata.Namespace || ref.Name != snapshot.Metadata.Name || ref.UID != snapshot.Metadata.UID ||
		(ref.APIVersion != "" && ref.APIVersion != csiSnapshotVersion) || (ref.Kind != "" && ref.Kind != "VolumeSnapshot") {
		return false
	}
	if snapshot.Spec.Source.Claim != nil {
		return source.SnapshotHandle == nil && source.VolumeHandle != nil && *source.VolumeHandle != ""
	}
	return source.VolumeHandle == nil && source.SnapshotHandle != nil && *source.SnapshotHandle != "" &&
		(c.Status.SnapshotHandle == "" || c.Status.SnapshotHandle == *source.SnapshotHandle)
}
