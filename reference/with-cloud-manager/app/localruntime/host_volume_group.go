package localruntime

import (
	"encoding/json"
	"fmt"
	"strings"
)

const (
	createVolumeGroup  = "create-volume-group"
	retireVolumeGroup  = "retire-volume-group"
	volumeGroupCreated = "volume_group_created"
	volumeGroupRetired = "volume_group_retired"
)

type managedVolumeGroup struct {
	Name              string                     `json:"name"`
	UUID              string                     `json:"uuid,omitempty"`
	Desired           string                     `json:"desired"`
	ExtentBytes       int64                      `json:"extent_bytes"`
	Devices           []volumeGroupDevice        `json:"devices"`
	ThinPools         []managedThinPool          `json:"thin_pools,omitempty"`
	CrossPoolRestores []managedCrossPoolRestore  `json:"cross_pool_restores,omitempty"`
	SnapshotRetention []managedSnapshotRetention `json:"thin_snapshot_retention,omitempty"`
	ThinSnapshots     []managedThinSnapshot      `json:"thin_snapshots,omitempty"`
	ThinVolumes       []managedThinVolume        `json:"thin_volumes,omitempty"`
	Executable        string                     `json:"executable,omitempty"`
}

type volumeGroupDevice struct {
	Path string `json:"path"`
	UUID string `json:"uuid"`
}

func (s linuxHostSource) validVolumeGroups() bool {
	if len(s.ManagedVolumeGroups) > maxHostTargets {
		return false
	}
	names, devices, ids := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, group := range s.ManagedVolumeGroups {
		if names[group.Name] || !group.valid() {
			return false
		}
		names[group.Name] = true
		for _, device := range group.Devices {
			if devices[device.Path] || ids[device.UUID] {
				return false
			}
			devices[device.Path], ids[device.UUID] = true, true
		}
	}
	for _, group := range s.ManagedVolumeGroups {
		for _, restore := range group.CrossPoolRestores {
			if restore.SourceGroup != "" {
				if _, valid := s.crossPoolSourceProfile(restore); !valid {
					return false
				}
			}
		}
	}
	return true
}

func (s linuxHostSource) crossPoolSourceProfile(restore managedCrossPoolRestore) (managedVolumeGroup, bool) {
	source, found := s.volumeGroup(restore.SourceGroup)
	return source, found && source.Desired == "present" && source.UUID == restore.SourceGroupUUID &&
		source.valid() && source.permitsCrossPoolSource(restore)
}

func (s linuxHostSource) volumeGroup(name string) (managedVolumeGroup, bool) {
	for _, group := range s.ManagedVolumeGroups {
		if group.Name == name {
			return group, true
		}
	}
	return managedVolumeGroup{}, false
}

func (g managedVolumeGroup) valid() bool {
	if !validLabel.MatchString(g.Name) || !validVolumeGroupExtent(g.ExtentBytes) ||
		(g.Desired != "present" || g.UUID != "" && !lvmUUID.MatchString(g.UUID)) &&
			(g.Desired != "absent" || !lvmUUID.MatchString(g.UUID)) ||
		len(g.Devices) < 1 || len(g.Devices) > maxLogicalPhysicalDevices || !g.validThinVolumes() || !g.validThinPools() || !g.validThinSnapshots() || !g.validSnapshotRetention() || !g.validCrossPoolRestores() ||
		g.Executable != "" && (!cleanAbsolute(g.Executable) || len(g.Executable) > 512) {
		return false
	}
	for _, device := range g.Devices {
		if !strings.HasPrefix(device.Path, "/dev/") || !cleanAbsolute(device.Path) || len(device.Path) > 512 ||
			strings.ContainsAny(device.Path, ", \n\r\t") || !lvmUUID.MatchString(device.UUID) {
			return false
		}
	}
	return true
}

func validVolumeGroupExtent(bytes int64) bool {
	return bytes >= 128<<10 && bytes <= 1<<30 && bytes&(bytes-1) == 0
}

type HostVolumeGroup struct {
	State             string                           `json:"state"`
	Plan              *OperationPlan                   `json:"plan,omitempty"`
	ThinPools         map[string]HostThinPool          `json:"thin_pools,omitempty"`
	CrossPoolRestores map[string]HostCrossPoolRestore  `json:"cross_pool_restores,omitempty"`
	SnapshotRetention map[string]HostSnapshotRetention `json:"thin_snapshot_retention,omitempty"`
	ThinSnapshots     map[string]HostThinSnapshot      `json:"thin_snapshots,omitempty"`
	ThinVolumes       map[string]HostThinVolume        `json:"thin_volumes,omitempty"`
}

func (g HostVolumeGroup) valid(name string) bool {
	if len(g.ThinPools) > maxHostTargets || len(g.ThinVolumes) > maxHostTargets || len(g.ThinSnapshots) > maxHostTargets || len(g.SnapshotRetention) > maxHostTargets || len(g.CrossPoolRestores) > maxHostTargets ||
		len(g.ThinVolumes)+len(g.ThinPools)+len(g.ThinSnapshots)+len(g.SnapshotRetention)+len(g.CrossPoolRestores) > 0 && g.State != "present" && g.State != "in-use" && g.State != "unavailable" {
		return false
	}
	for pool, detail := range g.ThinPools {
		if !detail.valid(name, pool) || g.State == "unavailable" && detail.Plan != nil {
			return false
		}
	}
	for target, restore := range g.CrossPoolRestores {
		if !restore.valid(name, target) || g.State == "unavailable" && restore.Plan != nil {
			return false
		}
	}
	for snapshot, detail := range g.SnapshotRetention {
		if !detail.valid(name, snapshot) || g.State == "unavailable" && detail.Plan != nil {
			return false
		}
	}
	for snapshot, detail := range g.ThinSnapshots {
		if !detail.valid(name, snapshot) || g.State == "unavailable" && detail.Plan != nil {
			return false
		}
	}
	for volume, detail := range g.ThinVolumes {
		if !detail.valid(name, volume) || g.State == "unavailable" && detail.Plan != nil {
			return false
		}
	}
	p := g.Plan
	switch g.State {
	case "unavailable", "in-use":
		return p == nil
	case "present", "absent":
		return p == nil || p.Kind == hostMountKind && p.Target == name && p.valid() &&
			(p.Action == createVolumeGroup && g.State == "absent" || p.Action == retireVolumeGroup && g.State == "present")
	}
	return false
}

func isVolumeGroupAction(action string) bool {
	return action == createVolumeGroup || action == retireVolumeGroup
}

type volumeGroupManifest struct {
	DeviceCount int   `json:"device_count"`
	DeviceBytes int64 `json:"device_bytes"`
	ExtentBytes int64 `json:"extent_bytes"`
}

func (m volumeGroupManifest) sealed() string {
	return fmt.Sprintf(`{"device_count":%d,"device_bytes":%d,"extent_bytes":%d}`, m.DeviceCount, m.DeviceBytes, m.ExtentBytes)
}

func parseVolumeGroupManifest(raw string) (volumeGroupManifest, bool) {
	var m volumeGroupManifest
	err := json.Unmarshal([]byte(raw), &m)
	return m, err == nil && raw == m.sealed() && m.DeviceCount >= 1 && m.DeviceCount <= maxLogicalPhysicalDevices &&
		m.DeviceBytes > 0 && hostValues(m.DeviceBytes) && m.DeviceBytes%512 == 0 && validVolumeGroupExtent(m.ExtentBytes)
}
