package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const ProjectRetire = "retire"

const projectRetirementWithoutUnit = "undeployed"

func projectRetirementArchive(name string) string {
	return ".plumego-retired-project-" + name
}

// ProjectRetired 检测原生项目的现场归档标记。
func ProjectRetired(name string) (retired bool, retErr error) {
	if !ValidNativeProjectName(name) {
		return false, errProjectRelease
	}
	units, err := os.OpenRoot(systemUnitDirectory)
	if err != nil {
		return false, err
	}
	defer func() { retErr = errors.Join(retErr, units.Close()) }()
	return projectArchivePresent(units, name)
}

func projectArchivePresent(units *os.Root, name string) (bool, error) {
	info, err := units.Lstat(projectRetirementArchive(name))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 {
		return false, errProjectRelease
	}
	return true, nil
}

func (n nativeRelease) retirementIntent(state, transition, versions string) ProjectReleaseIntent {
	base := sum([]byte(strings.Join([]string{n.boot, n.unit.SHA256, state, transition, versions}, "\x00")))
	return ProjectReleaseIntent{Name: n.Name, Version: n.Version, Action: ProjectRetire,
		ArtifactSHA256: n.artifact, BaselineSHA256: base,
		SHA256: sum([]byte(strings.Join([]string{"plumego-project-retirement-v1", n.artifact, base}, "\x00")))}
}

func (n nativeRelease) previewRetirement(ctx context.Context, units *os.Root) (ProjectReleasePreview, error) {
	retired, err := projectArchivePresent(units, n.Name)
	if retired || err != nil {
		return ProjectReleasePreview{}, errors.Join(ErrProjectReleaseIneligible, err)
	}
	versions, err := n.retirementVersions()
	if err != nil {
		return ProjectReleasePreview{}, err
	}
	before, err := n.baseline(ctx, units)
	if err != nil {
		return ProjectReleasePreview{}, errors.Join(ErrProjectReleaseIneligible, err)
	}
	result := ProjectReleasePreview{Candidate: n.descriptor(), PreviousState: before.Active}
	if before.Active == "absent" {
		if err := n.verifyRetiredUnit(ctx, units); err != nil {
			return ProjectReleasePreview{}, errors.Join(ErrProjectReleaseIneligible, err)
		}
		result.Intent = n.retirementIntent(before.Active, "", versions)
		return result, nil
	}
	if before.Active != "inactive" || before.Unit != n.unit.Unit {
		return ProjectReleasePreview{}, ErrProjectReleaseIneligible
	}
	state, err := n.controlState(ctx)
	if err != nil || state.Active != "inactive" || state.Detail != "dead" || state.Startup != "disabled" || !state.simpleInstall {
		return ProjectReleasePreview{}, errors.Join(ErrProjectReleaseIneligible, err)
	}
	result.Intent = n.retirementIntent(before.Active, state.Transition, versions)
	result.PreviousFragment, result.PreviousStartup = n.unit.SHA256, state.Startup
	return result, nil
}

func (n nativeRelease) retirementVersions() (string, error) {
	paths, err := RegisteredProjectProfiles(filepath.Dir(n.Journal))
	if err != nil {
		return "", err
	}
	var revisions []string
	for _, path := range paths {
		var profile ProjectReleaseProfile
		if err := DecodeFile(path, &profile); err != nil {
			return "", err
		}
		if profile.Name == n.Name {
			body, err := json.Marshal(profile)
			if err != nil {
				return "", err
			}
			revisions = append(revisions, sum(body))
		}
	}
	if len(revisions) == 0 {
		return "", ErrProjectReleaseIneligible
	}
	slices.Sort(revisions)
	return sum([]byte(strings.Join(revisions, "\x00"))), nil
}

func retirementCandidate(profile string) (nativeRelease, error) {
	n, err := inspectProjectCandidate(profile)
	if err != nil {
		return nativeRelease{}, err
	}
	registry := filepath.Dir(profile)
	if n.Configuration == nil || n.Journal != projectRegistrationJournal(registry, n.Name) ||
		filepath.Base(profile) != projectRegistrationName(n.Name, n.Version) {
		return nativeRelease{}, ErrProjectReleaseIneligible
	}
	return n, nil
}

func PreviewProjectRetirement(ctx context.Context, profile string) (_ ProjectReleasePreview, retErr error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	n, err := retirementCandidate(profile)
	if err != nil {
		return ProjectReleasePreview{}, err
	}
	units, err := os.OpenRoot(systemUnitDirectory)
	if err != nil {
		return ProjectReleasePreview{}, err
	}
	defer func() { retErr = errors.Join(retErr, units.Close()) }()
	return n.previewRetirement(ctx, units)
}

