package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type logicalReport struct {
	Group       string `json:"vg_name"`
	Volume      string `json:"lv_name"`
	GroupUUID   string `json:"vg_uuid"`
	VolumeUUID  string `json:"lv_uuid"`
	Size        string `json:"lv_size"`
	VolumeAttrs string `json:"lv_attr"`
	Segment     string `json:"segtype"`
	Extent      string `json:"vg_extent_size"`
	Free        string `json:"vg_free_count"`
	Sequence    string `json:"vg_seqno"`
	LockType    string `json:"vg_lock_type"`
	GroupAttrs  string `json:"vg_attr"`
	PVCount     string `json:"pv_count"`
	Missing     string `json:"vg_missing_pv_count"`
	Major       string `json:"lv_kernel_major"`
	Minor       string `json:"lv_kernel_minor"`
}

type physicalLVMReport struct {
	Path      string `json:"pv_name"`
	UUID      string `json:"pv_uuid"`
	GroupUUID string `json:"vg_uuid"`
}

func (c managedLogicalGrowth) lvmExecutable() string {
	if c.Executable != "" {
		return c.Executable
	}
	return "/usr/sbin/lvm"
}

func (c managedLogicalGrowth) arguments(command string, args ...string) []string {
	return append([]string{command, "--devices", strings.Join(c.PhysicalDevices, ","), "--nohints"}, args...)
}

func readLVMReport[T any](ctx context.Context, c managedLogicalGrowth, command, key, fields string, extra ...string) ([]T, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	args := c.arguments(command, "--reportformat", "json", "--units", "b", "--nosuffix", "-o", fields)
	cmd := exec.CommandContext(ctx, c.lvmExecutable(), append(args, extra...)...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	output := limitedOutput{left: 128 << 10}
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		return nil, errors.Join(err, ctx.Err())
	}
	var result struct {
		Reports []map[string][]T `json:"report"`
	}
	decoder := json.NewDecoder(&output.Buffer)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return nil, errors.Join(ErrConflict, err)
	}
	if len(result.Reports) != 1 || len(result.Reports[0]) != 1 {
		return nil, ErrConflict
	}
	rows := result.Reports[0][key]
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) || len(rows) == 0 || len(rows) > 128 {
		return nil, ErrConflict
	}
	return rows, nil
}

func readLVGeometry(ctx context.Context, c managedLogicalGrowth, number string) (logicalReport, int64, int64, int64, error) {
	const fields = "vg_name,lv_name,vg_uuid,lv_uuid,lv_size,lv_attr,segtype,vg_extent_size,vg_free_count,vg_seqno,vg_locktype,vg_attr,pv_count,vg_missing_pv_count,lv_kernel_major,lv_kernel_minor"
	segments, err := readLVMReport[logicalReport](ctx, c, "lvs", "seg", fields, "--segments", c.Group+"/"+c.Volume)
	if err != nil {
		return logicalReport{}, 0, 0, 0, err
	}
	row := segments[0]
	for _, segment := range segments {
		if segment != row {
			return row, 0, 0, 0, ErrConflict
		}
	}
	size, sizeErr := strconv.ParseInt(row.Size, 10, 64)
	extent, extentErr := strconv.ParseInt(row.Extent, 10, 64)
	free, freeErr := strconv.ParseInt(row.Free, 10, 64)
	seq, seqErr := strconv.ParseUint(row.Sequence, 10, 64)
	volume := row.VolumeAttrs
	group := row.GroupAttrs
	if row.Volume != c.Volume || row.Group != c.Group || row.GroupUUID != c.GroupUUID || row.VolumeUUID != c.VolumeUUID ||
		row.Major+":"+row.Minor != number || row.Segment != "linear" || row.LockType != "" || row.Missing != "0" ||
		len(volume) != 10 || volume[0] != '-' || volume[1] != 'w' ||
		volume[4] != 'a' || volume[8] != '-' || len(group) != 6 || group[0] != 'w' || group[2] != '-' || group[3] != '-' ||
		sizeErr != nil || extentErr != nil || freeErr != nil || seqErr != nil || seq == 0 ||
		size <= 0 || extent < 1024 || size%extent != 0 || free < 0 || !hostValues(size, extent, free) {
		return row, 0, 0, 0, errors.Join(ErrConflict, sizeErr, extentErr, freeErr, seqErr)
	}
	return row, size, extent, free, nil
}

func physicalLVMIdentity(ctx context.Context, c managedLogicalGrowth, expectedCount string) (string, error) {
	rows, err := readLVMReport[physicalLVMReport](ctx, c, "pvs", "pv", "pv_name,pv_uuid,vg_uuid")
	if err != nil || len(rows) != len(c.PhysicalDevices) {
		return "", errors.Join(ErrConflict, err)
	}
	allowed := make(map[string]bool, len(rows))
	for _, path := range c.PhysicalDevices {
		number, err := physicalLVMNumber(path)
		if err != nil || allowed[number] {
			return "", errors.Join(ErrConflict, err)
		}
		allowed[number] = true
	}
	var candidate string
	if c.Membership != nil {
		candidate, err = physicalLVMNumber(c.Membership.Device)
		if err != nil {
			return "", err
		}
	}
	members := 0
	ids := make(map[string]bool, len(rows))
	identity := make([]string, 0, len(rows))
	for _, row := range rows {
		number, err := physicalLVMNumber(row.Path)
		if err != nil || !allowed[number] || ids[row.UUID] || !lvmUUID.MatchString(row.UUID) {
			return "", errors.Join(ErrConflict, err)
		}
		if number == candidate && row.UUID != c.Membership.UUID ||
			row.GroupUUID != c.GroupUUID && (number != candidate || row.GroupUUID != "") {
			return "", ErrConflict
		}
		if row.GroupUUID == c.GroupUUID {
			members++
		}
		delete(allowed, number)
		ids[row.UUID] = true
		identity = append(identity, number+"="+row.UUID)
	}
	if members == 0 || expectedCount != strconv.Itoa(members) {
		return "", ErrConflict
	}
	slices.Sort(identity)
	return strings.Join(identity, ","), nil
}

func physicalLVMNumber(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil || info.Mode()&os.ModeDevice == 0 || info.Mode()&os.ModeCharDevice != 0 {
		return "", errors.Join(ErrConflict, err)
	}
	return linuxDeviceNumber(uint64(info.Sys().(*syscall.Stat_t).Rdev)), nil
}
