package localruntime

import (
	"encoding/json"
	"fmt"
)

const (
	growThinPool         = "grow-thin-pool"
	thinPoolGrown        = "thin_pool_grown"
	maxThinMetadataBytes = 15 << 30
)

type managedThinPool struct {
	Name          string `json:"name"`
	UUID          string `json:"uuid,omitempty"`
	Retire        bool   `json:"retire,omitempty"`
	ChunkBytes    int64  `json:"chunk_bytes,omitempty"`
	DataBytes     int64  `json:"data_bytes"`
	MetadataBytes int64  `json:"metadata_bytes"`
}

func (g managedVolumeGroup) validThinPools() bool {
	if len(g.ThinPools) > maxHostTargets || len(g.ThinPools) > 0 &&
		(g.Desired != "present" || !lvmUUID.MatchString(g.UUID)) {
		return false
	}
	names := make(map[string]managedThinPool, len(g.ThinPools))
	ids := make(map[string]bool, len(g.ThinPools))
	for _, pool := range g.ThinPools {
		if !validLabel.MatchString(pool.Name) || names[pool.Name].Name != "" ||
			!validThinPoolSizes(pool.DataBytes, pool.MetadataBytes, g.ExtentBytes) {
			return false
		}
		if pool.UUID == "" {
			if pool.Retire || !pool.createManifest().valid() {
				return false
			}
		} else if !lvmUUID.MatchString(pool.UUID) || ids[pool.UUID] || pool.ChunkBytes != 0 {
			return false
		} else {
			ids[pool.UUID] = true
		}
		names[pool.Name] = pool
	}
	for _, volume := range g.ThinVolumes {
		if names[volume.Name].Name != "" || names[volume.Pool].Retire || names[volume.Pool].Name != "" && names[volume.Pool].UUID != "" && names[volume.Pool].UUID != volume.PoolUUID {
			return false
		}
	}
	return true
}

func validThinPoolSizes(data, metadata, extent int64) bool {
	return data > 0 && metadata >= 2<<20 && metadata <= maxThinMetadataBytes &&
		hostValues(data) && data%extent == 0 && metadata%extent == 0
}

type thinPoolGrowthManifest struct {
	Pool           string `json:"pool"`
	DataBefore     int64  `json:"data_before_bytes"`
	DataTarget     int64  `json:"data_target_bytes"`
	MetadataBefore int64  `json:"metadata_before_bytes"`
	MetadataTarget int64  `json:"metadata_target_bytes"`
}

func (m thinPoolGrowthManifest) sealed() string {
	return fmt.Sprintf(`{"pool":"%s","data_before_bytes":%d,"data_target_bytes":%d,"metadata_before_bytes":%d,"metadata_target_bytes":%d}`,
		m.Pool, m.DataBefore, m.DataTarget, m.MetadataBefore, m.MetadataTarget)
}

func parseThinPoolGrowthManifest(raw string) (thinPoolGrowthManifest, bool) {
	var m thinPoolGrowthManifest
	err := json.Unmarshal([]byte(raw), &m)
	return m, err == nil && validLabel.MatchString(m.Pool) && raw == m.sealed() &&
		validThinPoolSizes(m.DataBefore, m.MetadataBefore, 128<<10) && validThinPoolSizes(m.DataTarget, m.MetadataTarget, 128<<10) &&
		m.DataTarget >= m.DataBefore && m.MetadataTarget >= m.MetadataBefore &&
		(m.DataTarget > m.DataBefore || m.MetadataTarget > m.MetadataBefore)
}

type HostThinPool struct {
	State         string         `json:"state"`
	UUID          string         `json:"uuid,omitempty"`
	DataBytes     int64          `json:"data_bytes,omitempty"`
	MetadataBytes int64          `json:"metadata_bytes,omitempty"`
	Plan          *OperationPlan `json:"plan,omitempty"`
}

func (p HostThinPool) valid(group, name string) bool {
	if !validLabel.MatchString(name) || p.UUID != "" && !lvmUUID.MatchString(p.UUID) {
		return false
	}
	if p.State == "unavailable" || p.State == "retired" {
		return p.UUID == "" && p.DataBytes == 0 && p.MetadataBytes == 0 && p.Plan == nil
	}
	if p.State == "absent" {
		if p.UUID != "" || p.DataBytes != 0 || p.MetadataBytes != 0 {
			return false
		}
		if p.Plan == nil {
			return true
		}
		manifest, valid := parseThinPoolCreateManifest(p.Plan.Manifest)
		return valid && manifest.Pool == name && p.Plan.Kind == hostMountKind && p.Plan.Target == group &&
			p.Plan.Action == createThinPool && p.Plan.valid()
	}
	if !validThinPoolSizes(p.DataBytes, p.MetadataBytes, 128<<10) {
		return false
	}
	switch p.State {
	case "ready":
		if p.Plan == nil || p.Plan.Kind != hostMountKind || p.Plan.Target != group || !p.Plan.valid() {
			return false
		}
		if p.Plan.Action == retireThinPool {
			manifest, valid := parseThinPoolRetireManifest(p.Plan.Manifest)
			return valid && manifest.Pool == name && manifest.UUID == p.UUID &&
				manifest.DataBytes == p.DataBytes && manifest.MetadataBytes == p.MetadataBytes
		}
		if p.Plan.Action != growThinPool {
			return false
		}
		manifest, valid := parseThinPoolGrowthManifest(p.Plan.Manifest)
		return valid && manifest.Pool == name && manifest.DataBefore == p.DataBytes && manifest.MetadataBefore == p.MetadataBytes
	case "current", "blocked", "retire-blocked":
		return p.Plan == nil
	default:
		return false
	}
}
