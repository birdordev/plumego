package localruntime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

type volumeGroupReport struct {
	Name       string `json:"vg_name"`
	UUID       string `json:"vg_uuid"`
	Attributes string `json:"vg_attr"`
	Volumes    string `json:"lv_count"`
	Devices    string `json:"pv_count"`
	Missing    string `json:"vg_missing_pv_count"`
	LockType   string `json:"vg_lock_type"`
	Extent     string `json:"vg_extent_size"`
	Sequence   string `json:"vg_seqno"`
	Free       string `json:"vg_free_count"`
	Total      string `json:"vg_extent_count"`
}

type volumeGroupPVReport struct {
	physicalLVMReport
	Allocated string `json:"pv_pe_alloc_count"`
	Size      string `json:"dev_size"`
}

type pinnedVolumeGroupPV struct {
	file               *os.File
	number, path, uuid string
}

type pinnedVolumeGroup struct {
	group   managedVolumeGroup
	devices []pinnedVolumeGroupPV
	config  managedLogicalGrowth
}

func pinVolumeGroup(group managedVolumeGroup) (pinnedVolumeGroup, error) {
	pinned := pinnedVolumeGroup{group: group, config: managedLogicalGrowth{Executable: group.Executable}}
	seen := make(map[string]bool, len(group.Devices))
	for _, device := range group.Devices {
		path, err := lvmDevicePath(device.Path)
		if err != nil {
			return pinnedVolumeGroup{}, errors.Join(err, pinned.close())
		}
		file, err := openPhysicalGrowth(path)
		if err != nil {
			return pinnedVolumeGroup{}, errors.Join(err, pinned.close())
		}
		pinned.devices = append(pinned.devices, pinnedVolumeGroupPV{file: file, path: path, uuid: device.UUID})
		info, err := file.Stat()
		if err != nil {
			return pinnedVolumeGroup{}, errors.Join(err, pinned.close())
		}
		number := linuxDeviceNumber(uint64(info.Sys().(*syscall.Stat_t).Rdev))
		if seen[number] {
			return pinnedVolumeGroup{}, errors.Join(ErrConflict, pinned.close())
		}
		seen[number] = true
		pinned.devices[len(pinned.devices)-1].number = number
		pinned.config.PhysicalDevices = append(pinned.config.PhysicalDevices, path)
	}
	slices.SortFunc(pinned.devices, func(a, b pinnedVolumeGroupPV) int {
		return strings.Compare(a.number, b.number)
	})
	return pinned, nil
}

func (p pinnedVolumeGroup) close() (err error) {
	for _, device := range p.devices {
		err = errors.Join(err, device.file.Close())
	}
	return err
}

type volumeGroupObservation struct {
	manifest           volumeGroupManifest
	state              string
	freeExtents        int64
	sequence           string
	artifact, baseline string
}

