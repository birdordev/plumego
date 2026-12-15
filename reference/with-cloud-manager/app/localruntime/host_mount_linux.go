package localruntime

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
)

type hostMountInspection struct {
	binding   linuxMountBinding
	directory string
}

func (p managedHostMount) mountManifest() string {
	if p.ReadOnly {
		return mountReadOnly
	}
	return mountReadWrite
}

func mountGeneration() string {
	boot := processBootGeneration()
	namespace, err := os.Readlink("/proc/self/ns/mnt")
	if boot == "" || err != nil || namespace == "" {
		return ""
	}
	return digest([]byte("site-mount\x00" + boot + "\x00" + namespace))
}

func publishHostMountPlans(ctx context.Context, source linuxHostSource, storage *HostStorage) {
	if len(source.ManagedMounts) == 0 {
		return
	}
	generation := mountGeneration()
	if generation == "" {
		return
	}
	for _, entry := range source.ManagedMounts {
		if ctx.Err() != nil {
			return
		}
		profile, ok := source.hostMountProfile(entry.Name)
		if !ok {
			continue
		}
		current := storage.Mounts[profile.Name]
		if profile.ManageBoot {
			publishHostMountBootPlan(profile, source.SystemUUID, generation, &current)
		}
		plan, err := inspectHostMountPlan(profile, source.SystemUUID, generation)
		if err == nil && (plan.Action == "mount" && current.State == "absent" ||
			plan.Action == "unmount" && current.State == "mounted" && current.Number == plan.Source && current.Filesystem == "ext4") {
			current.Plan = &plan
		}
		if profile.ManageGrowth {
			current.Growth = "unavailable"
			if current.Plan != nil && current.Plan.Action == "unmount" {
				publishMountGrowthPlan(profile, &current, plan)
			}
		}
		if profile.PartitionGrowth != nil && (current.GrowthPlan == nil || profile.PartitionGrowth.Online) &&
			(current.State == "absent" || profile.PartitionGrowth.Online && current.State == "mounted") {
			if current.GrowthPlan == nil {
				current.Growth = "unavailable"
			}
			if current.Plan != nil {
				publishPartitionGrowthPlan(ctx, profile, &current, plan)
			}
		}
		if profile.LogicalGrowth != nil && current.GrowthPlan == nil {
			current.Growth = "unavailable"
			if current.Plan != nil && current.Plan.Action == "unmount" {
				publishLogicalGrowthPlan(ctx, profile, &current, plan)
			}
		}
		if profile.LogicalGrowth != nil && profile.LogicalGrowth.Membership != nil {
			current.Membership = "unavailable"
			if current.Plan != nil && current.Plan.Action == "unmount" {
				publishPhysicalMembership(ctx, profile, &current, plan)
			}
		}
		storage.Mounts[profile.Name] = current
	}
}

func inspectHostMountPlan(profile managedHostMount, card, generation string) (plan OperationPlan, retErr error) {
	device, number, artifact, err := openMountDevice(profile)
	if err != nil {
		return plan, err
	}
	defer func() { retErr = errors.Join(retErr, device.Close()) }()
	current, err := inspectMountTarget(profile, number)
	if err != nil {
		return plan, err
	}
	action := "mount"
	if current.binding.id != "" {
		action = "unmount"
	}
	plan = OperationPlan{Kind: hostMountKind, Target: profile.Name, Action: action, Version: "ext4",
		Resource: "linux-host:" + card, Source: number, ArtifactSHA256: artifact, BaselineSHA256: current.fingerprint(),
		Generation: generation, Manifest: profile.mountManifest()}
	plan.SHA256 = plan.mountFingerprint()
	return plan, nil
}

func openMountDevice(profile managedHostMount) (*os.File, string, string, error) {
	info, err := os.Stat(profile.Device)
	if err != nil || info.Mode()&os.ModeDevice == 0 || info.Mode()&os.ModeCharDevice != 0 {
		return nil, "", "", errors.Join(ErrConflict, err)
	}
	file, err := os.OpenFile(profile.Device, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, "", "", err
	}
	pinned, err := file.Stat()
	if err != nil || !os.SameFile(info, pinned) {
		return nil, "", "", errors.Join(ErrConflict, err, file.Close())
	}
	number, artifact, err := mountDeviceIdentity(file, pinned, profile)
	if err != nil {
		return nil, "", "", errors.Join(err, file.Close())
	}
	return file, number, artifact, nil
}

