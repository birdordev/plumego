package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const systemUnitDirectory = "/etc/systemd/system"

var errProjectRelease = errors.New("cannot verify native project release")

// ErrProjectReleaseIneligible 表示现场状态不符合原生项目操作条件。
var ErrProjectReleaseIneligible = errors.New("native project state does not meet the conditions for this operation")

type ProjectReleaseProfile struct {
	Name               string                `json:"name"`
	Version            string                `json:"version"`
	HostSHA256         string                `json:"host_sha256"`
	ProjectProfile     string                `json:"project_profile"`
	Systemctl          string                `json:"systemctl"`
	SystemdAnalyze     string                `json:"systemd_analyze"`
	Journal            string                `json:"journal"`
	ReadinessURL       string                `json:"readiness_url,omitempty"`
	VersionedReadiness bool                  `json:"versioned_readiness,omitempty"`
	WebLimits          ProjectResourceLimits `json:"web_limits,omitzero"`
	Configuration      *NativeProject        `json:"configuration,omitempty"`
	DataIdentity       string                `json:"data_identity,omitempty"`
}

type ProjectReleaseIntent struct {
	Name, Version, Action, SHA256, ArtifactSHA256, BaselineSHA256 string
	Limits                                                        ProjectResourceLimits
	LimitFragmentSHA256                                           string
}

type nativeRelease struct {
	ProjectReleaseProfile
	unit               ProjectUnit
	boot               string
	artifact           string
	language           string
	memory             int
	cpu                int
	stopTimeoutSeconds int
	editableLimits     ProjectResourceLimits
	requestedLimits    ProjectResourceLimits
	limitPin           *projectLimitPin
}

type nativeReleaseBaseline struct {
	Unit       string `json:"unit,omitempty"`
	Invocation string `json:"invocation,omitempty"`
	Active     string `json:"active"`
}

type nativeReleaseRecord struct {
	Fingerprint string                `json:"fingerprint"`
	Baseline    nativeReleaseBaseline `json:"baseline"`
	Witness     bool                  `json:"witness,omitempty"`
}

func loadProjectRelease(ctx context.Context, path string) (nativeRelease, error) {
	return loadProjectReleaseWithLimits(ctx, path, ProjectResourceLimits{})
}

func loadProjectReleaseWithLimits(ctx context.Context, path string, limits ProjectResourceLimits) (nativeRelease, error) {
	return loadProjectReleaseCandidate(path, limits, func(project NativeProject) (ProjectUnit, error) {
		return prepareProjectUnit(ctx, project)
	})
}

func loadProjectReleaseCandidate(path string, limits ProjectResourceLimits, render func(NativeProject) (ProjectUnit, error)) (nativeRelease, error) {
	var profile ProjectReleaseProfile
	if err := DecodeFile(path, &profile); err != nil {
		return nativeRelease{}, err
	}
	host, err := ServiceHostIdentity()
	boot, bootErr := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil || bootErr != nil || host != profile.HostSHA256 || len(strings.TrimSpace(string(boot))) != 36 ||
		!validUnitPath(profile.Systemctl) || !validUnitPath(profile.SystemdAnalyze) || privateDirectory(profile.Journal) != nil ||
		((profile.ReadinessURL != "" || profile.VersionedReadiness) && !validProjectReadinessURL(profile.ReadinessURL)) {
		return nativeRelease{}, errProjectRelease
	}
	var project NativeProject
	if profile.Configuration != nil {
		project = *profile.Configuration
		if profile.ProjectProfile != "" || profile.DataIdentity == "" || projectDataIdentity(project.Data) != profile.DataIdentity {
			return nativeRelease{}, errProjectRelease
		}
	} else {
		if profile.DataIdentity != "" {
			return nativeRelease{}, errProjectRelease
		}
		if err := DecodeFile(profile.ProjectProfile, &project); err != nil {
			return nativeRelease{}, err
		}
	}
	if project.Name != profile.Name || project.Version != profile.Version {
		return nativeRelease{}, errProjectRelease
	}
	n := nativeRelease{ProjectReleaseProfile: profile, boot: strings.TrimSpace(string(boot))}
	if err := n.resolveLimits(&project, limits); err != nil {
		return nativeRelease{}, err
	}
	unit, err := render(project)
	if err != nil {
		return nativeRelease{}, err
	}
	err = n.bindProjectUnit(project, unit)
	return n, err
}

func (n *nativeRelease) bindProjectUnit(project NativeProject, unit ProjectUnit) error {
	data, err := json.Marshal(struct {
		Profile ProjectReleaseProfile
		Project NativeProject
		Unit    string
	}{n.ProjectReleaseProfile, project, unit.SHA256})
	if err != nil {
		return err
	}
	n.unit, n.artifact, n.language, n.memory, n.cpu = unit, sum(data), project.Kind, project.MemoryMiB, project.CPUMilli
	n.stopTimeoutSeconds = project.StopTimeoutSeconds
	return nil
}

