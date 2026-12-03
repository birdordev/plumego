package kvmapp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"syscall"

	"with-cloud-manager/internal/kvm"
)

const (
	kvmStorageWitnessDirectory = ".plumego-nfs-witness"
	kvmStorageWitnessReadFlag  = syscall.O_DIRECT
)

func runKVMStorageWitnessOnMount(ctx context.Context, action string, profile kvmStorageWitnessProfile,
	event kvm.StorageWitnessObservation, source kvm.SharedStorageSource, output io.Writer) (retErr error) {
	mount, err := os.OpenRoot(profile.Mount)
	if err != nil {
		return ErrKVMUnsafeTarget
	}
	defer func() { retErr = errors.Join(retErr, mount.Close()) }()

	fs, err := kvmWitnessFilesystem(mount)
	if err != nil {
		return err
	}
	mountInfo, err := readKVMMountInfo(ctx)
	if err != nil {
		return err
	}
	if err := VerifyKVMSharedStorageMount(mountInfo, profile.Mount, source); err != nil {
		return err
	}
	pinned, err := mount.Stat(".")
	if err != nil {
		return ErrKVMUnsafeTarget
	}
	pathInfo, err := os.Lstat(profile.Mount)
	if err != nil || !os.SameFile(pinned, pathInfo) {
		return ErrKVMUnsafeTarget
	}
	if action == "mountinfo" {
		return writeKVMStorageWitnessBytes(output, mountInfo)
	}
	dir, err := mount.Lstat(kvmStorageWitnessDirectory)
	if err != nil || !dir.IsDir() {
		return ErrKVMUnsafeTarget
	}
	root, err := mount.OpenRoot(kvmStorageWitnessDirectory)
	if err != nil {
		return ErrKVMUnsafeTarget
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	current, err := root.Stat(".")
	if err != nil || !os.SameFile(dir, current) {
		return ErrKVMUnsafeTarget
	}
	dirFS, err := kvmWitnessFilesystem(root)
	if err != nil || dirFS.Fsid != fs.Fsid {
		return ErrKVMUnsafeTarget
	}
	return runKVMStorageWitnessFile(ctx, root, action, profile, event, output, func(file *os.File) error {
		var found syscall.Statfs_t
		if syscall.Fstatfs(int(file.Fd()), &found) != nil || found.Type != fs.Type || found.Fsid != fs.Fsid {
			return ErrKVMUnsafeTarget
		}
		return nil
	})
}

func kvmWitnessFilesystem(root *os.Root) (info syscall.Statfs_t, retErr error) {
	dir, err := root.Open(".")
	if err != nil {
		return info, ErrKVMUnsafeTarget
	}
	defer func() { retErr = errors.Join(retErr, dir.Close()) }()
	if syscall.Fstatfs(int(dir.Fd()), &info) != nil || uint32(info.Type) != 0x6969 {
		return info, ErrKVMUnsafeTarget
	}
	return info, nil
}

func readKVMStorageWitnessReadback(file *os.File, digest string) (result []byte, retErr error) {
	// 按页对齐，并为超过允许大小的读取保留一页用于检测。
	buffer, err := syscall.Mmap(-1, 0, maxKVMStorageWitnessData+os.Getpagesize(),
		syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_PRIVATE|syscall.MAP_ANON)
	if err != nil {
		return nil, errors.New("cannot allocate aligned KVM storage witness buffer")
	}
	defer func() { retErr = errors.Join(retErr, syscall.Munmap(buffer)) }()
	n, err := syscall.Pread(int(file.Fd()), buffer, 0)
	for errors.Is(err, syscall.EINTR) {
		n, err = syscall.Pread(int(file.Fd()), buffer, 0)
	}
	if err != nil || n < 1 || n > maxKVMStorageWitnessData || kvmWitnessDigest(buffer[:n]) != digest {
		return nil, errors.New("KVM storage witness direct read does not match the approved sample")
	}
	info, err := file.Stat()
	if err != nil || info.Size() != int64(n) {
		return nil, errors.New("KVM storage witness direct read was incomplete")
	}
	return bytes.Clone(buffer[:n]), nil
}
