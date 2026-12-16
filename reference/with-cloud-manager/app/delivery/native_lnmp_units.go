package delivery

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"slices"
)

const lnmpSystemUnitDirectory = "/etc/systemd/system"

func openLNMPSystemUnits(ctx context.Context) (*os.Root, *os.File, error) {
	root, err := openLNMPConfigRoot(lnmpSystemUnitDirectory)
	if err != nil {
		return nil, nil, err
	}
	lock, err := root.Open(".")
	if err != nil {
		return nil, nil, errors.Join(err, root.Close())
	}
	if err := waitForDeliveryLock(ctx, lock); err != nil {
		return nil, nil, errors.Join(err, lock.Close(), root.Close())
	}
	return root, lock, nil
}

func openLNMPConfigRoot(path string) (*os.Root, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(".")
	current, currentErr := os.Lstat(path)
	if err != nil || currentErr != nil || !current.IsDir() || current.Mode().Perm()&0022 != 0 ||
		!lnmpRootOwned(current) || !os.SameFile(info, current) {
		return nil, errors.Join(errLNMPRelease, err, currentErr, root.Close())
	}
	return root, nil
}

func verifyLNMPUnitBaseline(root *os.Root, units []string, baseline map[string]string) error {
	for _, unit := range units {
		body, exists, err := readLNMPInstalledFile(root, unit)
		expected, known := baseline[unit]
		if err != nil || exists != known || body != expected {
			return errors.Join(errLNMPRelease, err)
		}
	}
	return nil
}

func (r nativeLNMPRelease) installConfig() (retErr error) {
	root, err := openLNMPConfigRoot(r.site.Config)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	for name, desired := range r.files {
		if slices.Contains(r.units, name) {
			continue
		}
		actual, exists, err := readLNMPInstalledFile(root, name)
		if err != nil || exists && actual != desired {
			return errors.Join(errLNMPRelease, err)
		}
		if !exists {
			if err := writeLNMPInstalledFile(root, name, desired, false); err != nil {
				return err
			}
		}
	}
	return syncWorkspaceFolder(root)
}

func replaceLNMPUnits(root *os.Root, units []string, desired, previous map[string]string) error {
	for _, name := range units {
		current, exists, err := readLNMPInstalledFile(root, name)
		now, want := desired[name]
		old, was := previous[name]
		if err != nil {
			return err
		}
		if exists == want && current == now {
			continue
		}
		if exists != was || current != old {
			return errLNMPRelease
		}
		if !want {
			if err := root.Remove(name); err != nil {
				return err
			}
			continue
		}
		if err := writeLNMPInstalledFile(root, name, now, exists); err != nil {
			return err
		}
	}
	return syncWorkspaceFolder(root)
}

func writeLNMPInstalledFile(root *os.Root, name, body string, replace bool) (retErr error) {
	temp := ".plumego-lnmp-" + rand.Text()
	file, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if err := root.Remove(temp); err != nil && !errors.Is(err, os.ErrNotExist) {
			retErr = errors.Join(retErr, err)
		}
	}()
	_, writeErr := io.WriteString(file, body)
	if err := errors.Join(writeErr, file.Chmod(0644), file.Sync(), file.Close()); err != nil {
		return err
	}
	if replace {
		return root.Rename(temp, name)
	}
	return root.Link(temp, name)
}

func readLNMPInstalledFile(root *os.Root, name string) (_ string, _ bool, retErr error) {
	before, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil || !before.Mode().IsRegular() || before.Mode().Perm()&0022 != 0 ||
		!lnmpRootOwned(before) || before.Size() > 64<<10 {
		return "", false, errors.Join(errLNMPRelease, err)
	}
	file, err := openWorkspaceReadOnly(root, name)
	if err != nil {
		return "", false, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	current, err := file.Stat()
	if err != nil || !os.SameFile(before, current) {
		return "", false, errors.Join(errLNMPRelease, err)
	}
	raw, err := io.ReadAll(io.LimitReader(file, (64<<10)+1))
	if err != nil || int64(len(raw)) != before.Size() {
		return "", false, errors.Join(errLNMPRelease, err)
	}
	return string(raw), true, nil
}
