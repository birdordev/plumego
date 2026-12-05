package provider

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"
)

const MaxClusterStorageClasses = 512

type ClusterStorageClassReader interface {
	ReadClusterStorageClasses(context.Context, Scope, string) ([]ClusterStorageClass, error)
}

type ClusterStorageClass struct {
	UID               string `json:"uid"`
	Name              string `json:"name"`
	Provisioner       string `json:"provisioner"`
	ReclaimPolicy     string `json:"reclaim_policy"`
	VolumeBindingMode string `json:"volume_binding_mode"`
	Default           bool   `json:"default"`
	AllowExpansion    bool   `json:"allow_expansion"`
	TopologyLimited   bool   `json:"topology_limited"`
}

var storageProvisionerName = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9_.-]{0,61}[A-Za-z0-9])?$`)

func NormalizeClusterStorageClasses(items []ClusterStorageClass) error {
	invalid := &Failure{Kind: InvalidResponse}
	if items == nil || len(items) > MaxClusterStorageClasses {
		return invalid
	}
	uids := make(map[string]struct{}, len(items))
	names := make(map[string]struct{}, len(items))
	for _, item := range items {
		_, duplicateUID := uids[item.UID]
		_, duplicateName := names[item.Name]
		if duplicateUID || duplicateName || !ValidWorkloadUID(item.UID) || !ValidWorkloadName(item.Name) ||
			!validStorageProvisioner(item.Provisioner) || !validStorageClassReclaimPolicy(item.ReclaimPolicy) ||
			(item.VolumeBindingMode != "Immediate" && item.VolumeBindingMode != "WaitForFirstConsumer") {
			return invalid
		}
		uids[item.UID], names[item.Name] = struct{}{}, struct{}{}
	}
	slices.SortFunc(items, func(a, b ClusterStorageClass) int { return cmp.Compare(a.Name, b.Name) })
	return nil
}

func validStorageProvisioner(provisioner string) bool {
	domain, name, qualified := strings.Cut(provisioner, "/")
	if !qualified {
		return storageProvisionerName.MatchString(provisioner)
	}
	return ValidWorkloadName(strings.ToLower(domain)) && storageProvisionerName.MatchString(name)
}

func validStorageClassReclaimPolicy(policy string) bool {
	return policy == "Delete" || policy == "Retain" || policy == "unspecified"
}
