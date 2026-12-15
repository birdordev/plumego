package localruntime

import (
	"encoding/json"
	"fmt"
	"time"
)

const (
	retireThinSnapshot  = "retire-thin-snapshot"
	thinSnapshotRetired = "thin_snapshot_retired"
)

type managedSnapshotRetention struct {
	Name        string    `json:"name"`
	UUID        string    `json:"uuid"`
	Pool        string    `json:"pool"`
	PoolUUID    string    `json:"pool_uuid"`
	RetainUntil time.Time `json:"retain_until"`
}

func (s managedSnapshotRetention) valid() bool {
	return validLabel.MatchString(s.Name) && validLabel.MatchString(s.Pool) && s.Name != s.Pool &&
		lvmUUID.MatchString(s.UUID) && lvmUUID.MatchString(s.PoolUUID) && s.UUID != s.PoolUUID &&
		validThinRetentionDeadline(s.RetainUntil)
}

func validThinRetentionDeadline(deadline time.Time) bool {
	year := deadline.UTC().Year()
	return !deadline.IsZero() && year >= 1 && year <= 9999 && deadline.Nanosecond() == 0
}

func (g managedVolumeGroup) validSnapshotRetention() bool {
	if len(g.SnapshotRetention) == 0 {
		return true
	}
	if g.Desired != "present" || !lvmUUID.MatchString(g.UUID) || len(g.SnapshotRetention) > maxHostTargets {
		return false
	}
	pools := make(map[string]managedThinPool, len(g.ThinPools))
	unavailable := make(map[string]bool, len(g.ThinPools)+len(g.ThinVolumes)+2*len(g.ThinSnapshots)+len(g.SnapshotRetention))
	for _, pool := range g.ThinPools {
		pools[pool.Name], unavailable[pool.Name] = pool, true
	}
	for _, volume := range g.ThinVolumes {
		unavailable[volume.Name] = true
	}
	for _, snapshot := range g.ThinSnapshots {
		unavailable[snapshot.Name], unavailable[snapshot.Origin] = true, true
	}
	ids := make(map[string]bool, len(g.SnapshotRetention))
	for _, target := range g.SnapshotRetention {
		pool := pools[target.Pool]
		if !target.valid() || unavailable[target.Name] || ids[target.UUID] ||
			pool.Retire || pool.UUID != "" && pool.UUID != target.PoolUUID {
			return false
		}
		unavailable[target.Name], ids[target.UUID] = true, true
	}
	return true
}

type thinSnapshotRetireManifest struct {
	managedSnapshotRetention
	SizeBytes int64 `json:"size_bytes"`
}

func (m thinSnapshotRetireManifest) sealed() string {
	return fmt.Sprintf(`{"name":"%s","uuid":"%s","pool":"%s","pool_uuid":"%s","retain_until":"%s","size_bytes":%d}`,
		m.Name, m.UUID, m.Pool, m.PoolUUID, m.RetainUntil.UTC().Format(time.RFC3339), m.SizeBytes)
}

func parseThinSnapshotRetireManifest(raw string) (thinSnapshotRetireManifest, bool) {
	var m thinSnapshotRetireManifest
	err := json.Unmarshal([]byte(raw), &m)
	m.managedSnapshotRetention = m.normalized()
	return m, err == nil && m.valid() && m.SizeBytes > 0 &&
		hostValues(m.SizeBytes) && m.SizeBytes%(128<<10) == 0 && raw == m.sealed()
}

func (s managedSnapshotRetention) normalized() managedSnapshotRetention {
	s.RetainUntil = s.RetainUntil.UTC()
	return s
}

type HostSnapshotRetention struct {
	State       string         `json:"state"`
	UUID        string         `json:"uuid"`
	Pool        string         `json:"pool"`
	RetainUntil time.Time      `json:"retain_until"`
	SizeBytes   int64          `json:"size_bytes,omitempty"`
	Plan        *OperationPlan `json:"plan,omitempty"`
}

func (s HostSnapshotRetention) valid(group, name string) bool {
	if !validLabel.MatchString(name) || !validLabel.MatchString(s.Pool) || name == s.Pool ||
		!lvmUUID.MatchString(s.UUID) || !validThinRetentionDeadline(s.RetainUntil) || !hostValues(s.SizeBytes) || s.SizeBytes%(128<<10) != 0 {
		return false
	}
	switch s.State {
	case "ready":
		p := s.Plan
		if p == nil || p.Kind != hostMountKind || p.Target != group || p.Action != retireThinSnapshot || !p.valid() {
			return false
		}
		manifest, valid := parseThinSnapshotRetireManifest(p.Manifest)
		return valid && manifest.Name == name && manifest.UUID == s.UUID && manifest.Pool == s.Pool &&
			manifest.RetainUntil.Equal(s.RetainUntil) && manifest.SizeBytes == s.SizeBytes
	case "protected", "blocked":
		return s.SizeBytes > 0 && s.Plan == nil
	case "unavailable", "removed":
		return s.SizeBytes == 0 && s.Plan == nil
	default:
		return false
	}
}
