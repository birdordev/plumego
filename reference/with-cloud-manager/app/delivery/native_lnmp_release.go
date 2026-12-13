package delivery

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

var errLNMPRelease = errors.New("cannot verify or activate the native LNMP release")

type NativeLNMPReleaseProfile struct {
	Candidate      NativeLNMPReleaseBundle  `json:"candidate"`
	Current        *NativeLNMPReleaseBundle `json:"current,omitempty"`
	ReloadNginx    bool                     `json:"reload_nginx,omitempty"`
	ConsoleActions []string                 `json:"console_actions,omitempty"`
}

type NativeLNMPReleaseBundle struct {
	Profile string `json:"site_profile"`
	Bundle  string `json:"bundle"`
	SHA256  string `json:"receipt_sha256"`
}

type NativeLNMPReleaseResult struct {
	Site     string `json:"site"`
	Version  string `json:"version"`
	Previous string `json:"previous,omitempty"`
	SHA256   string `json:"sha256"`
	State    string `json:"state"`
}

type nativeLNMPRelease struct {
	site  NativeLNMPProfile
	files map[string]string
	units []string
}

func PlanNativeLNMPRelease(ctx context.Context, profile string) (NativeLNMPReleaseResult, error) {
	return activateNativeLNMP(ctx, profile, "", false)
}

func ApplyNativeLNMPRelease(ctx context.Context, profile, fingerprint string) (NativeLNMPReleaseResult, error) {
	if !hexDigestPattern.MatchString(fingerprint) {
		return NativeLNMPReleaseResult{}, errLNMPRelease
	}
	return activateNativeLNMP(ctx, profile, fingerprint, true)
}

func activateNativeLNMP(ctx context.Context, path, fingerprint string, execute bool) (_ NativeLNMPReleaseResult, retErr error) {
	var p NativeLNMPReleaseProfile
	if err := DecodeFile(path, &p); err != nil {
		return NativeLNMPReleaseResult{}, err
	}
	if runtime.GOOS != "linux" || execute && os.Geteuid() != 0 {
		return NativeLNMPReleaseResult{}, errLNMPRelease
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	candidate, previous, err := p.load(ctx)
	if err != nil {
		return NativeLNMPReleaseResult{}, err
	}
	binding, err := json.Marshal(p)
	if err != nil {
		return NativeLNMPReleaseResult{}, err
	}
	result := NativeLNMPReleaseResult{Site: candidate.site.Name, Version: candidate.site.Version, Previous: previous.site.Version,
		SHA256: sum(binding), State: "planned"}
	units, lock, err := openLNMPSystemUnits(ctx)
	if err != nil {
		return result, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), units.Close()) }()
	if err := verifyLNMPUnitBaseline(units, candidate.units, previous.files); err != nil || execute && result.SHA256 != fingerprint {
		return result, errLNMPRelease
	}
	result.State, err = p.apply(ctx, units, candidate, previous, execute)
	return result, err
}

func (p NativeLNMPReleaseProfile) load(ctx context.Context) (nativeLNMPRelease, nativeLNMPRelease, error) {
	candidate, err := p.Candidate.load(ctx)
	if err != nil {
		return nativeLNMPRelease{}, nativeLNMPRelease{}, err
	}
	var previous nativeLNMPRelease
	if p.Current != nil {
		previous, err = p.Current.load(ctx)
		if err != nil {
			return nativeLNMPRelease{}, nativeLNMPRelease{}, errLNMPRelease
		}
	}
	if p.ReloadNginx {
		if !compatibleLNMPNginxReload(candidate, previous) {
			return nativeLNMPRelease{}, nativeLNMPRelease{}, errLNMPRelease
		}
	} else if p.Current != nil && !compatibleLNMPRelease(candidate.site, previous.site) {
		return nativeLNMPRelease{}, nativeLNMPRelease{}, errLNMPRelease
	}
	return candidate, previous, nil
}

