package kubernetes

import (
	"bytes"
	"context"
	"encoding/json"

	"with-cloud-manager/internal/provider"
)

type persistentVolumeMeta struct {
	objectMeta
	DeletionTimestamp string `json:"deletionTimestamp"`
}

type persistentVolumeDocument struct {
	typeMeta
	Metadata persistentVolumeMeta `json:"metadata"`
	Spec     struct {
		ClaimRef *struct {
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
			UID       string `json:"uid"`
		} `json:"claimRef"`
		ReclaimPolicy string          `json:"persistentVolumeReclaimPolicy"`
		Local         json.RawMessage `json:"local"`
		HostPath      json.RawMessage `json:"hostPath"`
		Affinity      json.RawMessage `json:"nodeAffinity"`
		NFS           *struct {
			Server string `json:"server"`
			Path   string `json:"path"`
		} `json:"nfs"`
		CSI *struct {
			Driver string `json:"driver"`
			Handle string `json:"volumeHandle"`
		} `json:"csi"`
	} `json:"spec"`
	Status struct {
		Phase string `json:"phase"`
	} `json:"status"`
}

func (m persistentVolumeMeta) valid(namespace, name string) bool {
	return m.Namespace == namespace && m.Name == name && m.DeletionTimestamp == "" &&
		provider.ValidWorkloadUID(m.UID) && validResourceVersion(m.ResourceVersion)
}

func storageFieldPresent(value json.RawMessage) bool {
	return len(value) != 0 && !bytes.Equal(value, []byte("null"))
}

func (s *Site) readBoundPersistentVolume(ctx context.Context, budget *observationBudget, claim objectMeta, volumeName string) (persistentVolumeDocument, error) {
	var volume persistentVolumeDocument
	if err := s.get(ctx, "/api/v1/persistentvolumes/"+volumeName, nil, maxPageBytes, budget, &volume); err != nil {
		return persistentVolumeDocument{}, err
	}
	ref := volume.Spec.ClaimRef
	if volume.Version != "v1" || volume.Kind != "PersistentVolume" || !volume.Metadata.valid("", volumeName) ||
		volume.Status.Phase != "Bound" || ref == nil || ref.Namespace != claim.Namespace || ref.Name != claim.Name || ref.UID != claim.UID {
		return persistentVolumeDocument{}, &provider.Failure{Kind: provider.PreconditionFailed}
	}
	return volume, nil
}

func (v persistentVolumeDocument) nodeBound() bool {
	return storageFieldPresent(v.Spec.Local) || storageFieldPresent(v.Spec.HostPath) || storageFieldPresent(v.Spec.Affinity)
}