func (n nativeRelease) service(digest string) siteService {
	return siteService{ServiceProfile: ServiceProfile{Name: n.Name, Version: n.Version, Unit: n.unit.Name, Systemctl: n.Systemctl,
		HostSHA256: n.HostSHA256, FragmentSHA256: digest}, boot: n.boot}
}

func (n nativeRelease) baseline(ctx context.Context, units *os.Root) (nativeReleaseBaseline, error) {
	raw, err := readProjectUnit(units, n.unit.Name)
	if errors.Is(err, os.ErrNotExist) {
		out, err := n.service("").command(ctx, "--property=LoadState", "--value", "show", "--", n.unit.Name).Output()
		if err != nil || strings.TrimSpace(string(out)) != "not-found" {
			return nativeReleaseBaseline{}, errProjectRelease
		}
		return nativeReleaseBaseline{Active: "absent"}, nil
	}
	if err != nil || !strings.HasPrefix(string(raw), "[Unit]\nDescription=Plumego site project "+n.Name+" (") {
		return nativeReleaseBaseline{}, errProjectRelease
	}
	current, err := n.service(sum(raw)).state(ctx)
	if err != nil || (current.Active != "active" && current.Active != "inactive" && current.Active != "failed") {
		return nativeReleaseBaseline{}, errProjectRelease
	}
	return nativeReleaseBaseline{Unit: string(raw), Invocation: current.Invocation, Active: current.Active}, nil
}

func (n nativeRelease) intent(action string, previous nativeReleaseBaseline) ProjectReleaseIntent {
	baseline := sum([]byte(strings.Join([]string{n.boot, previous.Active, previous.Invocation, sum([]byte(previous.Unit))}, "\x00")))
	hash := sum([]byte(strings.Join([]string{"plumego-project-release-v1", n.HostSHA256, n.Name, n.Version,
		action, n.artifact, baseline}, "\x00")))
	intent := ProjectReleaseIntent{Name: n.Name, Version: n.Version, Action: action,
		SHA256: hash, ArtifactSHA256: n.artifact, BaselineSHA256: baseline, Limits: n.requestedLimits}
	if n.requestedLimits != (ProjectResourceLimits{}) {
		intent.LimitFragmentSHA256 = n.unit.SHA256
	}
	return intent
}

func PlanProjectRelease(ctx context.Context, profile, action string) (ProjectReleaseIntent, error) {
	preview, err := PreviewProjectRelease(ctx, profile, action)
	return preview.Intent, err
}

func PreviewProjectRelease(ctx context.Context, profile, action string) (ProjectReleasePreview, error) {
	return PreviewProjectReleaseWithLimits(ctx, profile, action, ProjectResourceLimits{})
}

func PreviewProjectReleaseWithLimits(ctx context.Context, profile, action string, limits ProjectResourceLimits) (_ ProjectReleasePreview, retErr error) {
	if action != "deploy" && (action != "rollback" || limits != (ProjectResourceLimits{})) {
		return ProjectReleasePreview{}, errProjectRelease
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	n, err := loadProjectReleaseWithLimits(ctx, profile, limits)
	if err != nil {
		return ProjectReleasePreview{}, err
	}
	units, err := os.OpenRoot(systemUnitDirectory)
	if err != nil {
		return ProjectReleasePreview{}, err
	}
	defer func() { retErr = errors.Join(retErr, units.Close()) }()
	if retired, err := projectArchivePresent(units, n.Name); retired || err != nil {
		return ProjectReleasePreview{}, errors.Join(ErrProjectReleaseIneligible, err)
	}
	before, err := n.baseline(ctx, units)
	if err != nil {
		return ProjectReleasePreview{}, errors.Join(errProjectRelease, err)
	}
	if before.Active == "absent" && action == "rollback" || before.Unit == n.unit.Unit {
		return ProjectReleasePreview{}, ErrProjectReleaseIneligible
	}
	if err := n.verify(ctx); err != nil {
		return ProjectReleasePreview{}, err
	}
	result := ProjectReleasePreview{Intent: n.intent(action, before), Candidate: n.descriptor(), PreviousState: before.Active}
	if before.Unit != "" {
		result.PreviousFragment = sum([]byte(before.Unit))
	}
	return result, nil
}

func (n nativeRelease) verify(ctx context.Context) (retErr error) {
	dir, err := os.MkdirTemp("", "plumego-project-unit-")
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(dir)) }()
	unit := filepath.Join(dir, n.unit.Name)
	if err := os.WriteFile(unit, []byte(n.unit.Unit), 0600); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, n.SystemdAnalyze, "verify", unit)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
	if err := cmd.Run(); err != nil {
		return errors.Join(errProjectRelease, err)
	}
	return nil
}
