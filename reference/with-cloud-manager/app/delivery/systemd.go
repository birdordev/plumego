package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

var (
	unitNamePattern  = regexp.MustCompile(`^plumego-site-[a-z0-9][a-z0-9-]{0,60}\.service$`)
	machineIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
	hexDigestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
	errSiteService   = errors.New("cannot verify the approved site service")
)

type ServiceProfile struct {
	Name           string `json:"name"`
	Version        string `json:"version"`
	Unit           string `json:"unit"`
	Systemctl      string `json:"systemctl"`
	HostSHA256     string `json:"host_sha256"`
	FragmentSHA256 string `json:"fragment_sha256"`
}

type ServiceIntent struct {
	Name, Version, Action, SHA256, ArtifactSHA256, BaselineSHA256 string
}

type ServiceState struct {
	Name   string `json:"name"`
	Unit   string `json:"unit"`
	Active string `json:"active"`
	Detail string `json:"detail"`
}

type siteService struct {
	ServiceProfile
	boot string
}

type unitRuntime struct {
	ServiceState
	Invocation string
	Transition string
}

func ServiceHostIdentity() (string, error) {
	raw, err := os.ReadFile("/etc/machine-id")
	id := strings.TrimSpace(string(raw))
	if err != nil || !machineIDPattern.MatchString(id) {
		return "", errSiteService
	}
	return sum([]byte("plumego-site-systemd\x00" + id)), nil
}

func loadService(path string) (siteService, error) {
	var profile ServiceProfile
	if err := DecodeFile(path, &profile); err != nil {
		return siteService{}, err
	}
	host, err := ServiceHostIdentity()
	boot, bootErr := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil || bootErr != nil || len(strings.TrimSpace(string(boot))) != 36 ||
		!namePattern.MatchString(profile.Name) || !versionPattern.MatchString(profile.Version) ||
		!unitNamePattern.MatchString(profile.Unit) || !safeAbsolute(profile.Systemctl) ||
		host != profile.HostSHA256 || !hexDigestPattern.MatchString(profile.FragmentSHA256) {
		return siteService{}, errSiteService
	}
	return siteService{ServiceProfile: profile, boot: strings.TrimSpace(string(boot))}, nil
}

func (s siteService) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, s.Systemctl, append([]string{"--system", "--no-pager", "--no-ask-password"}, args...)...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "SYSTEMD_COLORS=0"}
	return cmd
}

func (s siteService) state(ctx context.Context) (unitRuntime, error) {
	out, err := s.command(ctx, "--all", "--property=Id,LoadState,ActiveState,SubState,InvocationID,StateChangeTimestampMonotonic,FragmentPath,DropInPaths,NeedDaemonReload", "show", "--", s.Unit).Output()
	if err != nil || len(out) > 16<<10 {
		return unitRuntime{}, errSiteService
	}
	values := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if key, value, found := strings.Cut(line, "="); found {
			values[key] = value
		}
	}
	fragment := values["FragmentPath"]
	if values["Id"] != s.Unit || values["LoadState"] != "loaded" || values["NeedDaemonReload"] != "no" || values["DropInPaths"] != "" ||
		!safeAbsolute(fragment) || !strings.HasPrefix(fragment, "/etc/systemd/system/plumego-site-") ||
		fragment != "/etc/systemd/system/"+s.Unit {
		return unitRuntime{}, errSiteService
	}
	info, err := os.Lstat(fragment)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Size() > 64<<10 {
		return unitRuntime{}, errSiteService
	}
	data, err := os.ReadFile(fragment)
	if err != nil || len(data) > 64<<10 || sum(data) != s.FragmentSHA256 {
		return unitRuntime{}, errSiteService
	}
	active, detail, invocation := values["ActiveState"], values["SubState"], values["InvocationID"]
	if !identifier(active) || !identifier(detail) || invocation != "" && !machineIDPattern.MatchString(invocation) {
		return unitRuntime{}, errSiteService
	}
	return unitRuntime{ServiceState: ServiceState{Name: s.Name, Unit: s.Unit, Active: active, Detail: detail},
		Invocation: invocation, Transition: values["StateChangeTimestampMonotonic"]}, nil
}

func InspectService(ctx context.Context, profile string) (ServiceState, error) {
	s, err := loadService(profile)
	if err != nil {
		return ServiceState{}, err
	}
	state, err := s.state(ctx)
	return state.ServiceState, err
}

func (s siteService) revision(current unitRuntime) string {
	return sum([]byte(strings.Join([]string{s.boot, current.Active, current.Detail, current.Invocation}, "\x00")))
}

func (s siteService) intent(action, baseline string) ServiceIntent {
	data, _ := json.Marshal(s.ServiceProfile)
	artifact := sum(data)
	return ServiceIntent{Name: s.Name, Version: s.Version, Action: action, ArtifactSHA256: artifact, BaselineSHA256: baseline,
		SHA256: sum([]byte("site-systemd\x00" + artifact + "\x00" + s.boot + "\x00" + action + "\x00" + baseline))}
}

func PlanService(ctx context.Context, profile, action string) (ServiceIntent, error) {
	if action != "start" && action != "stop" && action != "restart" {
		return ServiceIntent{}, errSiteService
	}
	s, err := loadService(profile)
	if err != nil {
		return ServiceIntent{}, err
	}
	state, err := s.state(ctx)
	if err != nil || (action == "restart" || action == "stop") && state.Active != "active" ||
		action == "start" && state.Active != "inactive" && state.Active != "failed" {
		return ServiceIntent{}, errSiteService
	}
	return s.intent(action, s.revision(state)), nil
}

func ExecuteService(ctx context.Context, profile string, approved ServiceIntent, execute bool, authorize func(context.Context) error) (string, bool) {
	s, err := loadService(profile)
	if err != nil || approved.Action != "start" && approved.Action != "stop" && approved.Action != "restart" ||
		s.intent(approved.Action, approved.BaselineSHA256) != approved {
		return "", false
	}
	matches := func(state unitRuntime) string {
		if s.revision(state) == approved.BaselineSHA256 {
			return ""
		}
		if approved.Action == "stop" && state.Active == "inactive" {
			return "stopped"
		}
		if approved.Action != "stop" && state.Active == "active" && state.Detail == "running" {
			return "running"
		}
		return ""
	}
	prior, err := s.state(ctx)
	if err != nil {
		return "", false
	}
	if !execute {
		return matches(prior), false
	}
	if s.revision(prior) != approved.BaselineSHA256 || authorize == nil || authorize(ctx) != nil {
		return "", false
	}
	confirmed, err := s.state(ctx)
	if err != nil || s.revision(confirmed) != approved.BaselineSHA256 {
		return "", false
	}
	command := s.command(ctx, "--job-mode=fail", approved.Action, "--", s.Unit)
	if err := command.Run(); err != nil && ctx.Err() != nil {
		return "", true
	}
	actual, err := s.state(ctx)
	if err != nil {
		return "", true
	}
	return matches(actual), true
}
