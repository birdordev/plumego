package localruntime

import (
	"encoding/json"
	"fmt"
)

const (
	initializePhysicalVolume  = "initialize-physical-volume"
	physicalVolumeInitialized = "physical_volume_initialized"
	attachPhysicalVolume      = "attach-physical-volume"
	detachPhysicalVolume      = "detach-physical-volume"
	physicalVolumeAttached    = "physical_volume_attached"
	physicalVolumeDetached    = "physical_volume_detached"
)

type managedPhysicalMembership struct {
	Device     string `json:"device"`
	UUID       string `json:"uuid"`
	Desired    string `json:"desired"`
	Initialize bool   `json:"initialize,omitempty"`
}

func isPhysicalMembershipAction(action string) bool {
	return action == initializePhysicalVolume || action == attachPhysicalVolume || action == detachPhysicalVolume
}

func physicalMembershipManifest(bytes int64) string {
	return fmt.Sprintf(`{"device_bytes":%d}`, bytes)
}

func parsePhysicalMembershipManifest(raw string) (int64, bool) {
	var result struct {
		Bytes int64 `json:"device_bytes"`
	}
	err := json.Unmarshal([]byte(raw), &result)
	return result.Bytes, err == nil && raw == physicalMembershipManifest(result.Bytes) &&
		hostValues(result.Bytes) && result.Bytes >= 1024 && result.Bytes%512 == 0
}

func (m HostMount) validMembershipPlan(name string) bool {
	p := m.MembershipPlan
	switch m.Membership {
	case "", "unavailable":
		return p == nil
	case "uninitialized", "attached", "detached":
		return p == nil || p.Kind == hostMountKind && p.valid() && p.Target == name && m.State == "mounted" &&
			m.Filesystem == "ext4" && m.ReadOnly != nil && !*m.ReadOnly &&
			(p.Action == initializePhysicalVolume && m.Membership == "uninitialized" ||
				p.Action == attachPhysicalVolume && m.Membership == "detached" ||
				p.Action == detachPhysicalVolume && m.Membership == "attached")
	default:
		return false
	}
}
