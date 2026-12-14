package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

var errIntegrityQuarantine = errors.New("invalid or inconsistent site quarantine")

type IntegrityQuarantineReceipt struct {
	PreparedAt time.Time `json:"prepared_at"`
	ID         string    `json:"id"`
	Path       string    `json:"path"`
	SHA256     string    `json:"sha256"`
	Bytes      int64     `json:"bytes"`
	Mode       uint32    `json:"original_mode"`
	State      string    `json:"state"`
}

type integrityQuarantineRecord struct {
	IntegrityQuarantineReceipt
	Approval string `json:"approval_sha256,omitempty"`
	Scope    string `json:"scope_sha256"`
	Identity string `json:"file_identity_sha256"`
}

type integrityQuarantine struct {
	parent, vault                    *os.Root
	rootPath, vaultPath, site, scope string
	profile                          IntegrityProfile
	mount                            workspaceBoundary
	lock                             *os.File
}

func openIntegrityQuarantine(ctx context.Context, config, vaultPath string) (_ *integrityQuarantine, retErr error) {
	profile, scope, err := loadIntegrityProfile(config)
	if err != nil {
		return nil, err
	}
	if err := privateDirectory(vaultPath); err != nil {
		return nil, err
	}
	vaultPath, err = filepath.EvalSymlinks(vaultPath)
	if err != nil {
		return nil, err
	}
	parentPath := filepath.Dir(profile.Root)
	if profile.Root == vaultPath || filepath.Dir(vaultPath) != parentPath || privateDirectory(parentPath) != nil {
		return nil, errIntegrityQuarantine
	}
	parent, err := os.OpenRoot(parentPath)
	if err != nil {
		return nil, err
	}
	q := &integrityQuarantine{parent: parent, site: filepath.Base(profile.Root), scope: scope, profile: profile,
		rootPath: profile.Root, vaultPath: vaultPath}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, q.close())
		}
	}()
	q.vault, err = openQuarantineDirectory(parent, filepath.Base(vaultPath))
	if err != nil {
		return nil, err
	}
	q.lock, err = q.vault.Open(".")
	if err != nil {
		return nil, err
	}
	if err := waitForDeliveryLock(ctx, q.lock); err != nil {
		return nil, err
	}
	q.mount, err = detectWorkspaceMount(q.lock)
	if err != nil {
		return nil, err
	}
	if err := q.mount.checkDirectory(parent); err != nil {
		return nil, err
	}
	return q, nil
}

func (q *integrityQuarantine) close() error {
	var err error
	if q.lock != nil {
		err = q.lock.Close()
	}
	if q.vault != nil {
		err = errors.Join(err, q.vault.Close())
	}
	return errors.Join(err, q.parent.Close())
}

func (q *integrityQuarantine) sourcePath(path string) string {
	return filepath.ToSlash(filepath.Join(q.site, filepath.FromSlash(path)))
}

func (q *integrityQuarantine) covered(path string) bool {
	return validIntegrityTreePath(path) && (slices.Contains(q.profile.Paths, path) ||
		slices.ContainsFunc(q.profile.Directories, func(scope string) bool { return strings.HasPrefix(path, scope+"/") }))
}

func (q *integrityQuarantine) source(path string) (*os.Root, error) {
	source, err := openQuarantineDirectory(q.parent, filepath.Dir(q.sourcePath(path)))
	if err != nil {
		return nil, err
	}
	if err := q.mount.checkDirectory(source); err != nil {
		return nil, errors.Join(err, source.Close())
	}
	return source, nil
}

func openQuarantineDirectory(root *os.Root, path string) (*os.Root, error) {
	for part := path; ; part = filepath.Dir(part) {
		info, err := root.Lstat(part)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() || info.Mode().Perm()&0077 != 0 || !quarantineOperatorOwns(info) {
			return nil, errIntegrityQuarantine
		}
		if part == "." {
			return root.OpenRoot(path)
		}
	}
}

func (q *integrityQuarantine) load(id string) (integrityQuarantineRecord, error) {
	var record integrityQuarantineRecord
	if !namePattern.MatchString(id) {
		return record, errIntegrityQuarantine
	}
	raw, err := readSiteDestination(q.vault, id+".json")
	if err != nil {
		return record, err
	}
	if err := decodeSiteJSON(raw, &record); err != nil {
		return record, err
	}
	if record.ID != id || record.Scope != q.scope || !q.covered(record.Path) ||
		!hexDigestPattern.MatchString(record.SHA256) || !hexDigestPattern.MatchString(record.Identity) ||
		record.Approval != "" && !hexDigestPattern.MatchString(record.Approval) ||
		record.PreparedAt.IsZero() || record.Bytes < 0 || record.Bytes > maxIntegrityBytes || record.Mode > 0777 {
		return record, errIntegrityQuarantine
	}
	return record, nil
}

func (q *integrityQuarantine) file(ctx context.Context, root *os.Root, name, digest string) (*os.File, os.FileInfo, string, error) {
	file, info, err := openWorkspaceRegularFile(root, name)
	if err != nil {
		return nil, nil, "", err
	}
	identity, _ := workspaceRangeStat(info)
	if identity == "" || !singleQuarantineLink(info) || !quarantineOperatorOwns(info) ||
		info.Mode().Perm()&0022 != 0 || info.Size() > maxIntegrityBytes {
		return nil, nil, "", errors.Join(errIntegrityQuarantine, file.Close())
	}
	if err := q.mount.check(file); err != nil {
		return nil, nil, "", errors.Join(err, file.Close())
	}
	if err := streamWorkspaceCopy(ctx, io.Discard, file, info, digest); err != nil {
		return nil, nil, "", errors.Join(err, file.Close())
	}
	if err := verifyQuarantineEntry(root, name, info); err != nil {
		return nil, nil, "", errors.Join(err, file.Close())
	}
	return file, info, sum([]byte(identity)), nil
}

func verifyQuarantineEntry(root *os.Root, name string, info os.FileInfo) error {
	current, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !os.SameFile(info, current) || !singleQuarantineLink(current) ||
		workspaceRangeRevision(info) != workspaceRangeRevision(current) {
		return errIntegrityQuarantine
	}
	return nil
}

func (q *integrityQuarantine) prepare(record integrityQuarantineRecord) error {
	body, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return publishSiteContent(q.vault, record.ID+".json", body)
}

func newQuarantineRecord(scope, id, path, digest, identity string, info os.FileInfo) integrityQuarantineRecord {
	return integrityQuarantineRecord{
		Scope: scope, Identity: identity,
		IntegrityQuarantineReceipt: IntegrityQuarantineReceipt{PreparedAt: time.Now().UTC(), ID: id, Path: path,
			SHA256: digest, Bytes: info.Size(), Mode: uint32(info.Mode().Perm()), State: "prepared"},
	}
}

func (q *integrityQuarantine) sealed(id string) (bool, error) {
	body, err := readSiteDestination(q.vault, id+".sealed")
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if string(body) != "sealed\n" {
		return false, errIntegrityQuarantine
	}
	return true, nil
}
