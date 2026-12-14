//go:build !linux

package localruntime

import "context"

func publishProcessTerminationPlans(context.Context, linuxHostSource, *HostProcessSnapshot) {}

func runHostProcessTermination(context.Context, collectorConfig, Operation, bool, operationGate) (string, bool, error) {
	return "", false, operationError("host_process_platform", ErrConflict)
}
