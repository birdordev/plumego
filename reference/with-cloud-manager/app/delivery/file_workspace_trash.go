package delivery

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

const workspaceTrash = ".site-trash"
const maxTrashFileBytes = 1 << 30

type WorkspaceTrashReceipt struct {
	ID     string `json:"id"`
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256,omitempty"`
}

func TrashWorkspaceFile(profile, relative string) (WorkspaceTrashReceipt, error) {
	if !ValidWorkspacePath(relative) {
		return WorkspaceTrashReceipt{}, errSiteFiles
	}
	root, err := openWorkspace(profile)
	if err != nil {
		return WorkspaceTrashReceipt{}, err
	}
	defer func() { _ = root.Close() }()
	dir, err := openFileDestination(root, relative)
	if err != nil {
		return WorkspaceTrashReceipt{}, err
	}
	defer func() { _ = dir.Close() }()
	name := filepath.Base(relative)
	source, err := dir.Lstat(name)
	if err != nil || !source.Mode().IsRegular() || source.Size() > maxTrashFileBytes {
		return WorkspaceTrashReceipt{}, errSiteFiles
	}
	if err := root.Mkdir(workspaceTrash, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return WorkspaceTrashReceipt{}, err
	}
	trash, err := openFileDestination(root, workspaceTrash+"/entry")
	if err != nil {
		return WorkspaceTrashReceipt{}, err
	}
	defer func() { _ = trash.Close() }()
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return WorkspaceTrashReceipt{}, err
	}
	receipt := WorkspaceTrashReceipt{ID: hex.EncodeToString(nonce[:]), Path: relative, Bytes: source.Size()}
	entry := filepath.Join(workspaceTrash, receipt.ID)
	if err := trash.Mkdir(receipt.ID, 0700); err != nil {
		return WorkspaceTrashReceipt{}, err
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return WorkspaceTrashReceipt{}, err
	}
	if err := publishSiteContent(trash, filepath.Join(receipt.ID, "receipt.json"), raw); err != nil {
		return WorkspaceTrashReceipt{}, err
	}
	check, err := dir.Lstat(name)
	if err != nil || !os.SameFile(source, check) {
		return WorkspaceTrashReceipt{}, errSiteFiles
	}
	if err := root.Rename(filepath.FromSlash(relative), filepath.Join(entry, "payload")); err != nil {
		return WorkspaceTrashReceipt{}, err
	}
	return receipt, nil
}

func validTrashID(id string) bool {
	idBytes, err := hex.DecodeString(id)
	return err == nil && len(idBytes) == 16 && hex.EncodeToString(idBytes) == id
}

func openWorkspaceTrash(root *os.Root, id string) (*os.Root, WorkspaceTrashReceipt, error) {
	return openWorkspaceTrashWithMount(root, id, "")
}

func openWorkspaceTrashWithMount(root *os.Root, id string, mount workspaceBoundary) (*os.Root, WorkspaceTrashReceipt, error) {
	var receipt WorkspaceTrashReceipt
	if !validTrashID(id) {
		return nil, receipt, errSiteFiles
	}
	entry := filepath.Join(workspaceTrash, id)
	dir, err := openFileDestination(root, filepath.ToSlash(entry)+"/payload")
	if err != nil {
		return nil, receipt, err
	}
	if err := mount.checkDirectory(dir); err != nil {
		return nil, receipt, errors.Join(err, dir.Close())
	}
	var raw []byte
	if mount == "" {
		raw, err = readSiteDestination(dir, "receipt.json")
	} else {
		raw, err = readLimitedWorkspaceText(dir, "receipt.json", remoteWorkspaceTextLimit, mount)
	}
	if err != nil || json.Unmarshal(raw, &receipt) != nil || receipt.ID != id || !ValidWorkspacePath(receipt.Path) ||
		receipt.SHA256 != "" && !hexDigestPattern.MatchString(receipt.SHA256) {
		_ = dir.Close()
		return nil, WorkspaceTrashReceipt{}, errSiteFiles
	}
	return dir, receipt, nil
}

func RestoreWorkspaceTrash(profile, id string) (WorkspaceTrashReceipt, error) {
	if !validTrashID(id) {
		return WorkspaceTrashReceipt{}, errSiteFiles
	}
	root, err := openWorkspace(profile)
	if err != nil {
		return WorkspaceTrashReceipt{}, err
	}
	defer func() { _ = root.Close() }()
	dir, receipt, err := openWorkspaceTrash(root, id)
	if err != nil {
		return WorkspaceTrashReceipt{}, err
	}
	defer func() { _ = dir.Close() }()
	target, err := openFileDestination(root, receipt.Path)
	if err != nil {
		return WorkspaceTrashReceipt{}, err
	}
	defer func() { _ = target.Close() }()
	payload, err := dir.Lstat("payload")
	if err != nil || !payload.Mode().IsRegular() || payload.Size() != receipt.Bytes {
		return WorkspaceTrashReceipt{}, errSiteFiles
	}
	if receipt.SHA256 != "" {
		source, info, err := openWorkspaceRegularFile(dir, "payload")
		if err != nil {
			return WorkspaceTrashReceipt{}, err
		}
		defer func() { _ = source.Close() }()
		if !os.SameFile(payload, info) || payload.Size() != info.Size() {
			return WorkspaceTrashReceipt{}, errSiteFiles
		}
		if _, _, err := writeWorkspaceCopy(context.Background(), source, info, target, filepath.Base(receipt.Path), receipt.SHA256, nil); err != nil {
			return WorkspaceTrashReceipt{}, err
		}
		return receipt, nil
	}
	if err := copyTrashPayload(dir, target, id, filepath.Base(receipt.Path), payload); err != nil {
		return WorkspaceTrashReceipt{}, err
	}
	// Retain the trash copy until explicitly pruned; a lost response remains recoverable.
	return receipt, nil
}

func copyTrashPayload(from, target *os.Root, id, name string, expected os.FileInfo) error {
	source, err := from.Open("payload")
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()
	actual, err := source.Stat()
	if err != nil || !os.SameFile(expected, actual) {
		return errSiteFiles
	}
	staged := ".restore-" + id
	dst, err := target.OpenFile(staged, os.O_CREATE|os.O_EXCL|os.O_WRONLY, expected.Mode().Perm())
	if err != nil {
		return err
	}
	defer func() { _ = target.Remove(staged) }()
	_, copyErr := io.CopyN(dst, source, expected.Size())
	if err := errors.Join(copyErr, dst.Sync(), dst.Close()); err != nil {
		return err
	}
	check, err := source.Stat()
	if err != nil || check.Size() != expected.Size() || !check.ModTime().Equal(expected.ModTime()) {
		return errSiteFiles
	}
	if err := target.Link(staged, name); err != nil {
		return err
	}
	directory, err := target.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}
