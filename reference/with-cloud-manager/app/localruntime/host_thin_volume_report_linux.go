package localruntime

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

type thinLVReport struct {
	GroupUUID       string `json:"vg_uuid"`
	Name            string `json:"lv_name"`
	UUID            string `json:"lv_uuid"`
	Attributes      string `json:"lv_attr"`
	Size            string `json:"lv_size"`
	Segment         string `json:"segtype"`
	Pool            string `json:"pool_lv"`
	PoolUUID        string `json:"pool_lv_uuid"`
	Origin          string `json:"origin"`
	OriginUUID      string `json:"origin_uuid"`
	Tags            string `json:"lv_tags"`
	Zero            string `json:"zero"`
	DataPercent     string `json:"data_percent"`
	MetadataPercent string `json:"metadata_percent"`
	Health          string `json:"lv_health_status"`
	DataUUID        string `json:"data_lv_uuid"`
	MetadataUUID    string `json:"metadata_lv_uuid"`
	Major           string `json:"lv_kernel_major"`
	Minor           string `json:"lv_kernel_minor"`
	Role            string `json:"lv_role"`
	ChunkSize       string `json:"chunk_size"`
}

func (p pinnedVolumeGroup) thinReport(ctx context.Context) ([]thinLVReport, error) {
	const fields = "vg_uuid,lv_name,lv_uuid,lv_attr,lv_size,segtype,pool_lv,pool_lv_uuid,origin,origin_uuid,lv_tags,zero,data_percent,metadata_percent,lv_health_status,data_lv_uuid,metadata_lv_uuid,lv_kernel_major,lv_kernel_minor,lv_role,chunk_size"
	rows, err := readLVMRows[thinLVReport](ctx, p.config, "lvs", "lv", fields, "--all", p.group.Name)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.GroupUUID != p.group.UUID || !lvmUUID.MatchString(row.UUID) {
			return nil, ErrConflict
		}
	}
	return rows, nil
}

type thinVolumeObservation struct {
	pool, existing thinLVReport
	artifact       string
	state          string
}

func inspectThinVolume(group volumeGroupObservation, rows []thinLVReport, v managedThinVolume) (thinVolumeObservation, error) {
	o := thinVolumeObservation{state: "blocked"}
	for _, row := range rows {
		if row.Name == v.Pool {
			if o.pool.UUID != "" || row.UUID != v.PoolUUID || row.Segment != "thin-pool" {
				return o, ErrConflict
			}
			o.pool = row
		}
		if row.Name == v.Name {
			if o.existing.UUID != "" {
				return o, ErrConflict
			}
			o.existing = row
		}
	}
	if o.pool.UUID == "" {
		return o, ErrConflict
	}
	o.artifact = digest(fmt.Appendf(nil, "%s\x00%s\x00%s", group.artifact, o.pool.UUID, v.manifest().sealed()))
	if o.existing.UUID != "" {
		if o.existing.matchesThinVolume(v) {
			o.state = "present"
		}
		return o, nil
	}
	fits, err := thinVolumeFits(rows, o.pool, v.SizeBytes)
	if fits {
		o.state = "ready"
	}
	return o, err
}

func thinVolumeFits(rows []thinLVReport, pool thinLVReport, requested int64) (bool, error) {
	capacity, err := strconv.ParseInt(pool.Size, 10, 64)
	if err != nil || capacity <= 0 || !hostValues(capacity) {
		return false, errors.Join(ErrConflict, err)
	}
	if !pool.acceptsThinVolumes() || requested > capacity {
		return false, nil
	}
	remaining := capacity - requested
	for _, row := range rows {
		if row.PoolUUID != pool.UUID {
			continue
		}
		bytes, err := strconv.ParseInt(row.Size, 10, 64)
		if err != nil || bytes <= 0 {
			return false, errors.Join(ErrConflict, err)
		}
		if bytes > remaining {
			return false, nil
		}
		remaining -= bytes
	}
	return true, nil
}

func (r thinLVReport) matchesThinVolume(v managedThinVolume) bool {
	return r.Segment == "thin" && r.Pool == v.Pool && r.PoolUUID == v.PoolUUID &&
		r.Origin == "" && r.Size == strconv.FormatInt(v.SizeBytes, 10)
}

func (r thinLVReport) confirmsThinCreation(v managedThinVolume, tag string) bool {
	return r.matchesThinVolume(v) && len(r.Attributes) == 10 &&
		r.Attributes[4] == '-' && r.Attributes[5] == '-' && r.Attributes[9] == 'k' &&
		r.Zero == "zero" && r.Health == "" && strings.Contains(","+r.Tags+",", ","+tag+",")
}

func (r thinLVReport) acceptsThinVolumes() bool {
	return len(r.Attributes) == 10 && r.Attributes[0] == 't' && r.Attributes[1] == 'w' &&
		r.Attributes[4] == 'a' && r.Zero == "zero" && r.Health == "" &&
		safeThinPoolUsage(r.DataPercent) && safeThinPoolUsage(r.MetadataPercent)
}

func safeThinPoolUsage(raw string) bool {
	percent, err := strconv.ParseFloat(raw, 64)
	return err == nil && percent >= 0 && percent < 80
}
