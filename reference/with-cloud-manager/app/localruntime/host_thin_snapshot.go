package localruntime

import (
	"encoding/json"
	"fmt"
)

const (
	createThinSnapshot   = "create-thin-snapshot"
	thinSnapshotCreated  = "thin_snapshot_created"
	restoreThinSnapshot  = "restore-thin-snapshot"
	thinSnapshotRestored = "thin_snapshot_restored"
)

type managedThinSnapshot struct {
	Name       string `json:"name"`
	Pool       string `json:"pool"`
	PoolUUID   string `json:"pool_uuid"`
	Origin     string `json:"origin"`
	OriginUUID string `json:"origin_uuid"`
	Restore    bool   `json:"restore,omitempty"`
}

func (s managedThinSnapshot) valid() bool {
	return validLabel.MatchString(s.Name) && validLabel.MatchString(s.Pool) && validLabel.MatchString(s.Origin) &&
		s.Name != s.Pool && s.Name != s.Origin && s.Pool != s.Origin &&
		lvmUUID.MatchString(s.PoolUUID) && lvmUUID.MatchString(s.OriginUUID) && s.PoolUUID != s.OriginUUID
}

func (g managedVolumeGroup) validThinSnapshots() bool {
	if len(g.ThinSnapshots) == 0 {
		return true
	}
	if g.Desired != "present" || !lvmUUID.MatchString(g.UUID) || len(g.ThinSnapshots) > maxHostTargets {
		return false
	}
	pools := make(map[string]managedThinPool, len(g.ThinPools))
	names := make(map[string]bool, len(g.ThinPools)+len(g.ThinVolumes)+len(g.ThinSnapshots))
	for _, pool := range g.ThinPools {
		pools[pool.Name], names[pool.Name] = pool, true
	}
	for _, volume := range g.ThinVolumes {
		names[volume.Name] = true
	}
	for _, snapshot := range g.ThinSnapshots {
		pool := pools[snapshot.Pool]
		if !snapshot.valid() || names[snapshot.Name] || pool.Retire ||
			pool.UUID != "" && pool.UUID != snapshot.PoolUUID || pools[snapshot.Origin].Name != "" {
			return false
		}
		names[snapshot.Name] = true
	}
	return true
}

type thinSnapshotManifest struct {
	managedThinSnapshot
	SizeBytes int64 `json:"size_bytes"`
}

func (m thinSnapshotManifest) valid() bool {
	return m.managedThinSnapshot.valid() && m.SizeBytes > 0 && hostValues(m.SizeBytes) && m.SizeBytes%(128<<10) == 0
}

func (m thinSnapshotManifest) sealed() string {
	prefix := fmt.Sprintf(`{"name":"%s","pool":"%s","pool_uuid":"%s","origin":"%s","origin_uuid":"%s","size_bytes":%d`,
		m.Name, m.Pool, m.PoolUUID, m.Origin, m.OriginUUID, m.SizeBytes)
	if m.Restore {
		return prefix + `,"restore":true}`
	}
	return prefix + "}"
}

func parseThinSnapshotManifest(raw string) (thinSnapshotManifest, bool) {
	var m thinSnapshotManifest
	err := json.Unmarshal([]byte(raw), &m)
	return m, err == nil && m.valid() && raw == m.sealed()
}

func thinSnapshotAction(restore bool) string {
	if restore {
		return restoreThinSnapshot
	}
	return createThinSnapshot
}

type HostThinSnapshot struct {
	State     string         `json:"state"`
	Pool      string         `json:"pool"`
	Origin    string         `json:"origin"`
	Restore   bool           `json:"restore,omitempty"`
	SizeBytes int64          `json:"size_bytes,omitempty"`
	Plan      *OperationPlan `json:"plan,omitempty"`
}

func (s HostThinSnapshot) valid(group, name string) bool {
	if !validLabel.MatchString(name) || !validLabel.MatchString(s.Pool) || !validLabel.MatchString(s.Origin) ||
		name == s.Pool || name == s.Origin || s.Origin == s.Pool || !hostValues(s.SizeBytes) || s.SizeBytes%(128<<10) != 0 {
		return false
	}
	switch s.State {
	case "ready":
		p := s.Plan
		if p == nil || p.Kind != hostMountKind || p.Action != thinSnapshotAction(s.Restore) || p.Target != group || !p.valid() {
			return false
		}
		manifest, valid := parseThinSnapshotManifest(p.Manifest)
		return valid && manifest.Restore == s.Restore && manifest.Name == name && manifest.Origin == s.Origin && manifest.Pool == s.Pool && manifest.SizeBytes == s.SizeBytes
	case "present", "blocked":
		return s.Plan == nil && s.SizeBytes > 0
	case "unavailable":
		return s.Plan == nil && s.SizeBytes == 0
	default:
		return false
	}
}
