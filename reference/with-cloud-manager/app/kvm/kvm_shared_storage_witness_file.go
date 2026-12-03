//go:build linux || darwin

package kvmapp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"syscall"
	"time"

	"with-cloud-manager/internal/kvm"
)

func runKVMStorageWitnessFile(ctx context.Context, root *os.Root, action string, profile kvmStorageWitnessProfile,
	event kvm.StorageWitnessObservation, output io.Writer, checkFile func(*os.File) error) (retErr error) {
	if !kvmUnitName.MatchString(profile.Trial) || event.Witness != profile.Trial+".lock" {
		return ErrKVMUnsafeTarget
	}
	var original os.FileInfo
	if action != "prime" {
		var err error
		original, err = root.Lstat(event.Witness)
		if err != nil || !original.Mode().IsRegular() {
			return ErrKVMUnsafeTarget
		}
	}
	openFlags := syscall.O_NONBLOCK
	switch action {
	case "read":
		openFlags |= os.O_RDONLY | kvmStorageWitnessReadFlag
	case "hold", "contend":
		openFlags |= os.O_RDWR
	case "prime":
		openFlags |= os.O_RDWR | os.O_CREATE | os.O_EXCL
	default:
		return errors.New("unsupported KVM shared storage file witness action")
	}
	file, err := root.OpenFile(event.Witness, openFlags, 0600)
	if err != nil {
		return errors.New("cannot open KVM storage witness file")
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || (original != nil && !os.SameFile(original, info)) {
		return ErrKVMUnsafeTarget
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 {
		return ErrKVMUnsafeTarget
	}
	if err := checkFile(file); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if action == "read" {
		data, err := readKVMStorageWitnessReadback(file, profile.Digest)
		if err != nil {
			return err
		}
		return writeKVMStorageWitnessBytes(output, data)
	}

	encoder := json.NewEncoder(output)
	report := func(action, outcome, digest string) error {
		event.At, event.Action, event.Outcome, event.Digest = time.Now().UTC(), action, outcome, digest
		return encoder.Encode(event)
	}
	lockErr := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if action == "contend" {
		if errors.Is(lockErr, syscall.EWOULDBLOCK) {
			return report("contend", "blocked", "")
		}
		if lockErr != nil {
			return errors.New("cannot test KVM storage witness lock")
		}
		unlockErr := syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		return errors.Join(errors.New("KVM storage contender unexpectedly acquired the lock"), report("contend", "acquired", ""), unlockErr)
	}
	if lockErr != nil {
		return errors.New("cannot acquire KVM storage witness lock")
	}
	hold := time.Duration(profile.HoldSeconds) * time.Second
	deadline := time.Now().Add(hold)
	timeout := time.NewTimer(hold)
	defer timeout.Stop()
	if action == "hold" {
		if _, err := readKVMStorageWitnessData(file, profile.Digest); err != nil {
			return err
		}
	}
	if err := report("acquire", "acquired", ""); err != nil {
		return err
	}
	if action == "prime" {
		if err := writeKVMStorageWitnessBytes(file, profile.Sample); err != nil {
			return err
		}
		if err := file.Sync(); err != nil {
			return errors.New("cannot sync KVM storage witness sample")
		}
		if err := syncKVMDirectory(root, "."); err != nil {
			return errors.New("cannot sync KVM storage witness directory")
		}
		if err := report("checkpoint", "synced", profile.Digest); err != nil {
			return err
		}
	}
	select {
	case <-timeout.C:
		return errors.New("KVM storage witness hold expired")
	case <-ctx.Done():
		if err := syscall.Flock(int(file.Fd()), syscall.LOCK_UN); err != nil {
			return errors.New("cannot release KVM storage witness lock")
		}
		if !time.Now().Before(deadline) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return errors.New("KVM storage witness hold expired")
		}
		return report("release", "released", "")
	}
}

func readKVMStorageWitnessData(file *os.File, digest string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(file, maxKVMStorageWitnessData+1))
	if err != nil || len(data) == 0 || len(data) > maxKVMStorageWitnessData || kvmWitnessDigest(data) != digest {
		return nil, errors.New("KVM storage witness readback does not match the approved sample")
	}
	return data, nil
}

func writeKVMStorageWitnessBytes(output io.Writer, data []byte) error {
	n, err := output.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}