func (n nativeRelease) verifyRetiredUnit(ctx context.Context, units *os.Root) error {
	if _, err := units.Lstat(n.unit.Name); !errors.Is(err, os.ErrNotExist) {
		return errors.Join(errProjectRelease, err)
	}
	out, err := n.service(n.unit.SHA256).command(ctx, "--all", "--property=LoadState,ActiveState,Job", "show", "--", n.unit.Name).Output()
	if err != nil || len(out) > 4096 {
		return errors.Join(errProjectRelease, err)
	}
	fields := strings.Split(strings.TrimSpace(string(out)), "\n")
	slices.Sort(fields)
	if !slices.Equal(fields, []string{"ActiveState=inactive", "Job=", "LoadState=not-found"}) {
		return errProjectRelease
	}
	return nil
}

func (n nativeRelease) observeRetirement(ctx context.Context, units *os.Root) (string, error) {
	raw, err := readProjectUnit(units, projectRetirementArchive(n.Name))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil || string(raw) != projectRetirementWithoutUnit && string(raw) != n.unit.Unit {
		return "", errors.Join(errProjectRelease, err)
	}
	if err := n.verifyRetiredUnit(ctx, units); err != nil {
		return "", err
	}
	return "retired", nil
}

func ExecuteProjectRetirement(ctx context.Context, profile, id string, approved ProjectReleaseIntent, execute bool,
	authorize func(context.Context) error,
) (_ string, _ bool, retErr error) {
	if !identifier(id) || approved.Action != ProjectRetire {
		return "", false, restorePhase("plan", errProjectRelease)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	n, err := retirementCandidate(profile)
	if err != nil || n.Name != approved.Name || n.Version != approved.Version || n.artifact != approved.ArtifactSHA256 {
		return "", false, restorePhase("profile", errors.Join(errProjectRelease, err))
	}
	// 先锁登记目录，再锁项目操作日志，分别与登记及服务写入互斥。
	registry, registryLock, err := lockDeliveryDirectory(ctx, filepath.Dir(n.Journal), errProjectRelease)
	if err != nil {
		return "", false, restorePhase("registry", err)
	}
	defer func() { retErr = errors.Join(retErr, registryLock.Close(), registry.Close()) }()
	journal, lock, err := lockDeliveryDirectory(ctx, n.Journal, errProjectRelease)
	if err != nil {
		return "", false, restorePhase("journal", err)
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), journal.Close()) }()
	units, err := os.OpenRoot(systemUnitDirectory)
	if err != nil {
		return "", false, restorePhase("unit_directory", err)
	}
	defer func() { retErr = errors.Join(retErr, units.Close()) }()
	key := id + ".retire"
	witness, err := readSiteDestination(journal, key)
	if err == nil && string(witness) != approved.SHA256 {
		return "", false, restorePhase("journal", errProjectRelease)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", false, restorePhase("journal", err)
	}
	if !execute {
		if witness == nil {
			return "", false, nil
		}
		state, err := n.observeRetirement(ctx, units)
		return state, false, restorePhase("readback", err)
	}
	if authorize == nil {
		return "", false, restorePhase("authorization", errProjectRelease)
	}
	before, err := n.previewRetirement(ctx, units)
	if err != nil || before.Intent != approved {
		return "", false, restorePhase("baseline", errors.Join(errProjectRelease, err))
	}
	if err := authorize(ctx); err != nil {
		return "", false, restorePhase("authorization", err)
	}
	after, err := n.previewRetirement(ctx, units)
	if err != nil || after != before {
		return "", false, restorePhase("baseline", errors.Join(errProjectRelease, err))
	}
	if witness == nil {
		if err := publishSiteContent(journal, key, []byte(approved.SHA256)); err != nil {
			return "", false, restorePhase("journal", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return "", false, restorePhase("authorization", err)
	}
	dest := projectRetirementArchive(n.Name)
	if before.PreviousState == "absent" {
		err = publishSiteContent(units, dest, []byte(projectRetirementWithoutUnit))
	} else {
		err = units.Rename(n.unit.Name, dest)
		if err == nil {
			err = errors.Join(syncWorkspaceFolder(units), n.service(n.unit.SHA256).command(ctx, "daemon-reload").Run())
		}
	}
	if err != nil {
		return "", true, restorePhase("unit_archive", err)
	}
	state, err := n.observeRetirement(ctx, units)
	return state, true, restorePhase("readback", err)
}
