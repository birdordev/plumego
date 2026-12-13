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

// ErrProjectReleaseIneligible 表示候选版本已经部署，或回滚目标缺少现场基线。
var ErrProjectReleaseIneligible = errors.New("project release does not change the current service or has no rollback baseline")

type ProjectReleaseProfile struct {
	Name           string `json:"name"`
	Version        string `json:"version"`
	HostSHA256     string `json:"host_sha256"`
	ProjectProfile string `json:"project_profile"`
	Systemctl      string `json:"systemctl"`
	SystemdAnalyze string `json:"systemd_analyze"`
	Journal        string `json:"journal"`
	ReadinessURL   string `json:"readiness_url,omitempty"`
}

type ProjectReleaseIntent struct {
	Name, Version, Action, SHA256, ArtifactSHA256, BaselineSHA256 string
}

type nativeRelease struct {
	ProjectReleaseProfile
	unit     ProjectUnit
	boot     string
	artifact string
	language string
	memory   int
	cpu      int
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
	return loadProjectReleaseCandidate(path, func(project NativeProject) (ProjectUnit, error) {
		return prepareProjectUnit(ctx, project)
	})
}

func loadProjectReleaseCandidate(path string, render func(NativeProject) (ProjectUnit, error)) (nativeRelease, error) {
	var profile ProjectReleaseProfile
	if err := DecodeFile(path, &profile); err != nil {
		return nativeRelease{}, err
	}
	host, err := ServiceHostIdentity()
	boot, bootErr := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil || bootErr != nil || host != profile.HostSHA256 || len(strings.TrimSpace(string(boot))) != 36 ||
		!validUnitPath(profile.Systemctl) || !validUnitPath(profile.SystemdAnalyze) || privateDirectory(profile.Journal) != nil ||
		(profile.ReadinessURL != "" && !validProjectReadinessURL(profile.ReadinessURL)) {
		return nativeRelease{}, errProjectRelease
	}
	var project NativeProject
	if err := DecodeFile(profile.ProjectProfile, &project); err != nil {
		return nativeRelease{}, err
	}
	if project.Name != profile.Name || project.Version != profile.Version {
		return nativeRelease{}, errProjectRelease
	}
	unit, err := render(project)
	if err != nil {
		return nativeRelease{}, err
	}
	data, err := json.Marshal(struct {
		Profile ProjectReleaseProfile
		Project NativeProject
		Unit    string
	}{profile, project, unit.SHA256})
	if err != nil {
		return nativeRelease{}, err
	}
	return nativeRelease{ProjectReleaseProfile: profile, unit: unit, boot: strings.TrimSpace(string(boot)), artifact: sum(data),
		language: project.Kind, memory: project.MemoryMiB, cpu: project.CPUMilli}, nil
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
	return ProjectReleaseIntent{Name: n.Name, Version: n.Version, Action: action,
		SHA256: hash, ArtifactSHA256: n.artifact, BaselineSHA256: baseline}
}

func PlanProjectRelease(ctx context.Context, profile, action string) (ProjectReleaseIntent, error) {
	preview, err := PreviewProjectRelease(ctx, profile, action)
	return preview.Intent, err
}

func PreviewProjectRelease(ctx context.Context, profile, action string) (_ ProjectReleasePreview, retErr error) {
	if action != "deploy" && action != "rollback" {
		return ProjectReleasePreview{}, errProjectRelease
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	n, err := loadProjectRelease(ctx, profile)
	if err != nil {
		return ProjectReleasePreview{}, err
	}
	units, err := os.OpenRoot(systemUnitDirectory)
	if err != nil {
		return ProjectReleasePreview{}, err
	}
	defer func() { retErr = errors.Join(retErr, units.Close()) }()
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