func (p NativeLNMPReleaseProfile) apply(ctx context.Context, units *os.Root, candidate, previous nativeLNMPRelease, execute bool) (string, error) {
	if p.ReloadNginx {
		return reloadLNMPNginx(ctx, candidate, previous, execute)
	}
	if !execute {
		return "planned", nil
	}
	if err := candidate.installConfig(); err != nil {
		return "planned", err
	}
	if previous.files != nil {
		if err := runLNMPSystemctl(ctx, append([]string{"stop"}, candidate.units...)...); err != nil {
			restore, stop := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
			defer stop()
			if rollbackErr := previous.startAndCheck(restore); rollbackErr != nil {
				return "rollback_failed", errors.Join(err, rollbackErr)
			}
			return "rolled_back", err
		}
	}
	return switchLNMPRelease(ctx, units, candidate, previous)
}

func (b NativeLNMPReleaseBundle) load(ctx context.Context) (nativeLNMPRelease, error) {
	var result nativeLNMPRelease
	site, receipt, err := b.inspect()
	if err != nil {
		return result, err
	}
	result.site = site
	for _, binary := range []NativeLNMPBinary{result.site.Nginx, result.site.PHP, result.site.MySQL} {
		if checkProjectArtifact(ctx, binary.Path, binary.SHA256, true) != nil {
			return result, errLNMPRelease
		}
	}
	if !result.site.verifyPHPINI(ctx) {
		return result, errLNMPRelease
	}
	result.files = result.site.render()
	if len(receipt.Files) != len(result.files) {
		return result, errLNMPRelease
	}
	for name, expected := range result.files {
		actual, err := readPrivate(filepath.Join(b.Bundle, name), 64<<10)
		if err != nil || string(actual) != expected || receipt.Files[name] != sum(actual) {
			return result, errLNMPRelease
		}
	}
	base := "plumego-lnmp-" + result.site.Name
	result.units = []string{base + "-mysql.service", base + "-php.service", base + "-nginx.service"}
	return result, nil
}

func (b NativeLNMPReleaseBundle) inspect() (NativeLNMPProfile, NativeLNMPReceipt, error) {
	var site NativeLNMPProfile
	if DecodeFile(b.Profile, &site) != nil || !site.valid(b.Bundle) || privateDirectory(b.Bundle) != nil ||
		!hexDigestPattern.MatchString(b.SHA256) {
		return NativeLNMPProfile{}, NativeLNMPReceipt{}, errLNMPRelease
	}
	path := filepath.Join(b.Bundle, "receipt.json")
	body, err := readPrivate(path, 64<<10)
	var receipt NativeLNMPReceipt
	if err != nil || sum(body) != b.SHA256 || decodeSiteJSON(body, &receipt) != nil || receipt.Name != site.Name ||
		receipt.Version != site.Version || receipt.Destination != b.Bundle || receipt.HealthURL != nativeLNMPHealthURL(site.WebPort) {
		return NativeLNMPProfile{}, NativeLNMPReceipt{}, errLNMPRelease
	}
	return site, receipt, nil
}

func compatibleLNMPRelease(candidate, current NativeLNMPProfile) bool {
	if candidate.Version == current.Version || !disjointSnapshotLocations(candidate.Config, current.Config) {
		return false
	}
	candidate.Config, candidate.Version, candidate.Content, candidate.Nginx, candidate.PHP, candidate.PHPINI =
		current.Config, current.Version, current.Content, current.Nginx, current.PHP, current.PHPINI
	return candidate == current
}

func compatibleLNMPNginxReload(candidate, previous nativeLNMPRelease) bool {
	c, p := candidate.site, previous.site
	if !c.NginxReload || !p.NginxReload || c.Version == p.Version || c.Content == p.Content || len(candidate.units) != 3 {
		return false
	}
	files := candidate.nginxConfigFiles()
	for name, body := range candidate.files {
		if !slices.Contains(files, name) && previous.files[name] != body {
			return false
		}
	}
	// The PHP manifest already bound php.ini by value.
	c.Version, c.Content, c.PHPINI = p.Version, p.Content, p.PHPINI
	return c == p
}

