package kubernetes

import (
	"context"
	"crypto/sha256"

	"with-cloud-manager/internal/provider"
)

type ApplicationRestoreSource struct {
	Name         string
	UID          string
	StorageClass string
	Size         string
}

type ApplicationRestoreBinding struct {
	ContentUID      string
	StorageClassUID string
	Driver          string
	RestoreBytes    int64
	SnapshotDigest  [sha256.Size]byte
}

func (c *Client) ReadApplicationRestoreBinding(ctx context.Context, namespace string, source ApplicationRestoreSource) (ApplicationRestoreBinding, error) {
	invalid := &provider.Failure{Kind: provider.PreconditionFailed}
	if !provider.ValidWorkloadName(source.Name) || !provider.ValidWorkloadUID(source.UID) || !provider.ValidWorkloadName(source.StorageClass) {
		return ApplicationRestoreBinding{}, invalid
	}
	if err := c.applicationScope(ctx, namespace); err != nil {
		return ApplicationRestoreBinding{}, err
	}
	var snapshot siteVolumeSnapshotDocument
	path := "/apis/" + csiSnapshotVersion + "/namespaces/" + namespace + "/volumesnapshots/" + source.Name
	if err := c.get(ctx, path, nil, maxPageBytes, nil, &snapshot); err != nil {
		return ApplicationRestoreBinding{}, err
	}
	size := provider.KubernetesQuantityUnits(string(snapshot.Status.RestoreSize), 1)
	if snapshot.Version != csiSnapshotVersion || snapshot.Kind != "VolumeSnapshot" ||
		!snapshot.Metadata.valid(namespace, source.Name) || snapshot.Metadata.UID != source.UID ||
		!snapshot.Status.Ready || snapshot.Status.Error != nil || !provider.ValidWorkloadName(snapshot.Status.Content) ||
		size <= 0 || size > provider.KubernetesQuantityUnits(source.Size, 1) {
		return ApplicationRestoreBinding{}, invalid
	}
	content, err := c.readVolumeSnapshotContent(ctx, snapshot.Status.Content, nil)
	if err != nil {
		return ApplicationRestoreBinding{}, err
	}
	handle, ok := verifiedApplicationSnapshotHandle(snapshot, content)
	if !ok {
		return ApplicationRestoreBinding{}, invalid
	}
	var class siteStorageClassDocument
	if err := c.get(ctx, "/apis/"+siteStorageClassVersion+"/storageclasses/"+source.StorageClass, nil, maxPageBytes, nil, &class); err != nil {
		return ApplicationRestoreBinding{}, err
	}
	if class.Version != siteStorageClassVersion || class.Kind != "StorageClass" ||
		!validSiteCollectionObject(class.typeMeta, class.Metadata.objectMeta, "", siteStorageClassVersion, "StorageClass") ||
		class.Metadata.Name != source.StorageClass || class.Provisioner == "" || class.Provisioner != content.Spec.Driver {
		return ApplicationRestoreBinding{}, invalid
	}
	return ApplicationRestoreBinding{ContentUID: content.Metadata.UID, StorageClassUID: class.Metadata.UID, Driver: class.Provisioner,
		RestoreBytes: size, SnapshotDigest: sha256.Sum256([]byte(handle))}, nil
}

func verifiedApplicationSnapshotHandle(snapshot siteVolumeSnapshotDocument, content siteVolumeSnapshotContentDocument) (string, bool) {
	source := snapshot.Spec.Source
	if (source.Claim == nil) == (source.Content == nil) ||
		(source.Content != nil && *source.Content != content.Metadata.Name) ||
		!content.boundTo(snapshot) || !content.Metadata.valid("", snapshot.Status.Content) ||
		!content.Status.Ready || content.Status.Error != nil ||
		(content.Spec.SourceVolumeMode != nil && *content.Spec.SourceVolumeMode != "Filesystem") {
		return "", false
	}
	if source.Content != nil {
		return *content.Spec.Source.SnapshotHandle, true
	}
	return content.Status.SnapshotHandle, content.Status.SnapshotHandle != ""
}
