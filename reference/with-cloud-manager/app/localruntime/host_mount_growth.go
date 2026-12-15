package localruntime

import (
	"encoding/json"
	"fmt"
)

const (
	refreshPartitionCapacity = "refresh-partition-capacity"
	partitionRefreshed       = "partition_capacity_refreshed"
	growPartitionOnline      = "grow-partition-online"
	growPartition            = "grow-partition"
	partitionGrown           = "partition_grown"
	growMount                = "grow-filesystem"
	volumeGrown              = "volume_grown"
)

type mountGrowth struct {
	BeforeBytes int64 `json:"before_bytes"`
	TargetBytes int64 `json:"target_bytes"`
}

func (g mountGrowth) manifest() string {
	return fmt.Sprintf(`{"before_bytes":%d,"target_bytes":%d}`, g.BeforeBytes, g.TargetBytes)
}

func parseMountGrowth(raw string) (mountGrowth, bool) {
	var growth mountGrowth
	err := json.Unmarshal([]byte(raw), &growth)
	return growth, err == nil && raw == growth.manifest() &&
		growth.BeforeBytes >= 1024 && growth.BeforeBytes < growth.TargetBytes &&
		growth.BeforeBytes%512 == 0 && growth.TargetBytes%512 == 0 && hostValues(growth.TargetBytes)
}

func (p OperationPlan) validMountManifest() bool {
	if isPhysicalMembershipAction(p.Action) {
		_, valid := parsePhysicalMembershipManifest(p.Manifest)
		return valid
	}
	if p.Action == growMount || p.Action == growLogicalVolume || p.Action == growPhysicalVolume || isPartitionGrowthAction(p.Action) {
		growth, valid := parseMountGrowth(p.Manifest)
		return valid && (isPartitionGrowthAction(p.Action) || growth.BeforeBytes%1024 == 0 && growth.TargetBytes%1024 == 0)
	}
	return p.Manifest == mountReadOnly || p.Manifest == mountReadWrite
}

func (m HostMount) validGrowthPlan(name string) bool {
	switch m.Growth {
	case "", "unavailable", "full":
		return m.GrowthPlan == nil
	case "ready":
		p := m.GrowthPlan
		if p == nil || p.Kind != hostMountKind || !p.valid() || p.Target != name {
			return false
		}
		mountedWritable := m.State == "mounted" && m.Filesystem == "ext4" && m.ReadOnly != nil && !*m.ReadOnly
		switch p.Action {
		case growPartition:
			return m.State == "absent"
		case growPartitionOnline, refreshPartitionCapacity:
			return m.State == "absent" || mountedWritable
		case growPhysicalVolume:
			return mountedWritable
		case growMount, growLogicalVolume:
			return mountedWritable && m.Number == p.Source
		default:
			return false
		}
	default:
		return false
	}
}
