package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const ProjectReclaim = "reclaim"

const projectHistoryDirectory = "history"
const projectArchiveIndex = "registry-archive.json"

// ProjectReclaimPolicy 绑定现场退役记录、版本清单和保留期限。
type ProjectReclaimPolicy struct {
	ProtectUntil time.Time `json:"protect_until"`
	RetiredSHA   string    `json:"retired_sha256"`
	ProfilesSHA  string    `json:"profiles_sha256"`
	Versions     int       `json:"versions"`
}

func (p ProjectReclaimPolicy) Valid() bool {
	return !p.ProtectUntil.IsZero() && p.ProtectUntil.Location() == time.UTC && p.ProtectUntil.Nanosecond() == 0 &&
		hexDigestPattern.MatchString(p.RetiredSHA) && hexDigestPattern.MatchString(p.ProfilesSHA) &&
		p.Versions >= 1 && p.Versions <= MaxProjectReleaseProfiles
}

type projectReclaimProfile struct {
	Version string          `json:"version"`
	Profile json.RawMessage `json:"profile"`
}

type projectRegistryArchive struct {
	Name        string                  `json:"name"`
	OperationID string                  `json:"operation_id"`
	Approval    string                  `json:"approval_sha256"`
	Policy      ProjectReclaimPolicy    `json:"policy"`
	Profiles    []projectReclaimProfile `json:"profiles"`
}

func projectHistoryPath(registry, name string) string {
	return filepath.Join(projectHistoryDirectory, filepath.Base(projectRegistrationJournal(registry, name)))
}

func projectArchiveProfilesSHA(profiles []projectReclaimProfile) (string, error) {
	raw, err := json.Marshal(profiles)
	if err != nil {
		return "", err
	}
	return sum(raw), nil
}

func readProjectRegistryArchive(registry *os.Root, name string) (projectRegistryArchive, error) {
	var record projectRegistryArchive
	parent, err := registry.Lstat(projectHistoryDirectory)
	if err != nil {
		return record, err
	}
	if !parent.IsDir() || parent.Mode().Perm()&0077 != 0 {
		return record, errProjectRelease
	}
	dir := projectHistoryPath(registry.Name(), name)
	info, err := registry.Lstat(dir)
	if err != nil {
		return record, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return record, errProjectRelease
	}
	raw, err := readSiteDestination(registry, filepath.Join(dir, projectArchiveIndex))
	if err != nil {
		// 存在归档目录却没有索引时，保留现场并拒绝释放名额。
		return record, errors.Join(errProjectRelease, err)
	}
	if err := decodeSiteJSON(raw, &record); err != nil || record.Name != name ||
		!identifier(record.OperationID) || !hexDigestPattern.MatchString(record.Approval) ||
		!record.Policy.Valid() || len(record.Profiles) != record.Policy.Versions {
		return record, errors.Join(errProjectRelease, err)
	}
	sha, err := projectArchiveProfilesSHA(record.Profiles)
	if err != nil || sha != record.Policy.ProfilesSHA {
		return record, errors.Join(errProjectRelease, err)
	}
	previous := ""
	for _, row := range record.Profiles {
		var profile ProjectReleaseProfile
		if err := decodeSiteJSON(row.Profile, &profile); err != nil || !versionPattern.MatchString(row.Version) ||
			row.Version <= previous || profile.Name != name || profile.Version != row.Version {
			return record, errors.Join(errProjectRelease, err)
		}
		previous = row.Version
	}
	return record, nil
}

func retiredProjectProtection(units *os.Root, name string, retention time.Duration) (ProjectReclaimPolicy, error) {
	archive := projectRetirementArchive(name)
	info, err := units.Lstat(archive)
	if err != nil {
		return ProjectReclaimPolicy{}, err
	}
	raw, err := readProjectUnit(units, archive)
	if err != nil {
		return ProjectReclaimPolicy{}, err
	}
	id, changed := workspaceRangeStat(info)
	seconds, nanos, ok := strings.Cut(changed, ":")
	sec, secErr := strconv.ParseInt(seconds, 10, 64)
	ns, nsErr := strconv.ParseInt(nanos, 10, 64)
	actual, err := units.Lstat(archive)
	if id == "" || !ok || secErr != nil || nsErr != nil || err != nil ||
		!os.SameFile(info, actual) || actual.ModTime() != info.ModTime() || actual.Size() != info.Size() {
		return ProjectReclaimPolicy{}, errors.Join(errProjectRelease, secErr, nsErr, err)
	}
	actualID, actualChanged := workspaceRangeStat(actual)
	if id != actualID || changed != actualChanged {
		return ProjectReclaimPolicy{}, errProjectRelease
	}
	retiredAt := time.Unix(sec, ns).UTC()
	if info.ModTime().After(retiredAt) {
		retiredAt = info.ModTime().UTC()
	}
	deadline := retiredAt.Add(retention).Truncate(time.Second)
	if retiredAt.Nanosecond() != 0 {
		deadline = deadline.Add(time.Second)
	}
	return ProjectReclaimPolicy{ProtectUntil: deadline, RetiredSHA: sum([]byte(id + "\x00" + changed + "\x00" + sum(raw)))}, nil
}

