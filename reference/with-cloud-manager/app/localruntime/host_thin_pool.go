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
	UUID          string `json:"uuid"`
	DataBytes     int64  `json:"data_bytes"`
	MetadataBytes int64  `json:"metadata_bytes"`
}

func (g managedVolumeGroup) validThinPools() bool {
	if len(g.ThinPools) > maxHostTargets || len(g.ThinPools) > 0 &&
		(g.Desired != "present" || !lvmUUID.MatchString(g.UUID)) {
		return false
	}
	names := make(map[string]string, len(g.ThinPools))
	ids := make(map[string]bool, len(g.ThinPools))
	for _, pool := range g.ThinPools {
		if !validLabel.MatchString(pool.Name) || !lvmUUID.MatchString(pool.UUID) ||
			names[pool.Name] != "" || ids[pool.UUID] || !validThinPoolSizes(pool.DataBytes, pool.MetadataBytes, g.ExtentBytes) {
			return false
		}
		names[pool.Name], ids[pool.UUID] = pool.UUID, true
	}
	for _, volume := range g.ThinVolumes {
		if names[volume.Name] != "" || names[volume.Pool] != "" && names[volume.Pool] != volume.PoolUUID {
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
	DataBytes     int64          `json:"data_bytes,omitempty"`
	MetadataBytes int64          `json:"metadata_bytes,omitempty"`
	Plan          *OperationPlan `json:"plan,omitempty"`
}

func (p HostThinPool) valid(group, name string) bool {
	if !validLabel.MatchString(name) {
		return false
	}
	if p.State == "unavailable" {
		return p.DataBytes == 0 && p.MetadataBytes == 0 && p.Plan == nil
	}
	if !validThinPoolSizes(p.DataBytes, p.MetadataBytes, 128<<10) {
		return false
	}
	switch p.State {
	case "ready":
		if p.Plan == nil || p.Plan.Kind != hostMountKind || p.Plan.Target != group ||
			p.Plan.Action != growThinPool || !p.Plan.valid() {
			return false
		}
		manifest, valid := parseThinPoolGrowthManifest(p.Plan.Manifest)
		return valid && manifest.Pool == name && manifest.DataBefore == p.DataBytes && manifest.MetadataBefore == p.MetadataBytes
	case "current", "blocked":
		return p.Plan == nil
	default:
		return false
	}
}