func (p pinnedVolumeGroup) observe(ctx context.Context) (volumeGroupObservation, error) {
	const groupFields = "vg_name,vg_uuid,vg_attr,lv_count,pv_count,vg_missing_pv_count,vg_locktype,vg_extent_size,vg_seqno,vg_free_count,vg_extent_count"
	const pvFields = "pv_name,pv_uuid,vg_uuid,pv_pe_alloc_count,dev_size"
	g := p.group
	unrestricted := managedLogicalGrowth{Executable: g.Executable}
	groups, err := readLVMRows[volumeGroupReport](ctx, unrestricted, "vgs", "vg", groupFields, "--select", "vg_name="+g.Name)
	if err != nil || len(groups) > 1 {
		return volumeGroupObservation{}, errors.Join(ErrConflict, err)
	}
	observed := volumeGroupObservation{state: "absent", manifest: volumeGroupManifest{
		DeviceCount: len(p.devices), ExtentBytes: g.ExtentBytes,
	}}
	var group volumeGroupReport
	if len(groups) == 1 {
		group = groups[0]
		observed.state, err = group.stateFor(g)
		free, parseErr := strconv.ParseInt(group.Free, 10, 64)
		if err != nil || parseErr != nil || !hostValues(free) {
			return volumeGroupObservation{}, errors.Join(ErrConflict, err, parseErr)
		}
		observed.freeExtents, observed.sequence = free, group.Sequence
	}
	rows, err := readLVMReport[volumeGroupPVReport](ctx, p.config, "pvs", "pv", pvFields)
	if err != nil || len(rows) != len(p.devices) {
		return volumeGroupObservation{}, errors.Join(ErrConflict, err)
	}
	byNumber := make(map[string]volumeGroupPVReport, len(rows))
	for _, row := range rows {
		number, err := physicalLVMNumber(row.Path)
		if err != nil || byNumber[number].Path != "" || row.GroupUUID != group.UUID {
			return volumeGroupObservation{}, errors.Join(ErrConflict, err)
		}
		byNumber[number] = row
	}
	identity := fmt.Appendf(nil, "%s\x00%s\x00%s\x00%d", g.Name, g.UUID, g.Desired, g.ExtentBytes)
	allocations := make([]byte, 0, len(rows)*8)
	for _, device := range p.devices {
		row := byNumber[device.number]
		info, bytes, err := device.geometry()
		allocated, allocErr := strconv.ParseUint(row.Allocated, 10, 64)
		if err != nil || allocErr != nil || row.UUID != device.uuid || row.Size != strconv.FormatInt(bytes, 10) ||
			(allocated != 0 && observed.state != "in-use") {
			return volumeGroupObservation{}, errors.Join(ErrConflict, err, allocErr)
		}
		observed.manifest.DeviceBytes += bytes
		identity = fmt.Appendf(identity, "\x00%s\x00%s\x00%d\x00%d\x00%d", device.number, device.uuid, info.Dev, info.Ino, bytes)
		allocations = fmt.Appendf(allocations, "\x00%d", allocated)
	}
	if !hostValues(observed.manifest.DeviceBytes) {
		return volumeGroupObservation{}, ErrConflict
	}
	observed.artifact = digest(identity)
	observed.baseline = digest(append(fmt.Appendf(nil, "%s\x00%q", observed.artifact, group), allocations...))
	return observed, nil
}

func (p pinnedVolumeGroupPV) geometry() (*syscall.Stat_t, int64, error) {
	info, err := p.file.Stat()
	current, currentErr := os.Stat(p.path)
	if err != nil || currentErr != nil || !os.SameFile(info, current) {
		return nil, 0, errors.Join(ErrConflict, err, currentErr)
	}
	bytes, err := p.file.Seek(0, io.SeekEnd)
	if err != nil || bytes <= 0 || bytes%512 != 0 || !hostValues(bytes) {
		return nil, 0, errors.Join(ErrConflict, err)
	}
	return info.Sys().(*syscall.Stat_t), bytes, nil
}

func (r volumeGroupReport) stateFor(g managedVolumeGroup) (string, error) {
	total, totalErr := strconv.ParseUint(r.Total, 10, 64)
	free, freeErr := strconv.ParseUint(r.Free, 10, 64)
	volumes, volumeErr := strconv.ParseUint(r.Volumes, 10, 64)
	seq, seqErr := strconv.ParseUint(r.Sequence, 10, 64)
	if r.Name != g.Name || !lvmUUID.MatchString(r.UUID) || g.UUID != "" && g.UUID != r.UUID ||
		r.Attributes != "wz--n-" || r.Missing != "0" || r.LockType != "" ||
		r.Devices != strconv.Itoa(len(g.Devices)) || r.Extent != strconv.FormatInt(g.ExtentBytes, 10) ||
		totalErr != nil || freeErr != nil || volumeErr != nil || seqErr != nil || seq == 0 || total == 0 || free > total {
		return "", errors.Join(ErrConflict, totalErr, freeErr, volumeErr, seqErr)
	}
	if volumes != 0 || total != free {
		return "in-use", nil
	}
	return "present", nil
}
