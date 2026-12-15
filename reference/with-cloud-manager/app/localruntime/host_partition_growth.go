package localruntime

import (
	"strings"

	"with-cloud-manager/internal/provider/redfish"
)

type managedPartitionGrowth struct {
	Disk      string `json:"disk"`
	TableUUID string `json:"table_uuid"`
	Online    bool   `json:"online,omitempty"`
}

func (config managedPartitionGrowth) valid() bool {
	return strings.HasPrefix(config.Disk, "/dev/") && cleanAbsolute(config.Disk) && len(config.Disk) <= 512 &&
		redfish.ValidUUID(config.TableUUID) && strings.ToLower(config.TableUUID) == config.TableUUID
}

func isPartitionGrowthAction(action string) bool {
	return action == growPartition || partitionOnlineAction(action)
}

func partitionOnlineAction(action string) bool {
	return action == growPartitionOnline || action == refreshPartitionCapacity
}
