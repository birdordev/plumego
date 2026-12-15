package localruntime

import (
	"encoding/json"
	"fmt"
)

const (
	restoreThinCrossPool  = "restore-thin-cross-pool"
	thinCrossPoolRestored = "thin_cross_pool_restored"
)

type managedCrossPoolRestore struct {
	Name           string `json:"name"`
	Source         string `json:"source"`
	SourceUUID     string `json:"source_uuid"`
	SourcePool     string `json:"source_pool"`
	SourcePoolUUID string `json:"source_pool_uuid"`
	TargetPool     string `json:"target_pool"`
	TargetPoolUUID string `json:"target_pool_uuid"`
}

func (r managedCrossPoolRestore) valid() bool {
	return validLabel.MatchString(r.Name) && validLabel.MatchString(r.Source) &&
		validLabel.MatchString(r.SourcePool) && validLabel.MatchString(r.TargetPool) &&
		r.Name != r.Source && r.Name != r.SourcePool && r.Name != r.TargetPool &&
		r.Source != r.SourcePool && r.Source != r.TargetPool && r.SourcePool != r.TargetPool &&
		lvmUUID.MatchString(r.SourceUUID) && lvmUUID.MatchString(r.SourcePoolUUID) && lvmUUID.MatchString(r.TargetPoolUUID) &&
		r.SourceUUID != r.SourcePoolUUID && r.SourceUUID != r.TargetPoolUUID && r.SourcePoolUUID != r.TargetPoolUUID
}

func (g managedVolumeGroup) validCrossPoolRestores() bool {
	if len(g.CrossPoolRestores) == 0 {
		return true
	}
	if g.Desired != "present" || !lvmUUID.MatchString(g.UUID) || len(g.CrossPoolRestores) > maxHostTargets {
		return false
	}
	occupied := make(map[string]bool)
	pools := make(map[string]managedThinPool, len(g.ThinPools))
	for _, item := range g.ThinPools {
		occupied[item.Name], pools[item.Name] = true, item
	}
	for _, item := range g.ThinVolumes {
		occupied[item.Name] = true
	}
	for _, item := range g.ThinSnapshots {
		occupied[item.Name] = true
	}
	for _, item := range g.SnapshotRetention {
		occupied[item.Name] = true
	}
	for _, item := range g.CrossPoolRestores {
		from, to := pools[item.SourcePool], pools[item.TargetPool]
		if !item.valid() || occupied[item.Name] || pools[item.Source].Name != "" || from.Retire || to.Retire ||
			from.UUID != "" && from.UUID != item.SourcePoolUUID || to.UUID != "" && to.UUID != item.TargetPoolUUID {
			return false
		}
		for _, retirement := range g.SnapshotRetention {
			if retirement.UUID == item.SourceUUID || retirement.Name == item.Source {
				return false
			}
		}
		occupied[item.Name] = true
	}
	return true
}

type crossPoolRestoreManifest struct {
	managedCrossPoolRestore
	SizeBytes int64 `json:"size_bytes"`
}

func (m crossPoolRestoreManifest) sealed() string {
	return fmt.Sprintf(`{"name":"%s","source":"%s","source_uuid":"%s","source_pool":"%s","source_pool_uuid":"%s","target_pool":"%s","target_pool_uuid":"%s","size_bytes":%d}`,
		m.Name, m.Source, m.SourceUUID, m.SourcePool, m.SourcePoolUUID, m.TargetPool, m.TargetPoolUUID, m.SizeBytes)
}

func (m crossPoolRestoreManifest) valid() bool {
	return m.managedCrossPoolRestore.valid() && m.SizeBytes > 0 && hostValues(m.SizeBytes) && m.SizeBytes%(128<<10) == 0
}

func parseCrossPoolRestoreManifest(raw string) (crossPoolRestoreManifest, bool) {
	var m crossPoolRestoreManifest
	err := json.Unmarshal([]byte(raw), &m)
	return m, err == nil && m.valid() && m.sealed() == raw
}

type HostCrossPoolRestore struct {
	State      string         `json:"state"`
	Source     string         `json:"source"`
	SourcePool string         `json:"source_pool"`
	TargetPool string         `json:"target_pool"`
	SizeBytes  int64          `json:"size_bytes,omitempty"`
	Plan       *OperationPlan `json:"plan,omitempty"`
}

func (r HostCrossPoolRestore) valid(group, name string) bool {
	if !validLabel.MatchString(name) || !validLabel.MatchString(r.Source) ||
		!validLabel.MatchString(r.SourcePool) || !validLabel.MatchString(r.TargetPool) ||
		name == r.Source || r.SourcePool == r.TargetPool || !hostValues(r.SizeBytes) || r.SizeBytes%(128<<10) != 0 {
		return false
	}
	switch r.State {
	case "ready":
		p := r.Plan
		if p == nil || p.Kind != hostMountKind || p.Target != group || p.Action != restoreThinCrossPool || !p.valid() {
			return false
		}
		m, valid := parseCrossPoolRestoreManifest(p.Manifest)
		return valid && m.Name == name && m.Source == r.Source && m.SourcePool == r.SourcePool && m.TargetPool == r.TargetPool && m.SizeBytes == r.SizeBytes
	case "complete", "incomplete", "blocked":
		return r.SizeBytes > 0 && r.Plan == nil
	case "unavailable":
		return r.SizeBytes == 0 && r.Plan == nil
	default:
		return false
	}
}
