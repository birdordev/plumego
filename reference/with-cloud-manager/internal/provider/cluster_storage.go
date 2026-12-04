package provider

import (
	"context"
	"slices"
	"strings"
)

const MaxClusterClaims = 512

type ClusterStorageReader interface {
	ReadClusterClaims(ctx context.Context, scope Scope, clusterID string) ([]ClusterClaim, error)
}

type ClusterClaim struct {
	UID              string       `json:"uid"`
	Namespace        string       `json:"namespace"`
	Name             string       `json:"name"`
	Phase            string       `json:"phase"`
	Deleting         bool         `json:"deleting"`
	StorageClass     string       `json:"storage_class,omitempty"`
	RequestedStorage string       `json:"requested_storage,omitempty"`
	Capacity         string       `json:"capacity,omitempty"`
	AccessModes      []string     `json:"access_modes,omitempty"`
	VolumeMode       string       `json:"volume_mode,omitempty"`
	Volume           *ClaimVolume `json:"volume,omitempty"`
}

type ClaimVolume struct {
	Name          string `json:"name"`
	NodeBound     bool   `json:"node_bound"`
	ReclaimPolicy string `json:"reclaim_policy,omitempty"`
}

func NormalizeClusterClaims(claims []ClusterClaim) error {
	invalid := &Failure{Kind: InvalidResponse}
	if claims == nil || len(claims) > MaxClusterClaims {
		return invalid
	}
	uids := make(map[string]struct{}, len(claims))
	names := make(map[[2]string]struct{}, len(claims))
	volumes := make(map[string]struct{}, len(claims))
	for index := range claims {
		item := &claims[index]
		name := [2]string{item.Namespace, item.Name}
		_, uidUsed := uids[item.UID]
		_, nameUsed := names[name]
		if uidUsed || nameUsed || !item.valid() {
			return invalid
		}
		uids[item.UID], names[name] = struct{}{}, struct{}{}
		if item.Volume != nil {
			if _, used := volumes[item.Volume.Name]; used {
				return invalid
			}
			volumes[item.Volume.Name] = struct{}{}
		}
		slices.Sort(item.AccessModes)
	}
	slices.SortFunc(claims, func(a, b ClusterClaim) int {
		if order := strings.Compare(a.Namespace, b.Namespace); order != 0 {
			return order
		}
		return strings.Compare(a.Name, b.Name)
	})
	return nil
}

func (c ClusterClaim) valid() bool {
	if !ValidWorkloadUID(c.UID) || !ValidWorkloadNamespace(c.Namespace) || !ValidWorkloadName(c.Name) ||
		(c.StorageClass != "" && !ValidWorkloadName(c.StorageClass)) ||
		(c.VolumeMode != "" && c.VolumeMode != "Filesystem" && c.VolumeMode != "Block") || len(c.AccessModes) > 4 {
		return false
	}
	switch c.Phase {
	case "Pending", "Bound", "Lost", "Unknown":
	default:
		return false
	}
	for _, value := range [...]string{c.RequestedStorage, c.Capacity} {
		if value != "" && (len(value) > 64 || !nodeQuantity.MatchString(value)) {
			return false
		}
	}
	for index, mode := range c.AccessModes {
		if slices.Contains(c.AccessModes[:index], mode) {
			return false
		}
		switch mode {
		case "ReadWriteOnce", "ReadOnlyMany", "ReadWriteMany", "ReadWriteOncePod":
		default:
			return false
		}
	}
	if c.Phase != "Bound" || c.Deleting {
		return c.Volume == nil
	}
	if c.Volume == nil || !ValidWorkloadName(c.Volume.Name) {
		return false
	}
	switch c.Volume.ReclaimPolicy {
	case "", "Delete", "Retain", "Recycle":
		return true
	default:
		return false
	}
}
