package delivery

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const ProjectDataBackup = "backup-data"
const projectDataSnapshotEngine = "project-data"

type ProjectDataBackupPolicy struct {
	RepositorySHA string `json:"repository_sha256"`
	RegistrySHA   string `json:"registry_sha256"`
	RetiredSHA    string `json:"retired_sha256"`
}

func (p ProjectDataBackupPolicy) Valid() bool {
	return hexDigestPattern.MatchString(p.RepositorySHA) && hexDigestPattern.MatchString(p.RegistrySHA) &&
		hexDigestPattern.MatchString(p.RetiredSHA)
}

type ProjectDataBackupEvidence struct {
	ID             string `json:"id"`
	ManifestSHA256 string `json:"manifest_sha256"`
	PayloadSHA256  string `json:"payload_sha256"`
	Bytes          int64  `json:"bytes"`
}

func (e ProjectDataBackupEvidence) Valid() bool {
	return strings.HasPrefix(e.ID, "project-data-") && namePattern.MatchString(e.ID) &&
		hexDigestPattern.MatchString(e.ManifestSHA256) && hexDigestPattern.MatchString(e.PayloadSHA256) &&
		e.Bytes > 0 && e.Bytes <= maxSnapshotBytes
}

// ProjectDataSnapshotID 从原审批编号生成可重复结算的恢复点编号。
func ProjectDataSnapshotID(operationID string) string {
	return "project-data-" + sum([]byte(operationID))[:40]
}

func ProjectDataBackupIntent(target ProjectReleaseDescriptor, policy ProjectDataBackupPolicy, treeSHA, snapshot string) ProjectReleaseIntent {
	baseline := sum([]byte(strings.Join([]string{target.Generation, policy.RepositorySHA, policy.RegistrySHA, policy.RetiredSHA,
		treeSHA, snapshot}, "\x00")))
	return ProjectReleaseIntent{Name: target.Name, Version: target.Version, Action: ProjectDataBackup,
		ArtifactSHA256: target.ArtifactSHA256, BaselineSHA256: baseline,
		SHA256: sum([]byte("plumego-project-data-backup-v1\x00" + baseline + "\x00" + target.ArtifactSHA256))}
}

func archivedProjectBackupCandidate(registry *os.Root, name string) (nativeRelease, projectRegistryArchive, error) {
	archive, err := readProjectRegistryArchive(registry, name)
	if err != nil {
		return nativeRelease{}, archive, err
	}
	var profile ProjectReleaseProfile
	if err := decodeSiteJSON(archive.Profiles[0].Profile, &profile); err != nil {
		return nativeRelease{}, archive, err
	}
	host, err := ServiceHostIdentity()
	boot, bootErr := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil || bootErr != nil || host != profile.HostSHA256 || len(strings.TrimSpace(string(boot))) != 36 ||
		profile.Configuration == nil || profile.Journal != projectRegistrationJournal(registry.Name(), name) ||
		profile.Name != name || profile.Configuration.Name != name || profile.Version != profile.Configuration.Version ||
		!validUnitPath(profile.Systemctl) || !validUnitPath(profile.Configuration.Data) ||
		!hexDigestPattern.MatchString(profile.DataIdentity) {
		return nativeRelease{}, archive, errors.Join(ErrProjectReleaseIneligible, err, bootErr)
	}
	project := *profile.Configuration
	unit, err := composeProjectUnit(project, func(path, digest string, _ bool) error {
		if !safeAbsolute(path) || !hexDigestPattern.MatchString(digest) {
			return errProjectRelease
		}
		return nil
	})
	if err != nil {
		return nativeRelease{}, archive, err
	}
	n := nativeRelease{ProjectReleaseProfile: profile, boot: strings.TrimSpace(string(boot))}
	err = n.bindProjectUnit(project, unit)
	return n, archive, err
}

func projectDataBackupScope(ctx context.Context, registry, units *os.Root, name, repository string) (nativeRelease, ProjectDataBackupPolicy, error) {
	n, policy, err := projectDataProtectionScope(ctx, registry, units, name, repository)
	if err != nil {
		return n, policy, err
	}
	if projectDataIdentity(n.Configuration.Data) == n.DataIdentity {
		return n, policy, nil
	}
	if _, statErr := os.Lstat(n.Configuration.Data); errors.Is(statErr, os.ErrNotExist) {
		marker := filepath.Join(projectHistoryPath(registry.Name(), name), projectDataReclaimApproval)
		if _, err := registry.Lstat(marker); err == nil {
			return n, policy, os.ErrNotExist
		} else if !errors.Is(err, os.ErrNotExist) {
			return n, policy, err
		}
	} else if statErr != nil {
		return n, policy, statErr
	}
	return n, policy, ErrProjectReleaseIneligible
}

