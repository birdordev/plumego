package delivery

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
)

const MaxProjectReleaseProfiles = 32

type ProjectReleaseVersion struct {
	Version        string `json:"version"`
	Runtime        string `json:"runtime"`
	FragmentSHA256 string `json:"fragment_sha256"`
}

type ProjectObservation struct {
	Name           string                  `json:"name"`
	State          string                  `json:"state"`
	Startup        string                  `json:"startup,omitempty"`
	CurrentVersion string                  `json:"current_version,omitempty"`
	LogRevision    string                  `json:"log_revision,omitempty"`
	Versions       []ProjectReleaseVersion `json:"versions"`
}

// InspectProjectDeployments 核对已登记的单元与 systemd 状态，制品完整性由发布流程校验。
func InspectProjectDeployments(ctx context.Context, profiles []string) ([]ProjectObservation, error) {
	if len(profiles) > MaxProjectReleaseProfiles {
		return nil, errProjectRelease
	}
	groups := make(map[string][]nativeRelease)
	for _, path := range profiles {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		candidate, err := inspectProjectCandidate(path)
		if err != nil {
			return nil, errProjectRelease
		}
		groups[candidate.Name] = append(groups[candidate.Name], candidate)
	}
	units, err := os.OpenRoot(systemUnitDirectory)
	if err != nil {
		return nil, errProjectRelease
	}
	defer func() { _ = units.Close() }()
	items := make([]ProjectObservation, 0, len(groups))
	for _, group := range groups {
		item, err := inspectProjectGroup(ctx, units, group)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	slices.SortFunc(items, func(a, b ProjectObservation) int { return strings.Compare(a.Name, b.Name) })
	return items, nil
}

func inspectProjectGroup(ctx context.Context, units *os.Root, group []nativeRelease) (ProjectObservation, error) {
	first := group[0]
	item := ProjectObservation{Name: first.Name, State: "unknown", Versions: make([]ProjectReleaseVersion, 0, len(group))}
	slices.SortFunc(group, func(a, b nativeRelease) int { return strings.Compare(a.Version, b.Version) })
	for i, candidate := range group {
		if candidate.Systemctl != first.Systemctl ||
			(i > 0 && group[i-1].Version == candidate.Version) {
			return ProjectObservation{}, errProjectRelease
		}
		item.Versions = append(item.Versions, ProjectReleaseVersion{
			Version: candidate.Version, Runtime: candidate.language, FragmentSHA256: candidate.unit.SHA256,
		})
	}
	retired, err := projectArchivePresent(units, first.Name)
	if err != nil {
		return item, err
	}
	if retired {
		err := first.verifyRetiredUnit(ctx, units)
		if err == nil {
			item.State = "retired"
		}
		return item, err
	}
	raw, err := readProjectUnit(units, first.unit.Name)
	if errors.Is(err, os.ErrNotExist) {
		if state, err := first.baseline(ctx, units); err == nil && state.Active == "absent" {
			item.State = "undeployed"
		}
		return item, ctx.Err()
	}
	if err != nil {
		return item, ctx.Err()
	}
	digest := sum(raw)
	for _, candidate := range group {
		if digest != candidate.unit.SHA256 {
			continue
		}
		state, err := candidate.service(digest).state(ctx)
		if err == nil {
			item.CurrentVersion, item.State = candidate.Version, "degraded"
			item.LogRevision = candidate.projectLogRevision(state.Invocation)
			if state.simpleInstall {
				item.Startup = state.Startup
			}
			switch {
			case state.Active == "active" && state.Detail == "running":
				item.State = "running"
			case state.Active == "inactive":
				item.State = "stopped"
			}
		}
		break
	}
	return item, ctx.Err()
}

func ValidNativeProjectName(name string) bool {
	return len(name) <= 52 && namePattern.MatchString(name)
}

func (p ProjectObservation) Valid() bool {
	if !ValidNativeProjectName(p.Name) || len(p.Versions) < 1 || len(p.Versions) > MaxProjectReleaseProfiles {
		return false
	}
	found, previous := false, ""
	for _, version := range p.Versions {
		if version.Version <= previous || !versionPattern.MatchString(version.Version) ||
			!hexDigestPattern.MatchString(version.FragmentSHA256) ||
			(version.Runtime != "generic" && !managedProjectRuntimeKind(version.Runtime)) {
			return false
		}
		found = found || version.Version == p.CurrentVersion
		previous = version.Version
	}
	switch p.State {
	case "running", "stopped", "degraded":
		return found && (p.LogRevision == "" || hexDigestPattern.MatchString(p.LogRevision)) &&
			(p.Startup == "" || p.Startup == "enabled" || p.Startup == "disabled" || p.Startup == "unsupported")
	case "unknown", "undeployed", "retired":
		return p.CurrentVersion == "" && p.Startup == "" && p.LogRevision == ""
	default:
		return false
	}
}
