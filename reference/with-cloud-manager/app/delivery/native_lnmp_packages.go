package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"
)

var errLNMPPackages = errors.New("cannot verify or apply the approved native LNMP package plan")
var lnmpPackageVersion = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+:~_-]{0,143}$`)
var lnmpPHPPackage = regexp.MustCompile(`^(php[0-9]+\.[0-9]+)-(fpm|mysql)$`)
var lnmpMySQLPackage = regexp.MustCompile(`^mysql-server-[0-9]+\.[0-9]+$`)

const lnmpServicePolicy = "/usr/sbin/policy-rc.d"

type NativeLNMPPackages struct {
	PolicySHA256 string            `json:"policy_rc_sha256"`
	Packages     map[string]string `json:"packages"`
}

type NativeLNMPPackagePlan struct {
	SHA256    string            `json:"sha256"`
	Packages  map[string]string `json:"packages"`
	Changes   []string          `json:"changes"`
	Installed bool              `json:"installed"`
}

func PlanNativeLNMPPackages(ctx context.Context, path string) (NativeLNMPPackagePlan, error) {
	return applyNativeLNMPPackages(ctx, path, "", false)
}

func ApplyNativeLNMPPackages(ctx context.Context, path, fingerprint string) (NativeLNMPPackagePlan, error) {
	if !hexDigestPattern.MatchString(fingerprint) {
		return NativeLNMPPackagePlan{}, errLNMPPackages
	}
	return applyNativeLNMPPackages(ctx, path, fingerprint, true)
}

func applyNativeLNMPPackages(ctx context.Context, path, fingerprint string, execute bool) (NativeLNMPPackagePlan, error) {
	var p NativeLNMPPackages
	if err := DecodeFile(path, &p); err != nil {
		return NativeLNMPPackagePlan{}, err
	}
	if !p.valid() || !supportedLNMPOperatingSystem() {
		return NativeLNMPPackagePlan{}, errLNMPPackages
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	if err := p.checkServicePolicy(ctx); err != nil {
		return NativeLNMPPackagePlan{}, err
	}
	plan, args, err := p.preview(ctx)
	if err != nil || !execute {
		return plan, err
	}
	if os.Geteuid() != 0 || plan.SHA256 != fingerprint {
		return plan, errLNMPPackages
	}
	if !plan.Installed {
		cmd := lnmpCommand(ctx, "/usr/bin/apt-get", append([]string{"--yes", "--no-remove", "--no-install-recommends",
			"-o", "Dpkg::Options::=--force-confold", "install"}, args...)...)
		if err := cmd.Run(); err != nil {
			return plan, errLNMPPackages
		}
	}
	if !p.checkInstalled(ctx) {
		return plan, errLNMPPackages
	}
	plan.Installed = true
	return plan, nil
}

func supportedLNMPOperatingSystem() bool {
	raw, err := os.ReadFile("/etc/os-release")
	if err != nil || len(raw) > 16<<10 {
		return false
	}
	values := make(map[string]string)
	for line := range strings.SplitSeq(string(raw), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok {
			values[key] = strings.Trim(value, "\"")
		}
	}
	return values["ID"] == "ubuntu" && values["VERSION_ID"] == "24.04"
}

func (p NativeLNMPPackages) valid() bool {
	if !hexDigestPattern.MatchString(p.PolicySHA256) || len(p.Packages) < 4 || len(p.Packages) > 12 {
		return false
	}
	php := make(map[string]uint8)
	nginx, mysql := false, false
	for name, version := range p.Packages {
		if !lnmpPackageVersion.MatchString(version) {
			return false
		}
		switch {
		case name == "nginx" || name == "nginx-core":
			nginx = true
		case lnmpMySQLPackage.MatchString(name):
			mysql = true
		default:
			match := lnmpPHPPackage.FindStringSubmatch(name)
			if match == nil {
				return false
			}
			if match[2] == "fpm" {
				php[match[1]] |= 1
			} else {
				php[match[1]] |= 2
			}
		}
	}
	for _, parts := range php {
		if parts != 3 {
			return false
		}
	}
	return nginx && mysql && len(php) != 0
}

func (p NativeLNMPPackages) checkServicePolicy(ctx context.Context) error {
	if checkProjectArtifact(ctx, lnmpServicePolicy, p.PolicySHA256, true) != nil {
		return errLNMPPackages
	}
	units := []string{"nginx", "mysql"}
	for name := range p.Packages {
		if strings.HasSuffix(name, "-fpm") {
			units = append(units, name)
		}
	}
	for _, unit := range units {
		for _, action := range []string{"start", "restart", "try-restart"} {
			var denied *exec.ExitError
			err := lnmpCommand(ctx, lnmpServicePolicy, unit, action).Run()
			if !errors.As(err, &denied) || denied.ExitCode() != 101 {
				return errLNMPPackages
			}
		}
	}
	return nil
}

func (p NativeLNMPPackages) preview(ctx context.Context) (NativeLNMPPackagePlan, []string, error) {
	plan := NativeLNMPPackagePlan{Packages: p.Packages, Changes: []string{}}
	args := make([]string, 0, len(p.Packages))
	for name, version := range p.Packages {
		args = append(args, name+"="+version)
	}
	slices.Sort(args)
	var output bytes.Buffer
	cmd := lnmpCommand(ctx, "/usr/bin/apt-get", append([]string{"--simulate", "--no-install-recommends", "install"}, args...)...)
	cmd.Stdout = &snapshotWriter{ctx: ctx, dst: &output, limit: 256 << 10}
	if err := cmd.Run(); err != nil {
		return plan, nil, errLNMPPackages
	}
	for line := range strings.SplitSeq(output.String(), "\n") {
		switch {
		case strings.HasPrefix(line, "Remv "), strings.HasPrefix(line, "Purg "):
			return plan, nil, errLNMPPackages
		case strings.HasPrefix(line, "Inst "), strings.HasPrefix(line, "Conf "):
			plan.Changes = append(plan.Changes, line)
		}
	}
	if len(plan.Changes) == 0 {
		plan.Installed = p.checkInstalled(ctx)
		if !plan.Installed {
			return plan, nil, errLNMPPackages
		}
	}
	raw, err := json.Marshal(struct {
		Input   NativeLNMPPackages
		Changes []string
	}{p, plan.Changes})
	if err != nil {
		return plan, nil, err
	}
	plan.SHA256 = sum(raw)
	return plan, args, nil
}

func (p NativeLNMPPackages) checkInstalled(ctx context.Context) bool {
	for name, version := range p.Packages {
		out, err := lnmpCommand(ctx, "/usr/bin/dpkg-query", "-W", "-f=${db:Status-Abbrev}\t${Version}", name).Output()
		if err != nil || string(out) != "ii \t"+version {
			return false
		}
	}
	return true
}

func lnmpCommand(ctx context.Context, binary string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "LC_ALL=C", "DEBIAN_FRONTEND=noninteractive"}
	return cmd
}
