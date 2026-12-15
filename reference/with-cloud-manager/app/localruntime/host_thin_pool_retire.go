package localruntime

import (
	"encoding/json"
	"fmt"
)

const (
	retireThinPool  = "retire-thin-pool"
	thinPoolRetired = "thin_pool_retired"
)

type thinPoolRetireManifest struct {
	Pool          string `json:"pool"`
	UUID          string `json:"uuid"`
	DataUUID      string `json:"data_uuid"`
	MetadataUUID  string `json:"metadata_uuid"`
	DataBytes     int64  `json:"data_bytes"`
	MetadataBytes int64  `json:"metadata_bytes"`
}

func (m thinPoolRetireManifest) sealed() string {
	return fmt.Sprintf(`{"pool":"%s","uuid":"%s","data_uuid":"%s","metadata_uuid":"%s","data_bytes":%d,"metadata_bytes":%d}`,
		m.Pool, m.UUID, m.DataUUID, m.MetadataUUID, m.DataBytes, m.MetadataBytes)
}

func parseThinPoolRetireManifest(raw string) (thinPoolRetireManifest, bool) {
	var m thinPoolRetireManifest
	err := json.Unmarshal([]byte(raw), &m)
	return m, err == nil && raw == m.sealed() && validLabel.MatchString(m.Pool) &&
		lvmUUID.MatchString(m.UUID) && lvmUUID.MatchString(m.DataUUID) && lvmUUID.MatchString(m.MetadataUUID) &&
		m.UUID != m.DataUUID && m.UUID != m.MetadataUUID && m.DataUUID != m.MetadataUUID &&
		validThinPoolSizes(m.DataBytes, m.MetadataBytes, 128<<10)
}
