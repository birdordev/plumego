package localruntime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const maxMountTableBytes = 256 << 10

type hostMountTable struct {
	file    *os.File
	info    os.FileInfo
	body    []byte
	entry   string
	offset  int
	enabled bool
}

func openMountTable(path string, profile managedHostMount, number string, lock bool) (table hostMountTable, retErr error) {
	dir, err := os.Lstat(filepath.Dir(path))
	if err != nil {
		return table, err
	}
	stat, ok := dir.Sys().(*syscall.Stat_t)
	if !ok || !dir.IsDir() || stat.Uid != 0 || dir.Mode().Perm()&0022 != 0 {
		return table, ErrConflict
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return table, err
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, file.Close())
		}
	}()
	if lock {
		if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			return table, err
		}
	}
	info, err := file.Stat()
	if err != nil {
		return table, err
	}
	stat, ok = info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || stat.Uid != 0 || stat.Nlink != 1 ||
		info.Mode()&^0664 != 0 || info.Mode().Perm()&0022 != 0 {
		return table, ErrConflict
	}
	// The replacement preserves mode and owner, so refuse files with ACLs or other extended metadata.
	attributes, err := syscall.Listxattr(path, nil)
	if err != nil || attributes != 0 {
		return table, errors.Join(ErrConflict, err)
	}
	body, err := io.ReadAll(io.LimitReader(file, maxMountTableBytes+1))
	if err != nil {
		return table, err
	}
	entry, offset, err := inspectMountTable(body, profile, number)
	if err != nil {
		return table, err
	}
	current, err := os.Lstat(path)
	if err != nil || !sameMountTableFile(info, current) {
		return table, errors.Join(ErrConflict, err)
	}
	return hostMountTable{file: file, info: info, body: body, entry: entry, offset: offset, enabled: offset >= 0}, nil
}

func sameMountTableFile(left, right os.FileInfo) bool {
	return os.SameFile(left, right) && left.Mode() == right.Mode() && left.Size() == right.Size() &&
		left.ModTime().Equal(right.ModTime()) && left.Sys().(*syscall.Stat_t).Ctim == right.Sys().(*syscall.Stat_t).Ctim
}

func inspectMountTable(body []byte, profile managedHostMount, number string) (string, int, error) {
	if len(body) > maxMountTableBytes || len(body) > 0 && body[len(body)-1] != '\n' || bytes.IndexByte(body, 0) >= 0 {
		return "", -1, ErrConflict
	}
	options := "rw,nosuid,nodev,noexec,nofail,x-systemd.device-timeout=15s"
	if profile.ReadOnly {
		options = "ro,noload,nosuid,nodev,noexec,nofail,x-systemd.device-timeout=15s"
	}
	entry := fmt.Sprintf("UUID=%s\t%s\text4\t%s\t0\t0 # plumego:%s\n", profile.UUID, profile.path, options, profile.Name)
	offset, cursor := -1, 0
	for line := range strings.SplitAfterSeq(string(body), "\n") {
		start := cursor
		cursor += len(line)
		content := strings.TrimSpace(line)
		if content == "" || strings.HasPrefix(content, "#") {
			continue
		}
		fields := strings.Fields(content)
		if len(fields) < 4 {
			return "", -1, ErrConflict
		}
		if line == entry && offset == -1 {
			offset = start
			continue
		}
		target := filepath.Clean(mountUnescape.Replace(fields[1]))
		if resolved, err := filepath.EvalSymlinks(target); err == nil {
			target = resolved
		}
		if target == profile.path || strings.HasPrefix(target, profile.path+"/") ||
			mountTableSourceMatches(mountUnescape.Replace(fields[0]), profile, number) ||
			strings.HasSuffix(strings.TrimSpace(line), "# plumego:"+profile.Name) {
			return "", -1, ErrConflict
		}
	}
	if offset == -1 && len(body)+len(entry) > maxMountTableBytes {
		return "", -1, ErrConflict
	}
	return entry, offset, nil
}

func mountTableSourceMatches(source string, profile managedHostMount, number string) bool {
	if key, value, found := strings.Cut(source, "="); found {
		value = strings.Trim(value, "\"")
		switch key {
		case "UUID":
			return strings.EqualFold(value, profile.UUID)
		case "LABEL":
			source = filepath.Join("/dev/disk/by-label", value)
		case "PARTUUID":
			source = filepath.Join("/dev/disk/by-partuuid", value)
		case "PARTLABEL":
			source = filepath.Join("/dev/disk/by-partlabel", value)
		}
	}
	if source == profile.Device || strings.EqualFold(source, "/dev/disk/by-uuid/"+profile.UUID) {
		return true
	}
	if !strings.HasPrefix(source, "/dev/") {
		return false
	}
	info, err := os.Stat(source)
	if err != nil || info.Mode()&os.ModeDevice == 0 || info.Mode()&os.ModeCharDevice != 0 {
		return false
	}
	return linuxDeviceNumber(info.Sys().(*syscall.Stat_t).Rdev) == number
}

func (t hostMountTable) fingerprint() string {
	return digest(fmt.Appendf(nil, "%d\x00%d\x00%s", t.info.Mode(), t.info.Sys().(*syscall.Stat_t).Gid, t.body))
}

func (t hostMountTable) replace(ctx context.Context, path string, profile managedHostMount, number string) (sent bool, retErr error) {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return false, err
	}
	defer func() { retErr = errors.Join(retErr, dir.Close()) }()
	temp, err := os.CreateTemp(filepath.Dir(path), ".plumego-fstab-*")
	if err != nil {
		return false, err
	}
	defer func() {
		if !sent {
			retErr = errors.Join(retErr, os.Remove(temp.Name()))
		}
	}()
	var next []byte
	if t.enabled {
		next = bytes.Join([][]byte{t.body[:t.offset], t.body[t.offset+len(t.entry):]}, nil)
	} else {
		next = append(bytes.Clone(t.body), t.entry...)
	}
	if err := writeMountTable(temp, next, t.info); err != nil {
		return false, err
	}
	current, err := openMountTable(path, profile, number, false)
	if err != nil {
		return false, err
	}
	err = current.file.Close()
	if !sameMountTableFile(t.info, current.info) || !bytes.Equal(current.body, t.body) || err != nil || ctx.Err() != nil {
		return false, errors.Join(ErrConflict, err, ctx.Err())
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		return false, err
	}
	return true, dir.Sync()
}

func writeMountTable(file *os.File, body []byte, original os.FileInfo) (retErr error) {
	defer func() { retErr = errors.Join(retErr, file.Close()) }()
	stat := original.Sys().(*syscall.Stat_t)
	if err := file.Chown(int(stat.Uid), int(stat.Gid)); err != nil {
		return err
	}
	if err := file.Chmod(original.Mode().Perm()); err != nil {
		return err
	}
	if _, err := file.Write(body); err != nil {
		return err
	}
	return file.Sync()
}
