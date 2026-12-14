package localruntime

import (
	"encoding/json"
	"fmt"
)

const (
	growMount   = "grow-filesystem"
	volumeGrown = "volume_grown"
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
		growth.BeforeBytes%1024 == 0 && growth.TargetBytes%1024 == 0 && hostValues(growth.TargetBytes)
}

func (p OperationPlan) validMountManifest() bool {
	if p.Action == growMount {
		_, valid := parseMountGrowth(p.Manifest)
		return valid
	}
	return p.Manifest == mountReadOnly || p.Manifest == mountReadWrite
}

func (m HostMount) validGrowthPlan(name string) bool {
	switch m.Growth {
	case "", "unavailable", "full":
		return m.GrowthPlan == nil
	case "ready":
		p := m.GrowthPlan
		return p != nil && p.Kind == hostMountKind && p.Action == growMount && p.valid() && p.Target == name &&
			m.State == "mounted" && m.Filesystem == "ext4" && m.Number == p.Source && m.ReadOnly != nil && !*m.ReadOnly
	default:
		return false
	}
}
