package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

func verifyProjectArchiveShadow(record projectRegistryArchive, version string, raw []byte) error {
	var profile ProjectReleaseProfile
	if err := decodeSiteJSON(raw, &profile); err != nil {
		return err
	}
	canonical, err := json.Marshal(profile)
	if err != nil {
		return err
	}
	for _, entry := range record.Profiles {
		if entry.Version == version && bytes.Equal(entry.Profile, canonical) {
			return nil
		}
	}
	return errProjectRelease
}

func checkProjectArchiveShadows(registry *os.Root, record projectRegistryArchive, remove bool) error {
	for _, entry := range record.Profiles {
		name := projectRegistrationName(record.Name, entry.Version)
		raw, err := readSiteDestination(registry, name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := verifyProjectArchiveShadow(record, entry.Version, raw); err != nil {
			return err
		}
		if remove {
			if err := registry.Remove(name); err != nil {
				return err
			}
		}
	}
	if remove {
		return syncWorkspaceFolder(registry)
	}
	return nil
}

func ensureProjectHistoryDirectory(registry *os.Root) error {
	if err := registry.Mkdir(projectHistoryDirectory, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := registry.Lstat(projectHistoryDirectory)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.Join(errProjectRelease, err)
	}
	return nil
}

func retainedProjectDataPath(identity string) string {
	return filepath.Join(projectHistoryDirectory, "data-"+identity)
}

func verifyRetainedProjectData(registry *os.Root, name, identity string) error {
	info, err := registry.Lstat(projectHistoryDirectory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 || !hexDigestPattern.MatchString(identity) {
		return errors.Join(errProjectRelease, err)
	}
	raw, err := readSiteDestination(registry, retainedProjectDataPath(identity))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || string(raw) != name {
		return errors.Join(ErrProjectReleaseIneligible, err)
	}
	return nil
}

// ExecuteProjectReclaim 以归档项目日志目录为提交点释放登记容量。
func ExecuteProjectReclaim(ctx context.Context, registryPath, id string, target ProjectReleaseDescriptor,
	policy ProjectReclaimPolicy, approvedSHA string, retention time.Duration, execute bool, authorize func(context.Context) error,
) (_ string, _ bool, retErr error) {
	intent := ProjectReclaimIntent(target, policy)
	if !identifier(id) || !target.Valid() || !policy.Valid() || approvedSHA != intent.SHA256 {
		return "", false, restorePhase("plan", errProjectRelease)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	registry, lock, err := lockDeliveryDirectory(ctx, registryPath, errProjectRelease)
	if err != nil {
		return "", false, restorePhase("registry", err)
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), registry.Close()) }()
	prior, err := readProjectRegistryArchive(registry, target.Name)
	if err == nil {
		if prior.OperationID != id || prior.Approval != approvedSHA || prior.Policy != policy {
			return "", false, restorePhase("readback", errProjectRelease)
		}
		if err := checkProjectArchiveShadows(registry, prior, false); err != nil {
			return "", false, restorePhase("readback", err)
		}
		return "reclaimed", false, nil
	}
	if !errors.Is(err, os.ErrNotExist) || errors.Is(err, errProjectRelease) {
		return "", false, restorePhase("readback", err)
	}
	if !execute {
		return "", false, nil
	}
	if authorize == nil || time.Now().Before(policy.ProtectUntil) {
		return "", false, restorePhase("authorization", ErrProjectReleaseIneligible)
	}
	profile := filepath.Join(registryPath, projectRegistrationName(target.Name, target.Version))
	n, err := retirementCandidate(profile)
	if err != nil || n.descriptor() != target {
		return "", false, restorePhase("profile", errors.Join(errProjectRelease, err))
	}
	journal, journalLock, err := lockDeliveryDirectory(ctx, n.Journal, errProjectRelease)
	if err != nil {
		return "", false, restorePhase("journal", err)
	}
	defer func() { retErr = errors.Join(retErr, journalLock.Close(), journal.Close()) }()
	units, err := os.OpenRoot(systemUnitDirectory)
	if err != nil {
		return "", false, restorePhase("unit_directory", err)
	}
	defer func() { retErr = errors.Join(retErr, units.Close()) }()
	verify := func() ([]projectReclaimProfile, error) {
		if err := n.verifyRetiredUnit(ctx, units); err != nil {
			return nil, err
		}
		current, profiles, err := n.projectReclaimPolicy(registry, units, retention)
		if err != nil || current != policy {
			return nil, errors.Join(errProjectRelease, err)
		}
		return profiles, nil
	}
	if _, err := verify(); err != nil {
		return "", false, restorePhase("baseline", err)
	}
	if err := authorize(ctx); err != nil {
		return "", false, restorePhase("authorization", err)
	}
	profiles, err := verify()
	if err != nil {
		return "", false, restorePhase("baseline", err)
	}
	record := projectRegistryArchive{Name: target.Name, OperationID: id, Approval: approvedSHA, Policy: policy, Profiles: profiles}
	if err := commitProjectRegistryArchive(ctx, registry, journal, n, record); err != nil {
		return "", true, restorePhase("archive", err)
	}
	committed, err := readProjectRegistryArchive(registry, target.Name)
	if err != nil || committed.OperationID != id || committed.Approval != approvedSHA || committed.Policy != policy {
		return "", true, restorePhase("readback", errors.Join(errProjectRelease, err))
	}
	return "reclaimed", true, restorePhase("archive_cleanup", checkProjectArchiveShadows(registry, record, true))
}

func commitProjectRegistryArchive(ctx context.Context, registry, journal *os.Root, n nativeRelease, record projectRegistryArchive) error {
	if err := ensureProjectHistoryDirectory(registry); err != nil {
		return err
	}
	raw, err := json.Marshal(record)
	if err != nil || len(raw) > siteFileLimit {
		return errors.Join(errProjectRelease, err)
	}
	// 索引固定在日志目录内，移动整个目录后归档与登记容量在同一步生效。
	staged, err := readSiteDestination(journal, projectArchiveIndex)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := publishSiteContent(journal, projectArchiveIndex, raw); err != nil {
			return err
		}
	case err != nil:
		return err
	case !bytes.Equal(staged, raw):
		if err := replaceProjectUnit(journal, projectArchiveIndex, raw, false); err != nil {
			return err
		}
	}
	// 归档前保存数据目录的专属身份，释放版本名额后也不能被其他项目引用。
	if err := verifyRetainedProjectData(registry, n.Name, n.DataIdentity); err != nil {
		return err
	}
	reserved := retainedProjectDataPath(n.DataIdentity)
	if _, err := registry.Lstat(reserved); errors.Is(err, os.ErrNotExist) {
		if err := publishSiteContent(registry, reserved, []byte(n.Name)); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	dest := projectHistoryPath(registry.Name(), n.Name)
	if _, err := registry.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return errors.Join(errProjectRelease, err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := registry.Rename(filepath.Base(n.Journal), dest); err != nil {
		return err
	}
	history, err := registry.OpenRoot(projectHistoryDirectory)
	if err != nil {
		return err
	}
	return errors.Join(syncWorkspaceFolder(history), history.Close(), syncWorkspaceFolder(registry))
}
