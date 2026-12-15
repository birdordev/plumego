package localruntime

import (
	"encoding/json"
	"fmt"
)

const (
	createThinVolume  = "create-thin-volume"
	thinVolumeCreated = "thin_volume_created"
)

type managedThinVolume struct {
	Name      string `json:"name"`
	Pool      string `json:"pool"`
	PoolUUID  string `json:"pool_uuid"`
	SizeBytes int64  `json:"size_bytes"`
}

func (g managedVolumeGroup) validThinVolumes() bool {
	if len(g.ThinVolumes) == 0 {
		return true
	}
	if g.Desired != "present" || !lvmUUID.MatchString(g.UUID) || len(g.ThinVolumes) > maxHostTargets {
		return false
	}
	names := make(map[string]bool, len(g.ThinVolumes))
	for _, volume := range g.ThinVolumes {
		if !volume.manifest().valid() || !lvmUUID.MatchString(volume.PoolUUID) ||
			names[volume.Name] || volume.SizeBytes%g.ExtentBytes != 0 {
			return false
		}
		names[volume.Name] = true
	}
	for _, volume := range g.ThinVolumes {
		if names[volume.Pool] {
			return false
		}
	}
	return true
}

type thinVolumeManifest struct {
	Name      string `json:"name"`
	Pool      string `json:"pool"`
	SizeBytes int64  `json:"size_bytes"`
}

func (v managedThinVolume) manifest() thinVolumeManifest {
	return thinVolumeManifest{Name: v.Name, Pool: v.Pool, SizeBytes: v.SizeBytes}
}

func (m thinVolumeManifest) valid() bool {
	return validLabel.MatchString(m.Name) && validLabel.MatchString(m.Pool) && m.Name != m.Pool &&
		m.SizeBytes > 0 && hostValues(m.SizeBytes) && m.SizeBytes%(128<<10) == 0
}

func (m thinVolumeManifest) sealed() string {
	return fmt.Sprintf(`{"name":"%s","pool":"%s","size_bytes":%d}`, m.Name, m.Pool, m.SizeBytes)
}

func parseThinVolumeManifest(raw string) (thinVolumeManifest, bool) {
	var m thinVolumeManifest
	err := json.Unmarshal([]byte(raw), &m)
	return m, err == nil && m.valid() && m.sealed() == raw
}

type HostThinVolume struct {
	State     string         `json:"state"`
	Pool      string         `json:"pool"`
	SizeBytes int64          `json:"size_bytes"`
	Plan      *OperationPlan `json:"plan,omitempty"`
}

func (v HostThinVolume) valid(group, name string) bool {
	manifest := thinVolumeManifest{Name: name, Pool: v.Pool, SizeBytes: v.SizeBytes}
	if !manifest.valid() {
		return false
	}
	switch v.State {
	case "ready":
		p := v.Plan
		return p != nil && p.Kind == hostMountKind && p.Target == group &&
			p.Action == createThinVolume && p.Manifest == manifest.sealed() && p.valid()
	case "present", "blocked", "unavailable":
		return v.Plan == nil
	default:
		return false
	}
}
