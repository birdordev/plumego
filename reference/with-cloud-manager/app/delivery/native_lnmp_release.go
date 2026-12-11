package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var errLNMPRelease = errors.New("cannot verify or activate the native LNMP release")

type NativeLNMPReleaseProfile struct {
	Candidate NativeLNMPReleaseBundle  `json:"candidate"`
	Current   *NativeLNMPReleaseBundle `json:"current,omitempty"`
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

func activateNativeLNMP(ctx context.Context, path, fingerprint string, execute bool) (NativeLNMPReleaseResult, error) {
	var p NativeLNMPReleaseProfile
	if err := DecodeFile(path, &p); err != nil {
		return NativeLNMPReleaseResult{}, err
	}
	if runtime.GOOS != "linux" || execute && os.Geteuid() != 0 {
		return NativeLNMPReleaseResult{}, errLNMPRelease
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	candidate, err := p.Candidate.load(ctx)
	if err != nil {
		return NativeLNMPReleaseResult{}, err
	}
	var previous nativeLNMPRelease
	if p.Current != nil {
		previous, err = p.Current.load(ctx)
		if err != nil || !compatibleLNMPRelease(candidate.site, previous.site) {
			return NativeLNMPReleaseResult{}, errLNMPRelease
		}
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
	defer func() { _ = errors.Join(lock.Close(), units.Close()) }()
	if err := verifyLNMPUnitBaseline(units, candidate.units, previous.files); err != nil || execute && result.SHA256 != fingerprint {
		return result, errLNMPRelease
	}
	if !execute {
		return result, nil
	}
	if err := candidate.installConfig(); err != nil {
		return result, err
	}
	if previous.files != nil {
		if err := runLNMPSystemctl(ctx, append([]string{"stop"}, candidate.units...)...); err != nil {
			restore, stop := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
			defer stop()
			result.State = "rolled_back"
			if rollbackErr := previous.startAndCheck(restore); rollbackErr != nil {
				result.State = "rollback_failed"
				return result, errors.Join(err, rollbackErr)
			}
			return result, err
		}
	}
	state, err := switchLNMPRelease(ctx, units, candidate, previous)
	result.State = state
	return result, err
}

func (b NativeLNMPReleaseBundle) load(ctx context.Context) (nativeLNMPRelease, error) {
	var result nativeLNMPRelease
	if DecodeFile(b.Profile, &result.site) != nil || !result.site.valid(b.Bundle) || privateDirectory(b.Bundle) != nil ||
		!hexDigestPattern.MatchString(b.SHA256) {
		return result, errLNMPRelease
	}
	path := filepath.Join(b.Bundle, "receipt.json")
	body, err := readPrivate(path, 64<<10)
	var receipt NativeLNMPReceipt
	if err != nil || sum(body) != b.SHA256 || decodeSiteJSON(body, &receipt) != nil || receipt.Name != result.site.Name ||
		receipt.Version != result.site.Version || receipt.Destination != b.Bundle || receipt.HealthURL != nativeLNMPHealthURL(result.site.WebPort) {
		return result, errLNMPRelease
	}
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

func compatibleLNMPRelease(candidate, current NativeLNMPProfile) bool {
	if candidate.Version == current.Version || !disjointSnapshotLocations(candidate.Config, current.Config) {
		return false
	}
	candidate.Config, candidate.Version, candidate.Content, candidate.Nginx, candidate.PHP, candidate.PHPINI =
		current.Config, current.Version, current.Content, current.Nginx, current.PHP, current.PHPINI
	return candidate == current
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
		cmd := lnmpCommand(ctx, "/usr/bin/systemctl", "show", "--property=InvocationID,ActiveState,SubState", unit)
		body, err := cmd.Output()
		if err != nil || len(body) > 4096 {
			return "", errLNMPRelease
		}
		fields := make(map[string]string)
		for line := range strings.SplitSeq(string(body), "\n") {
			key, value, ok := strings.Cut(line, "=")
			if ok {
				fields[key] = value
			}
		}
		if fields["ActiveState"] != "active" || fields["SubState"] != "running" || !machineIDPattern.MatchString(fields["InvocationID"]) {
			return "", errLNMPRelease
		}
		identities = append(identities, fields["InvocationID"])
	}
	return strings.Join(identities, "\x00"), nil
}

func runLNMPSystemctl(ctx context.Context, args ...string) error {
	if lnmpCommand(ctx, "/usr/bin/systemctl", args...).Run() != nil {
		return errors.New("native LNMP systemd action failed")
	}
	return nil
}
