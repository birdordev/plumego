package localruntime

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

// EXT4_IOC_RESIZE_FS, encoded using the generic Linux ioctl ABI used by amd64 and arm64.
const ext4ResizeFilesystem = 0x40086610

type ext4GrowthGeometry struct {
	bytes, deviceBytes, blockBytes int64
}

func mountGrowthSupported() bool {
	return runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64"
}

func publishMountGrowthPlan(profile managedHostMount, current *HostMount, live OperationPlan) {
	if !mountGrowthSupported() {
		return
	}
	growth, full, err := inspectMountGrowthPlan(profile, live)
	if err != nil {
		return
	}
	if full {
		current.Growth = "full"
		return
	}
	current.Growth, current.GrowthPlan = "ready", &growth
}

func inspectMountGrowthPlan(profile managedHostMount, live OperationPlan) (plan OperationPlan, full bool, retErr error) {
	file, number, artifact, err := openMountDevice(profile)
	if err != nil {
		return plan, false, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	if profile.ReadOnly || artifact != live.ArtifactSHA256 || number != live.Source {
		return plan, false, ErrConflict
	}
	mount, err := inspectMountTarget(profile, number)
	if err != nil || mount.binding.id == "" || mount.fingerprint() != live.BaselineSHA256 {
		return plan, false, errors.Join(ErrConflict, err)
	}
	geometry, err := readExt4GrowthGeometry(file)
	if err != nil {
		return plan, false, err
	}
	target := geometry.deviceBytes / geometry.blockBytes * geometry.blockBytes
	if target == geometry.bytes {
		return plan, true, nil
	}
	plan = live
	plan.Action = growMount
	plan.Manifest = (mountGrowth{BeforeBytes: geometry.bytes, TargetBytes: target}).manifest()
	plan.BaselineSHA256 = geometry.growthBaseline(mount)
	plan.SHA256 = plan.mountFingerprint()
	if !plan.valid() {
		return OperationPlan{}, false, ErrConflict
	}
	return plan, false, nil
}

func readExt4GrowthGeometry(file *os.File) (ext4GrowthGeometry, error) {
	var header [0x154]byte
	if _, err := file.ReadAt(header[:], 1024); err != nil {
		return ext4GrowthGeometry{}, err
	}
	deviceBytes, err := file.Seek(0, io.SeekEnd)
	if err != nil {
		return ext4GrowthGeometry{}, err
	}
	return ext4Geometry(header[:], deviceBytes)
}

func ext4Geometry(header []byte, deviceBytes int64) (ext4GrowthGeometry, error) {
	const (
		journal  = 0x4
		extents  = 0x40
		bit64    = 0x80
		bigalloc = 0x200
		fsError  = 0x2
	)
	if len(header) < 0x154 || deviceBytes <= 0 || !hostValues(deviceBytes) {
		return ext4GrowthGeometry{}, ErrConflict
	}
	logBlockSize := binary.LittleEndian.Uint32(header[0x18:])
	incompatible := binary.LittleEndian.Uint32(header[0x60:])
	if logBlockSize > 6 || binary.LittleEndian.Uint16(header[0x38:]) != 0xef53 ||
		binary.LittleEndian.Uint16(header[0x3a:])&fsError != 0 || binary.LittleEndian.Uint32(header[0x5c:])&journal == 0 ||
		incompatible&extents == 0 || binary.LittleEndian.Uint32(header[0x64:])&bigalloc != 0 {
		return ext4GrowthGeometry{}, ErrConflict
	}
	blockBytes := int64(1024) << logBlockSize
	blocks := uint64(binary.LittleEndian.Uint32(header[0x04:]))
	if incompatible&bit64 != 0 {
		blocks |= uint64(binary.LittleEndian.Uint32(header[0x150:])) << 32
	} else if deviceBytes/blockBytes > math.MaxUint32 {
		return ext4GrowthGeometry{}, ErrConflict
	}
	if blocks == 0 || blocks > uint64(deviceBytes/blockBytes) {
		return ext4GrowthGeometry{}, ErrConflict
	}
	return ext4GrowthGeometry{bytes: int64(blocks) * blockBytes, deviceBytes: deviceBytes, blockBytes: blockBytes}, nil
}

func (g ext4GrowthGeometry) growthBaseline(mount hostMountInspection) string {
	return digest(fmt.Appendf(nil, "%s\x00%d\x00%d", mount.fingerprint(), g.deviceBytes, g.blockBytes))
}

func runMountGrowth(ctx context.Context, profile managedHostMount, device *os.File, mount hostMountInspection,
	plan OperationPlan, execute bool, gate operationGate) (state string, sent bool, retErr error) {
	growth, valid := parseMountGrowth(plan.Manifest)
	if !profile.ManageGrowth || profile.ReadOnly || !mountGrowthSupported() || mount.binding.id == "" || !valid {
		return "", false, operationError("host_mount_growth_precondition", ErrConflict)
	}
	geometry, err := readExt4GrowthGeometry(device)
	if err != nil || geometry.growthBaseline(mount) != plan.BaselineSHA256 {
		return "", false, operationError("host_mount_growth_precondition", errors.Join(ErrConflict, err))
	}
	if !execute {
		if geometry.bytes == growth.TargetBytes {
			return volumeGrown, false, nil
		}
		return "", false, nil
	}
	if geometry.bytes != growth.BeforeBytes || growth.TargetBytes != geometry.deviceBytes/geometry.blockBytes*geometry.blockBytes {
		return "", false, operationError("host_mount_growth_precondition", ErrConflict)
	}
	if err := gate(ctx); err != nil {
		return "", false, operationError("host_mount_authorization", err)
	}
	current, err := inspectMountTarget(profile, plan.Source)
	if err != nil || current.fingerprint() != mount.fingerprint() {
		return "", false, operationError("host_mount_growth_precondition", errors.Join(ErrConflict, err))
	}
	target, err := openGrowthMount(profile.path, current)
	if err != nil {
		return "", false, operationError("host_mount_growth_precondition", err)
	}
	defer func() { retErr = errors.Join(retErr, operationError("host_mount_growth_close", target.Close())) }()
	latest, err := readExt4GrowthGeometry(device)
	if err != nil || latest != geometry || ctx.Err() != nil {
		return "", false, operationError("host_mount_growth_precondition", errors.Join(ErrConflict, err, ctx.Err()))
	}
	newBlocks := uint64(growth.TargetBytes / geometry.blockBytes)
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, target.Fd(), ext4ResizeFilesystem, uintptr(unsafe.Pointer(&newBlocks)))
	if errno != 0 {
		return "", true, operationError("host_mount_growth_execute", errno)
	}
	observed, err := inspectMountTarget(profile, plan.Source)
	if err != nil || observed.fingerprint() != current.fingerprint() {
		return "", true, operationError("host_mount_growth_readback", errors.Join(ErrConflict, err))
	}
	actual, err := readExt4GrowthGeometry(device)
	if err != nil || actual.growthBaseline(observed) != plan.BaselineSHA256 || actual.bytes != growth.TargetBytes {
		return "", true, operationError("host_mount_growth_readback", errors.Join(ErrConflict, err))
	}
	return volumeGrown, true, nil
}

func openGrowthMount(path string, mount hostMountInspection) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || linuxDeviceNumber(uint64(stat.Dev)) != mount.binding.number || mountDirectoryIdentity(stat) != mount.directory {
		return nil, errors.Join(ErrConflict, file.Close())
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/self/fdinfo/%d", file.Fd()))
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if value, found := strings.CutPrefix(line, "mnt_id:"); found && strings.TrimSpace(value) == mount.binding.id {
			return file, nil
		}
	}
	return nil, errors.Join(ErrConflict, file.Close())
}
