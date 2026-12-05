package controller

import (
	"strings"

	"with-cloud-manager/internal/provider"
)

func supportsScheduleScope(binding scheduleAccountBinding, kind provider.Kind, region, target string) bool {
	switch binding.provider {
	case provider.KubernetesSite:
		if kind != provider.KubernetesCluster && !isSiteClusterObservationSchedule(kind) && kind != WorkloadScheduleKind && kind != WorkloadWatchScheduleKind {
			return false
		}
		if binding.remoteIdentity == "" {
			return false
		}
		site, anchor, ok := provider.KubernetesSiteCoordinates(binding.remoteIdentity)
		return ok && region == site && (kind == provider.KubernetesCluster || target == anchor)
	case provider.Redfish:
		if kind == provider.Region {
			return true
		}
		site := strings.Split(binding.remoteIdentity, ":")
		return kind == provider.BareMetal && len(site) == 3 && site[0] == provider.Redfish && region == site[2]
	default:
		return kind != provider.BareMetal && !isSiteClusterObservationSchedule(kind)
	}
}

func isSiteClusterObservationSchedule(kind provider.Kind) bool {
	switch kind {
	case NodeScheduleKind, ClaimScheduleKind, ServiceScheduleKind, IngressScheduleKind, NamespacePolicyScheduleKind, WorkloadPolicyScheduleKind, NetworkPolicyScheduleKind, StorageClassScheduleKind, VolumeSnapshotScheduleKind:
		return true
	default:
		return false
	}
}
