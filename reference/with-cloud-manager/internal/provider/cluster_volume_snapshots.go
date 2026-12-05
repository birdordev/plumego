package provider

import (
	"cmp"
	"context"
	"slices"
)

const MaxClusterVolumeSnapshots = 512

const (
	VolumeSnapshotPending           = "pending"
	VolumeSnapshotReady             = "ready"
	VolumeSnapshotError             = "error"
	VolumeSnapshotDeleting          = "deleting"
	VolumeSnapshotBindingUnverified = "binding_unverified"
)

type ClusterVolumeSnapshotReader interface {
	ReadClusterVolumeSnapshots(context.Context, Scope, string) ([]ClusterVolumeSnapshot, error)
}

type ClusterVolumeSnapshot struct {
	UID           string                 `json:"uid"`
	Namespace     string                 `json:"namespace"`
	Name          string                 `json:"name"`
	SnapshotClass string                 `json:"snapshot_class,omitempty"`
	SourceClaim   string                 `json:"source_claim,omitempty"`
	State         string                 `json:"state"`
	RestoreSize   string                 `json:"restore_size,omitempty"`
	Content       *VolumeSnapshotContent `json:"content,omitempty"`
}

type VolumeSnapshotContent struct {
	Name           string `json:"name"`
	Driver         string `json:"driver"`
	DeletionPolicy string `json:"deletion_policy"`
}

func NormalizeClusterVolumeSnapshots(items []ClusterVolumeSnapshot) error {
	invalid := &Failure{Kind: InvalidResponse}
	if items == nil || len(items) > MaxClusterVolumeSnapshots {
		return invalid
	}
	uids := make(map[string]struct{}, len(items))
	names := make(map[[2]string]struct{}, len(items))
	contents := make(map[string]struct{}, len(items))
	for _, item := range items {
		key := [2]string{item.Namespace, item.Name}
		_, duplicateUID := uids[item.UID]
		_, duplicateName := names[key]
		if duplicateUID || duplicateName || !item.valid() {
			return invalid
		}
		uids[item.UID], names[key] = struct{}{}, struct{}{}
		if item.Content != nil {
			if _, duplicateContent := contents[item.Content.Name]; duplicateContent {
				return invalid
			}
			contents[item.Content.Name] = struct{}{}
		}
	}
	slices.SortFunc(items, func(a, b ClusterVolumeSnapshot) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
	})
	return nil
}

func (s ClusterVolumeSnapshot) valid() bool {
	if !ValidWorkloadUID(s.UID) || !ValidWorkloadNamespace(s.Namespace) || !ValidWorkloadName(s.Name) ||
		(s.SnapshotClass != "" && !ValidWorkloadName(s.SnapshotClass)) || (s.SourceClaim != "" && !ValidWorkloadName(s.SourceClaim)) {
		return false
	}
	if s.RestoreSize != "" {
		if _, valid := parseKubernetesQuantity(s.RestoreSize); !valid {
			return false
		}
	}
	switch s.State {
	case VolumeSnapshotReady:
		if s.Content == nil {
			return false
		}
	case VolumeSnapshotBindingUnverified, VolumeSnapshotDeleting:
		if s.Content != nil {
			return false
		}
	case VolumeSnapshotPending, VolumeSnapshotError:
	default:
		return false
	}
	return s.Content == nil || ValidWorkloadName(s.Content.Name) && validStorageProvisioner(s.Content.Driver) &&
		(s.Content.DeletionPolicy == "Delete" || s.Content.DeletionPolicy == "Retain")
}