func (n nativeRelease) projectReclaimPolicy(registry, units *os.Root, retention time.Duration) (ProjectReclaimPolicy, []projectReclaimProfile, error) {
	if retention < time.Second || retention > 365*24*time.Hour || retention%time.Second != 0 {
		return ProjectReclaimPolicy{}, nil, ErrProjectReleaseIneligible
	}
	policy, err := retiredProjectProtection(units, n.Name, retention)
	if err != nil {
		return policy, nil, err
	}
	paths, err := RegisteredProjectProfiles(registry.Name())
	if err != nil {
		return policy, nil, err
	}
	var profiles []projectReclaimProfile
	for _, path := range paths {
		if filepath.Dir(path) != registry.Name() {
			return policy, nil, errProjectRelease
		}
		raw, err := readSiteDestination(registry, filepath.Base(path))
		if err != nil {
			return policy, nil, err
		}
		var row ProjectReleaseProfile
		if err := decodeSiteJSON(raw, &row); err != nil {
			return policy, nil, err
		}
		if row.Name == n.Name {
			canonical, err := json.Marshal(row)
			if err != nil {
				return policy, nil, err
			}
			profiles = append(profiles, projectReclaimProfile{Version: row.Version, Profile: canonical})
		}
	}
	slices.SortFunc(profiles, func(a, b projectReclaimProfile) int { return strings.Compare(a.Version, b.Version) })
	policy.Versions = len(profiles)
	policy.ProfilesSHA, err = projectArchiveProfilesSHA(profiles)
	if err != nil || !policy.Valid() {
		return policy, nil, errors.Join(errProjectRelease, err)
	}
	return policy, profiles, nil
}

// DescribeProjectReclaim 公布已退役项目的登记回收目标。
func DescribeProjectReclaim(ctx context.Context, profile string, retention time.Duration) (_ ProjectReleaseDescriptor, _ ProjectReclaimPolicy, retErr error) {
	n, err := retirementCandidate(profile)
	if err != nil {
		return ProjectReleaseDescriptor{}, ProjectReclaimPolicy{}, err
	}
	registry, err := os.OpenRoot(filepath.Dir(profile))
	if err != nil {
		return ProjectReleaseDescriptor{}, ProjectReclaimPolicy{}, err
	}
	defer func() { retErr = errors.Join(retErr, registry.Close()) }()
	units, err := os.OpenRoot(systemUnitDirectory)
	if err != nil {
		return ProjectReleaseDescriptor{}, ProjectReclaimPolicy{}, err
	}
	defer func() { retErr = errors.Join(retErr, units.Close()) }()
	if err := n.verifyRetiredUnit(ctx, units); err != nil {
		return ProjectReleaseDescriptor{}, ProjectReclaimPolicy{}, err
	}
	policy, _, err := n.projectReclaimPolicy(registry, units, retention)
	return n.descriptor(), policy, err
}

// ProjectReclaimIntent 为预检和执行生成一致的审批摘要。
func ProjectReclaimIntent(target ProjectReleaseDescriptor, policy ProjectReclaimPolicy) ProjectReleaseIntent {
	baseline := sum([]byte(strings.Join([]string{target.Generation, policy.RetiredSHA, policy.ProfilesSHA,
		policy.ProtectUntil.UTC().Format(time.RFC3339), strconv.Itoa(policy.Versions)}, "\x00")))
	return ProjectReleaseIntent{Name: target.Name, Version: target.Version, Action: ProjectReclaim,
		ArtifactSHA256: target.ArtifactSHA256, BaselineSHA256: baseline,
		SHA256: sum([]byte("plumego-project-reclaim-v1\x00" + baseline + "\x00" + target.ArtifactSHA256))}
}