func (r nativeLNMPRelease) nginxConfigFiles() []string {
	return []string{"nginx.conf", strings.TrimSuffix(r.units[2], ".service") + ".sha256"}
}

func reloadLNMPNginx(ctx context.Context, candidate, previous nativeLNMPRelease, execute bool) (_ string, retErr error) {
	root, err := openLNMPConfigRoot(candidate.site.Config)
	if err != nil {
		return "planned", err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	files := candidate.nginxConfigFiles()
	for name, expected := range previous.files {
		if slices.Contains(previous.units, name) {
			continue
		}
		body, exists, err := readLNMPInstalledFile(root, name)
		if err != nil || !exists || body != expected && (!slices.Contains(files, name) || body != candidate.files[name]) {
			return "planned", errLNMPRelease
		}
	}
	initial, err := lnmpInvocations(ctx, candidate.units)
	if err != nil {
		return "planned", err
	}
	if err := candidate.testNginxConfig(ctx, root); err != nil || !execute {
		return "planned", err
	}
	err = candidate.applyNginxConfig(ctx, root, previous, initial)
	if err == nil {
		return "active", nil
	}
	restore, cancel := context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
	defer cancel()
	if rollbackErr := previous.applyNginxConfig(restore, root, candidate, initial); rollbackErr != nil {
		return "rollback_failed", errors.Join(err, rollbackErr)
	}
	return "rolled_back", err
}

func (r nativeLNMPRelease) testNginxConfig(ctx context.Context, root *os.Root) error {
	temp := ".plumego-nginx-test-" + rand.Text()
	if err := writeLNMPInstalledFile(root, temp, r.files["nginx.conf"], false); err != nil {
		return err
	}
	cmd := lnmpCommand(ctx, "/usr/sbin/runuser", "-u", r.site.SiteUser, "--", r.site.Nginx.Path,
		"-c", filepath.Join(r.site.Config, temp), "-t")
	if cmd.Run() != nil {
		return errors.Join(errors.New("native LNMP Nginx configuration test failed"), root.Remove(temp))
	}
	return root.Remove(temp)
}

func (r nativeLNMPRelease) applyNginxConfig(ctx context.Context, root *os.Root, old nativeLNMPRelease, initial string) error {
	// Accept each file only if it matches one of the two approved releases,
	// including after an interrupted write of the config and checksum pair.
	current, err := lnmpInvocations(ctx, r.units)
	if err != nil || current != initial {
		return errLNMPRelease
	}
	if err := replaceLNMPUnits(root, r.nginxConfigFiles(), r.files, old.files); err != nil {
		return err
	}
	if err := runLNMPSystemctl(ctx, "kill", "--kill-whom=main", "--signal=HUP", r.units[2]); err != nil {
		return err
	}
	if !r.awaitNginxRevision(ctx) {
		return errors.New("native LNMP Nginx revision did not pass readiness")
	}
	current, err = lnmpInvocations(ctx, r.units)
	if err != nil || current != initial {
		return errLNMPRelease
	}
	return nil
}

func (r nativeLNMPRelease) awaitNginxRevision(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	dialer := net.Dialer{Timeout: time.Second}
	client := http.Client{Transport: &http.Transport{DialContext: dialer.DialContext, DisableKeepAlives: true}, Timeout: 2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	endpoint, want := nativeLNMPHealthURL(r.site.WebPort), r.site.nginxRevision()
	for ctx.Err() == nil {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return false
		}
		res, err := client.Do(req)
		if err == nil {
			if closeErr := res.Body.Close(); closeErr == nil && res.StatusCode >= 200 && res.StatusCode < 300 && slices.Equal(res.Header.Values(lnmpNginxRevisionHeader), []string{want}) {
				return ctx.Err() == nil
			}
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	return false
}

func switchLNMPRelease(ctx context.Context, units *os.Root, candidate, previous nativeLNMPRelease) (string, error) {
	err := replaceLNMPUnits(units, candidate.units, candidate.files, previous.files)
	if err == nil {
		err = candidate.startAndCheck(ctx)
	}
	if err == nil {
		return "active", nil
	}
	restore, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
	defer cancel()
	if rollbackErr := rollbackLNMPRelease(restore, units, candidate, previous); rollbackErr != nil {
		return "rollback_failed", errors.Join(err, rollbackErr)
	}
	return "rolled_back", err
}

func rollbackLNMPRelease(ctx context.Context, units *os.Root, candidate, previous nativeLNMPRelease) error {
	for _, name := range candidate.units {
		actual, exists, err := readLNMPInstalledFile(units, name)
		if err != nil || exists && actual != candidate.files[name] && actual != previous.files[name] {
			return errLNMPRelease
		}
	}
	// A partial unit write may have installed only some units. Stop each present unit.
	for _, name := range candidate.units {
		if _, exists, err := readLNMPInstalledFile(units, name); err != nil {
			return err
		} else if exists && runLNMPSystemctl(ctx, "stop", name) != nil {
			return errLNMPRelease
		}
	}
	if err := replaceLNMPUnits(units, candidate.units, previous.files, candidate.files); err != nil {
		return err
	}
	if previous.files == nil {
		return runLNMPSystemctl(ctx, "daemon-reload")
	}
	if err := previous.installConfig(); err != nil {
		return err
	}
	return previous.startAndCheck(ctx)
}

func (r nativeLNMPRelease) startAndCheck(ctx context.Context) error {
	if err := runLNMPSystemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	for _, unit := range r.units {
		if _, err := readLNMPUnitRuntime(ctx, unit); err != nil {
			return err
		}
	}
	for _, unit := range r.units {
		if err := runLNMPSystemctl(ctx, "start", unit); err != nil {
			return err
		}
	}
	initial, err := lnmpInvocations(ctx, r.units)
	if err != nil || !awaitProjectReadiness(ctx, nativeLNMPHealthURL(r.site.WebPort), 18*time.Second) {
		return errors.New("native LNMP application did not become ready")
	}
	final, err := lnmpInvocations(ctx, r.units)
	if err != nil || final != initial {
		return errors.New("native LNMP unit identity changed during readiness verification")
	}
	return nil
}

func lnmpInvocations(ctx context.Context, units []string) (string, error) {
	var identities []string
	for _, unit := range units {
		fields, err := readLNMPUnitRuntime(ctx, unit)
		if err != nil {
			return "", err
		}
		if fields["ActiveState"] != "active" || fields["SubState"] != "running" || !machineIDPattern.MatchString(fields["InvocationID"]) {
			return "", errLNMPRelease
		}
		identities = append(identities, fields["InvocationID"])
	}
	return strings.Join(identities, "\x00"), nil
}

func readLNMPUnitRuntime(ctx context.Context, unit string) (map[string]string, error) {
	fields, err := lnmpUnitRuntimeFields(ctx, unit)
	if err != nil {
		return nil, err
	}
	if fields["FragmentPath"] != filepath.Join(lnmpSystemUnitDirectory, unit) ||
		fields["DropInPaths"] != "" || fields["NeedDaemonReload"] != "no" {
		return nil, errLNMPRelease
	}
	return fields, nil
}

func lnmpUnitRuntimeFields(ctx context.Context, unit string) (map[string]string, error) {
	cmd := lnmpCommand(ctx, "/usr/bin/systemctl", "show",
		"--property=FragmentPath,DropInPaths,NeedDaemonReload,InvocationID,ActiveState,SubState,UnitFileState,LoadState", unit)
	body, err := cmd.Output()
	if err != nil || len(body) > 4096 {
		return nil, errors.Join(errLNMPRelease, err)
	}
	fields := make(map[string]string)
	for line := range strings.SplitSeq(string(body), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok {
			fields[key] = value
		}
	}
	return fields, nil
}

func runLNMPSystemctl(ctx context.Context, args ...string) error {
	if lnmpCommand(ctx, "/usr/bin/systemctl", args...).Run() != nil {
		return errors.New("native LNMP systemd action failed")
	}
	return nil
}