func projectDataProtectionScope(ctx context.Context, registry, units *os.Root, name, repository string) (nativeRelease, ProjectDataBackupPolicy, error) {
	n, archive, err := archivedProjectBackupCandidate(registry, name)
	if err != nil {
		return n, ProjectDataBackupPolicy{}, err
	}
	if err := n.verifyRetiredUnit(ctx, units); err != nil {
		return n, ProjectDataBackupPolicy{}, err
	}
	retired, err := retiredProjectProtection(units, name, time.Second)
	if err != nil || retired.RetiredSHA != archive.Policy.RetiredSHA {
		return n, ProjectDataBackupPolicy{}, errors.Join(ErrProjectReleaseIneligible, err)
	}
	if err := verifyNativeReclaimOwnedPath(repository); err != nil {
		return n, ProjectDataBackupPolicy{}, err
	}
	if err := verifyNativeReclaimOwnedPath(filepath.Dir(n.Configuration.Data)); err != nil {
		return n, ProjectDataBackupPolicy{}, err
	}
	if !disjointSnapshotLocations(repository, n.Configuration.Data) || !disjointSnapshotLocations(repository, registry.Name()) {
		return n, ProjectDataBackupPolicy{}, ErrProjectReleaseIneligible
	}
	identity := projectDataIdentity(repository)
	if identity == "" {
		return n, ProjectDataBackupPolicy{}, ErrProjectReleaseIneligible
	}
	return n, ProjectDataBackupPolicy{RepositorySHA: sum([]byte(repository + "\x00" + identity)),
		RegistrySHA: archive.Approval, RetiredSHA: retired.RetiredSHA}, nil
}

func DescribeProjectDataBackup(ctx context.Context, registryPath, name, repository string, includeTree bool) (_ ProjectReleaseDescriptor, _ ProjectDataBackupPolicy, _ string, retErr error) {
	if !ValidNativeProjectName(name) {
		return ProjectReleaseDescriptor{}, ProjectDataBackupPolicy{}, "", ErrProjectReleaseIneligible
	}
	if err := privateDirectory(registryPath); err != nil {
		return ProjectReleaseDescriptor{}, ProjectDataBackupPolicy{}, "", err
	}
	registry, err := os.OpenRoot(registryPath)
	if err != nil {
		return ProjectReleaseDescriptor{}, ProjectDataBackupPolicy{}, "", err
	}
	defer func() { retErr = errors.Join(retErr, registry.Close()) }()
	units, err := os.OpenRoot(systemUnitDirectory)
	if err != nil {
		return ProjectReleaseDescriptor{}, ProjectDataBackupPolicy{}, "", err
	}
	defer func() { retErr = errors.Join(retErr, units.Close()) }()
	n, policy, err := projectDataBackupScope(ctx, registry, units, name, repository)
	if err != nil || !includeTree {
		return n.descriptor(), policy, "", err
	}
	tree, err := n.projectDataTree(ctx)
	return n.descriptor(), policy, tree, err
}

func (n nativeRelease) projectDataTree(ctx context.Context) (_ string, retErr error) {
	path := n.Configuration.Data
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	defer func() { retErr = errors.Join(retErr, parent.Close()) }()
	if projectDataIdentity(path) != n.DataIdentity {
		return "", ErrProjectReleaseIneligible
	}
	tree, err := nativeReclaimContents(ctx, parent, filepath.Base(path))
	if err != nil || projectDataIdentity(path) != n.DataIdentity {
		return "", errors.Join(ErrProjectReleaseIneligible, err)
	}
	return sum([]byte(n.DataIdentity + "\x00" + tree)), nil
}

func (n nativeRelease) writeProjectDataTree(ctx context.Context, out io.Writer) (retErr error) {
	root, err := os.OpenRoot(n.Configuration.Data)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	info, statErr := dir.Stat()
	mount, mountErr := detectWorkspaceMount(dir)
	if err := errors.Join(statErr, mountErr, dir.Close()); err != nil {
		return err
	}
	id, _ := workspaceRangeStat(info)
	if id == "" || sum([]byte(id)) != n.DataIdentity {
		return ErrProjectReleaseIneligible
	}
	return backupSnapshotTree(ctx, root, out, validProjectDataPath, mount)
}

func validProjectDataPath(path string) bool {
	if !fs.ValidPath(path) || path == "." || len(path) > 512 {
		return false
	}
	for part := range strings.SplitSeq(path, "/") {
		if len(part) > 255 || strings.ContainsAny(part, "\x00\\\r\n") {
			return false
		}
	}
	return true
}