func mountDeviceIdentity(file *os.File, info os.FileInfo, profile managedHostMount) (string, string, error) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", "", ErrConflict
	}
	var block [128]byte
	if _, err := file.ReadAt(block[:], 1024); err != nil {
		return "", "", err
	}
	uuid := fmt.Sprintf("%x-%x-%x-%x-%x", block[0x68:0x6c], block[0x6c:0x6e],
		block[0x6e:0x70], block[0x70:0x72], block[0x72:0x78])
	if binary.LittleEndian.Uint16(block[0x38:0x3a]) != 0xef53 || uuid != profile.UUID {
		return "", "", ErrConflict
	}
	number := linuxDeviceNumber(uint64(stat.Rdev))
	return number, digest(fmt.Appendf(nil, "site-mount-device\x00%s\x00%s\x00%s\x00%t\x00%s\x00%d\x00%d",
		profile.Name, profile.path, uuid, profile.ReadOnly, number, stat.Dev, stat.Ino)), nil
}

func linuxDeviceNumber(device uint64) string {
	major := (device >> 8 & 0xfff) | (device >> 32 & 0xfffff000)
	minor := (device & 0xff) | (device >> 12 & 0xffffff00)
	return fmt.Sprintf("%d:%d", major, minor)
}

func inspectMountTarget(profile managedHostMount, number string) (hostMountInspection, error) {
	body := readHostFile("/proc/self/mountinfo", 512<<10)
	if len(body) == 0 {
		return hostMountInspection{}, errObservation
	}
	bindings := mountBindings(body, []linuxMount{{Name: profile.Name, Path: profile.path}})
	binding, mounted := bindings[profile.path]
	if mounted && (binding.id == "" || binding.number != number || binding.root != "/" ||
		binding.filesystem != "ext4" || binding.readOnly != profile.ReadOnly || !binding.protected) {
		return hostMountInspection{}, ErrConflict
	}
	for line := range strings.SplitSeq(string(body), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 7 {
			continue
		}
		path := mountUnescape.Replace(fields[4])
		if strings.HasPrefix(path, profile.path+"/") || fields[2] == number && path != profile.path {
			return hostMountInspection{}, ErrConflict
		}
	}
	directory, err := inspectMountDirectory(profile.path, !mounted)
	return hostMountInspection{binding: binding, directory: directory}, err
}

func inspectMountDirectory(path string, requireEmpty bool) (string, error) {
	current := ""
	for component := range strings.SplitSeq(strings.TrimPrefix(path, "/"), "/") {
		current += "/" + component
		info, err := os.Lstat(current)
		if err != nil || !info.IsDir() {
			return "", errors.Join(ErrConflict, err)
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || (current != path || requireEmpty) && (stat.Uid != 0 || info.Mode().Perm()&0022 != 0) {
			return "", ErrConflict
		}
		if current == path {
			if requireEmpty {
				dir, err := os.Open(path)
				if err != nil {
					return "", err
				}
				entries, readErr := dir.Readdirnames(1)
				closeErr := dir.Close()
				if len(entries) != 0 || !errors.Is(readErr, io.EOF) || closeErr != nil {
					return "", errors.Join(ErrConflict, readErr, closeErr)
				}
			}
			return mountDirectoryIdentity(stat), nil
		}
	}
	return "", ErrConflict
}

func mountDirectoryIdentity(stat *syscall.Stat_t) string {
	return fmt.Sprintf("%d:%d", stat.Dev, stat.Ino)
}

func (s hostMountInspection) fingerprint() string {
	return digest(fmt.Appendf(nil, "%s\x00%s\x00%s\x00%s\x00%t\x00%t", s.binding.id, s.binding.number,
		s.binding.source, s.directory, s.binding.readOnly, s.binding.protected))
}
