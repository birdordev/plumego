package localruntime

import (
	"regexp"
	"strings"
)

const (
	growPhysicalVolume        = "grow-physical-volume"
	physicalVolumeGrown       = "physical_volume_grown"
	growLogicalVolume         = "grow-logical-volume"
	logicalVolumeGrown        = "logical_volume_grown"
	maxLogicalPhysicalDevices = 8
)

var lvmUUID = regexp.MustCompile(`^[A-Za-z0-9]{6}(?:-[A-Za-z0-9]{4}){5}-[A-Za-z0-9]{6}$`)

type managedLogicalGrowth struct {
	Group           string                     `json:"group"`
	GroupUUID       string                     `json:"group_uuid"`
	Volume          string                     `json:"volume"`
	VolumeUUID      string                     `json:"volume_uuid"`
	PhysicalDevices []string                   `json:"physical_devices"`
	Membership      *managedPhysicalMembership `json:"physical_membership,omitempty"`
	PhysicalGrowth  *managedPhysicalGrowth     `json:"physical_growth,omitempty"`
	TargetBytes     int64                      `json:"target_bytes"`
	Executable      string                     `json:"executable,omitempty"`
}

func (c managedLogicalGrowth) valid() bool {
	if !validLabel.MatchString(c.Group) || !validLabel.MatchString(c.Volume) ||
		!lvmUUID.MatchString(c.GroupUUID) || !lvmUUID.MatchString(c.VolumeUUID) ||
		c.TargetBytes < 1024 || c.TargetBytes%1024 != 0 || !hostValues(c.TargetBytes) ||
		c.Executable != "" && (!cleanAbsolute(c.Executable) || len(c.Executable) > 512) ||
		len(c.PhysicalDevices) == 0 || len(c.PhysicalDevices) > maxLogicalPhysicalDevices {
		return false
	}
	seen := make(map[string]bool, len(c.PhysicalDevices))
	for _, device := range c.PhysicalDevices {
		if !strings.HasPrefix(device, "/dev/") || !cleanAbsolute(device) || len(device) > 512 ||
			strings.ContainsAny(device, ", \n\r\t") || seen[device] {
			return false
		}
		seen[device] = true
	}
	if c.PhysicalGrowth != nil && (!seen[c.PhysicalGrowth.Device] || !lvmUUID.MatchString(c.PhysicalGrowth.UUID)) {
		return false
	}
	return c.Membership == nil || len(seen) > 1 && seen[c.Membership.Device] &&
		lvmUUID.MatchString(c.Membership.UUID) && c.Membership.validInitialization() && (c.Membership.Desired == "attached" || c.Membership.Desired == "detached")
}

type managedPhysicalGrowth struct {
	Device string `json:"device"`
	UUID   string `json:"uuid"`
}

func (m managedPhysicalMembership) validInitialization() bool {
	return !m.Initialize || m.Desired == "attached" && strings.HasPrefix(m.Device, "/dev/disk/by-id/") &&
		validLabel.MatchString(strings.TrimPrefix(m.Device, "/dev/disk/by-id/"))
}
