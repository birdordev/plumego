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
	Name    string `json:"name"`
	Unit    string `json:"unit"`
	Version string `json:"version,omitempty"`
	Active  string `json:"active"`
	Detail  string `json:"detail"`
	Startup string `json:"startup,omitempty"`
}

type siteService struct {
	ServiceProfile
	boot     string
	artifact string
}

type unitRuntime struct {
	ServiceState
	Invocation    string
	Transition    string
	simpleInstall bool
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
	data, err := json.Marshal(profile)
	if err != nil {
		return siteService{}, err
	}
	return siteService{ServiceProfile: profile, boot: strings.TrimSpace(string(boot)), artifact: sum(data)}, nil
}

func (s siteService) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, s.Systemctl, append([]string{"--system", "--no-pager", "--no-ask-password"}, args...)...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "SYSTEMD_COLORS=0"}
	return cmd
}

func (s siteService) state(ctx context.Context) (unitRuntime, error) {
	out, err := s.command(ctx, "--all", "--property=Id,LoadState,ActiveState,SubState,InvocationID,StateChangeTimestampMonotonic,FragmentPath,DropInPaths,NeedDaemonReload,UnitFileState", "show", "--", s.Unit).Output()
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
	return unitRuntime{ServiceState: ServiceState{Name: s.Name, Unit: s.Unit, Version: s.Version, Active: active, Detail: detail,
		Startup: serviceStartupState(values["UnitFileState"])}, Invocation: invocation,
		Transition: values["StateChangeTimestampMonotonic"], simpleInstall: simpleServiceInstall(data)}, nil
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
	artifact := s.artifact
	return ServiceIntent{Name: s.Name, Version: s.Version, Action: action, ArtifactSHA256: artifact, BaselineSHA256: baseline,
		SHA256: sum([]byte("site-systemd\x00" + artifact + "\x00" + s.boot + "\x00" + action + "\x00" + baseline))}
}

func serviceActionAllowed(action, active string) bool {
	return (action == "restart" || action == "stop") && active == "active" ||
		action == "start" && (active == "inactive" || active == "failed")
}

func serviceRuntimeAction(action string) bool {
	return action == "start" || action == "stop" || action == "restart"
}

func (s siteService) consoleIntent(action, baseline string) ServiceIntent {
	intent := s.intent(action, baseline)
	intent.SHA256 = sum([]byte("site-systemd-console\x00" + intent.SHA256))
	return intent
}

// PreviewService 在一次只读 systemd 观测中生成当前状态允许的操作。
func PreviewService(ctx context.Context, profile string) (ServiceState, []ServiceIntent, error) {
	s, err := loadService(profile)
	if err != nil {
		return ServiceState{}, nil, err
	}
	state, err := s.state(ctx)
	if err != nil {
		return ServiceState{}, nil, err
	}
	intents := make([]ServiceIntent, 0, 3)
	for _, action := range []string{"start", "stop", "restart"} {
		if serviceActionAllowed(action, state.Active) && (action != "restart" || state.Detail == "running") {
			intents = append(intents, s.consoleIntent(action, s.revision(state)))
		}
	}
	if state.simpleInstall {
		for _, action := range []string{ServiceEnableAtBoot, ServiceDisableAtBoot} {
			if ServiceStartupAllowed(action, state.Startup) {
				intents = append(intents, s.consoleIntent(action, s.startupRevision(state)))
			}
		}
	}
	return state.ServiceState, intents, nil
}

func PlanService(ctx context.Context, profile, action string) (ServiceIntent, error) {
	if !serviceRuntimeAction(action) {
		return ServiceIntent{}, errSiteService
	}
	s, err := loadService(profile)
	if err != nil {
		return ServiceIntent{}, err
	}
	state, err := s.state(ctx)
	if err != nil || !serviceActionAllowed(action, state.Active) {
		return ServiceIntent{}, errSiteService
	}
	return s.intent(action, s.revision(state)), nil
}

func ExecuteService(ctx context.Context, profile string, approved ServiceIntent, console, execute bool, authorize func(context.Context) error) (string, bool, error) {
	s, err := loadService(profile)
	startup := ServiceStartupAction(approved.Action)
	allowed := serviceRuntimeAction(approved.Action) || console && startup
	if err != nil || !allowed {
		return "", false, errors.Join(errSiteService, err)
	}
	intent := s.intent(approved.Action, approved.BaselineSHA256)
	if console {
		intent = s.consoleIntent(approved.Action, approved.BaselineSHA256)
	}
	if intent != approved {
		return "", false, errSiteService
	}
	matches := func(state unitRuntime) string {
		if startup {
			return s.observedStartup(approved.Action, approved.BaselineSHA256, state)
		}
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
		return "", false, err
	}
	if !execute {
		return matches(prior), false, nil
	}
	pinned := func(state unitRuntime) bool {
		if startup {
			return state.simpleInstall && ServiceStartupAllowed(approved.Action, state.Startup) &&
				s.startupRevision(state) == approved.BaselineSHA256
		}
		return s.revision(state) == approved.BaselineSHA256
	}
	if !pinned(prior) || authorize == nil {
		return "", false, errSiteService
	}
	if err := authorize(ctx); err != nil {
		return "", false, err
	}
	confirmed, err := s.state(ctx)
	if err != nil || !pinned(confirmed) {
		return "", false, errors.Join(errSiteService, err)
	}
	command := s.command(ctx, "--job-mode=fail", approved.Action, "--", s.Unit)
	if startup {
		verb := "enable"
		if approved.Action == ServiceDisableAtBoot {
			verb = "disable"
		}
		command = s.command(ctx, verb, "--", s.Unit)
	}
	runErr := command.Run()
	if runErr != nil && ctx.Err() != nil {
		return "", true, errors.Join(errSiteService, ctx.Err())
	}
	actual, err := s.state(ctx)
	if err != nil {
		return "", true, err
	}
	if runErr != nil {
		return "", true, errSiteService
	}
	return matches(actual), true, nil
}
