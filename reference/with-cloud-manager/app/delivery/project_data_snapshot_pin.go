package delivery

import (
	"errors"
	"os"
	"strings"
)

const projectDataPinPrefix = ".project-data-pin-"

func (r *snapshotRepository) pinProjectData(snapshot ProjectDataBackupEvidence) (retErr error) {
	if !snapshot.Valid() {
		return ErrProjectReleaseIneligible
	}
	root, err := r.recoveryPointRoot(true)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	if err := publishProtectedMarker(root, projectDataPinPrefix+snapshot.ID, snapshot.ManifestSHA256); err != nil {
		return err
	}
	return syncWorkspaceFolder(r.root)
}

func (r *snapshotRepository) requireProjectDataPin(snapshot ProjectDataBackupEvidence) (retErr error) {
	root, err := r.recoveryPointRoot(false)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	pinned, err := protectedMarker(root, projectDataPinPrefix+snapshot.ID, snapshot.ManifestSHA256)
	if !pinned || err != nil {
		return errors.Join(ErrProjectReleaseIneligible, err)
	}
	return nil
}

func readProjectDataPin(root *os.Root, name string) (SnapshotRetentionPin, error) {
	id := strings.TrimPrefix(name, projectDataPinPrefix)
	raw, err := readSiteDestination(root, name)
	if err != nil || !strings.HasPrefix(id, "project-data-") || !namePattern.MatchString(id) ||
		!hexDigestPattern.Match(raw) {
		return SnapshotRetentionPin{}, errors.Join(ErrProjectReleaseIneligible, err)
	}
	return SnapshotRetentionPin{ID: id, ManifestSHA256: string(raw)}, nil
}
