package localruntime

import (
	"encoding/json"
	"fmt"
)

const (
	createThinPool  = "create-thin-pool"
	thinPoolCreated = "thin_pool_created"
)

type thinPoolCreateManifest struct {
	Pool          string `json:"pool"`
	DataBytes     int64  `json:"data_bytes"`
	MetadataBytes int64  `json:"metadata_bytes"`
	ChunkBytes    int64  `json:"chunk_bytes"`
}

func (p managedThinPool) createManifest() thinPoolCreateManifest {
	return thinPoolCreateManifest{Pool: p.Name, DataBytes: p.DataBytes, MetadataBytes: p.MetadataBytes, ChunkBytes: p.ChunkBytes}
}

func (m thinPoolCreateManifest) valid() bool {
	chunk := m.ChunkBytes
	return validLabel.MatchString(m.Pool) && validThinPoolSizes(m.DataBytes, m.MetadataBytes, 128<<10) &&
		chunk >= 64<<10 && chunk <= 1<<30 && chunk%(64<<10) == 0 &&
		m.DataBytes%chunk == 0 && m.DataBytes/chunk < 1<<28
}

func (m thinPoolCreateManifest) sealed() string {
	return fmt.Sprintf(`{"pool":"%s","data_bytes":%d,"metadata_bytes":%d,"chunk_bytes":%d}`,
		m.Pool, m.DataBytes, m.MetadataBytes, m.ChunkBytes)
}

func parseThinPoolCreateManifest(raw string) (thinPoolCreateManifest, bool) {
	var m thinPoolCreateManifest
	err := json.Unmarshal([]byte(raw), &m)
	return m, err == nil && m.valid() && raw == m.sealed()
}
