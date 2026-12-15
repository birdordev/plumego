//go:build !linux

package localruntime

import "context"

func publishHostMountPlans(context.Context, linuxHostSource, *HostStorage) {}

func runHostMountOperation(context.Context, collectorConfig, Operation, bool, operationGate) (string, bool, error) {
	return "", false, operationError("host_mount_platform", ErrConflict)
}

func publishHostVolumeGroupPlans(context.Context, linuxHostSource, *HostStorage) {}
