package delivery

import (
	"context"
	"os/exec"
	"strings"
)

const (
	ServiceEnableAtBoot  = "enable-at-boot"
	ServiceDisableAtBoot = "disable-at-boot"
	ServiceBootEnabled   = "boot_enabled"
	ServiceBootDisabled  = "boot_disabled"
)

func ServiceStartupAction(action string) bool {
	return action == ServiceEnableAtBoot || action == ServiceDisableAtBoot
}

func ServiceStartupAllowed(action, mode string) bool {
	return action == ServiceEnableAtBoot && mode == "disabled" ||
		action == ServiceDisableAtBoot && mode == "enabled"
}

func (s siteService) startupCommand(ctx context.Context, action string) *exec.Cmd {
	verb := "enable"
	if action == ServiceDisableAtBoot {
		verb = "disable"
	}
	return s.command(ctx, verb, "--", s.Unit)
}

func serviceStartupState(value string) string {
	if value == "enabled" || value == "disabled" {
		return value
	}
	return "unsupported"
}

// simpleServiceInstall 限定为单个站点服务到 multi-user.target 的安装关系。
func simpleServiceInstall(content []byte) bool {
	inInstall, target := false, false
	for line := range strings.SplitSeq(string(content), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasSuffix(line, `\`) {
			return false
		}
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			if !strings.HasSuffix(line, "]") {
				return false
			}
			inInstall = strings.TrimSpace(line[1:len(line)-1]) == "Install"
			continue
		}
		if strings.HasPrefix(line, ".") {
			return false
		}
		if !inInstall {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if !found || target || strings.TrimSpace(key) != "WantedBy" || strings.TrimSpace(value) != "multi-user.target" {
			return false
		}
		target = true
	}
	return target
}

func (s siteService) startupRevision(current unitRuntime) string {
	return sum([]byte(strings.Join([]string{"site-systemd-startup", s.boot, current.Active, current.Detail,
		current.Invocation, current.Transition, current.Startup}, "\x00")))
}

func (s siteService) observedStartup(action, baseline string, state unitRuntime) string {
	if !state.simpleInstall {
		return ""
	}
	prior := state
	switch action {
	case ServiceEnableAtBoot:
		prior.Startup = "disabled"
	case ServiceDisableAtBoot:
		prior.Startup = "enabled"
	}
	if s.startupRevision(prior) == baseline {
		return serviceStartupResult(action, state.Startup)
	}
	return ""
}

func serviceStartupResult(action, startup string) string {
	if action == ServiceEnableAtBoot && startup == "enabled" {
		return ServiceBootEnabled
	}
	if action == ServiceDisableAtBoot && startup == "disabled" {
		return ServiceBootDisabled
	}
	return ""
}
