package delivery

import (
	"bytes"
	"context"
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
const lnmpPackageLock = "plumego-native-lnmp-packages.lock"

type NativeLNMPPackages struct {
	PolicySHA256 string            `json:"policy_rc_sha256"`
	Packages     map[string]string `json:"packages"`
}

type NativeLNMPPackagePlan struct {
	SHA256         string            `json:"sha256"`
	HostSHA256     string            `json:"host_sha256"`
	HostBootSHA256 string            `json:"host_boot_sha256"`
	PolicySHA256   string            `json:"policy_rc_sha256"`
	Packages       map[string]string `json:"packages"`
	Changes        []string          `json:"changes"`
	Installed      bool              `json:"installed"`
}

func PlanNativeLNMPPackages(ctx context.Context, path string) (NativeLNMPPackagePlan, error) {
	plan, _, err := applyNativeLNMPPackages(ctx, path, "", false, nil)
	return plan, err
}

func ApplyNativeLNMPPackages(ctx context.Context, path, fingerprint string) (NativeLNMPPackagePlan, error) {
	if !hexDigestPattern.MatchString(fingerprint) {
		return NativeLNMPPackagePlan{}, errLNMPPackages
	}
	plan, _, err := applyNativeLNMPPackages(ctx, path, fingerprint, true, nil)
	return plan, err
}

func applyNativeLNMPPackages(ctx context.Context, path, fingerprint string, execute bool, authorize func(context.Context) error) (_ NativeLNMPPackagePlan, dispatched bool, retErr error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	if execute {
		if os.Geteuid() != 0 {
			return NativeLNMPPackagePlan{}, false, errLNMPPackages
		}
		root, err := os.OpenRoot("/run")
		if err != nil {
			return NativeLNMPPackagePlan{}, false, err
		}
		defer func() { retErr = errors.Join(retErr, root.Close()) }()
		lock, err := lockDeliveryFile(ctx, root, lnmpPackageLock, errLNMPPackages)
		if err != nil {
			return NativeLNMPPackagePlan{}, false, err
		}
		defer func() { retErr = errors.Join(retErr, lock.Close()) }()
	}
	p, plan, args, err := readNativeLNMPPackagePlan(ctx, path)
	if err != nil || !execute {
		return plan, false, err
	}
	if plan.SHA256 != fingerprint {
		return plan, false, errLNMPPackages
	}
	if authorize != nil {
		if err := authorize(ctx); err != nil {
			return plan, false, err
		}
		p, plan, args, err = readNativeLNMPPackagePlan(ctx, path)
		if err != nil || plan.SHA256 != fingerprint {
			return plan, false, errors.Join(errLNMPPackages, err)
		}
	}
	if !plan.Installed {
		if err := ctx.Err(); err != nil {
			return plan, false, err
		}
		dispatched = true
		cmd := lnmpCommand(ctx, "/usr/bin/apt-get", append([]string{"--yes", "--no-remove", "--no-install-recommends",
			"-o", "Dpkg::Options::=--force-confold", "install"}, args...)...)
		if err := cmd.Run(); err != nil {
			return plan, dispatched, errors.Join(errLNMPPackages, err)
		}
	}
	if err := checkLNMPCleanPackageState(ctx); err != nil {
		return plan, dispatched, err
	}
	if err := p.checkServicePolicy(ctx); err != nil {
		return plan, dispatched, err
	}
	if !p.checkInstalled(ctx) {
		return plan, dispatched, errLNMPPackages
	}
	plan.Installed = true
	return plan, dispatched, nil
}

func readNativeLNMPPackagePlan(ctx context.Context, path string) (NativeLNMPPackages, NativeLNMPPackagePlan, []string, error) {
	p, err := loadNativeLNMPPackages(path)
	if err != nil {
		return p, NativeLNMPPackagePlan{}, nil, err
	}
	if err := p.checkServicePolicy(ctx); err != nil {
		return p, NativeLNMPPackagePlan{}, nil, err
	}
	if err := checkLNMPCleanPackageState(ctx); err != nil {
		return p, NativeLNMPPackagePlan{}, nil, err
	}
	plan, args, err := p.preview(ctx)
	return p, plan, args, err
}

func loadNativeLNMPPackages(path string) (NativeLNMPPackages, error) {
	var p NativeLNMPPackages
	if err := DecodeFile(path, &p); err != nil {
		return p, err
	}
	if !p.valid() || !supportedLNMPOperatingSystem() {
		return p, errLNMPPackages
	}
	return p, nil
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
	phpFPM := 0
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
				phpFPM++
				if p.Packages[match[1]+"-mysql"] != version {
					return false
				}
			} else if p.Packages[match[1]+"-fpm"] != version {
				return false
			}
		}
	}
	return nginx && mysql && phpFPM != 0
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
		for _, name := range []string{unit, unit + ".service"} {
			for _, action := range []string{"start", "stop", "restart", "try-restart", "reload", "force-reload"} {
				var denied *exec.ExitError
				err := lnmpCommand(ctx, lnmpServicePolicy, name, action).Run()
				if !errors.As(err, &denied) || denied.ExitCode() != 101 {
					return errors.Join(errLNMPPackages, ctx.Err())
				}
			}
		}
	}
	return nil
}

func (p NativeLNMPPackages) preview(ctx context.Context) (NativeLNMPPackagePlan, []string, error) {
	plan := NativeLNMPPackagePlan{Packages: p.Packages, PolicySHA256: p.PolicySHA256, Changes: []string{}}
	host, err := ServiceHostIdentity()
	if err != nil {
		return plan, nil, errors.Join(errLNMPPackages, err)
	}
	boot, err := nativeLNMPBootBaseline("")
	if err != nil {
		return plan, nil, errors.Join(errLNMPPackages, err)
	}
	plan.HostSHA256, plan.HostBootSHA256 = host, boot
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
	plan.SHA256, err = plan.fingerprint()
	return plan, args, err
}

func checkLNMPCleanPackageState(ctx context.Context) error {
	var pending bytes.Buffer
	cmd := lnmpCommand(ctx, "/usr/bin/dpkg", "--audit")
	cmd.Stdout = &snapshotWriter{ctx: ctx, dst: &pending, limit: 64 << 10}
	if err := cmd.Run(); err != nil {
		return errors.Join(errLNMPPackages, err)
	}
	if len(bytes.TrimSpace(pending.Bytes())) != 0 {
		return errors.New("native LNMP package installation requires a clean dpkg state")
	}
	return nil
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
