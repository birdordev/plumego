package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

type NativeLNMPPackageTarget struct {
	HostSHA256 string `json:"host_sha256"`
	Generation string `json:"generation"`
}

func (p NativeLNMPPackagePlan) Valid() bool {
	if !hexDigestPattern.MatchString(p.HostSHA256) || !hexDigestPattern.MatchString(p.HostBootSHA256) ||
		!p.input().valid() || p.Changes == nil || p.Installed != (len(p.Changes) == 0) {
		return false
	}
	for _, change := range p.Changes {
		if strings.ContainsAny(change, "\x00\r\n") || !(strings.HasPrefix(change, "Inst ") || strings.HasPrefix(change, "Conf ")) {
			return false
		}
	}
	fingerprint, err := p.fingerprint()
	return err == nil && fingerprint == p.SHA256
}

func (p NativeLNMPPackagePlan) input() NativeLNMPPackages {
	return NativeLNMPPackages{PolicySHA256: p.PolicySHA256, Packages: p.Packages}
}

func (p NativeLNMPPackagePlan) fingerprint() (string, error) {
	raw, err := json.Marshal(struct {
		Input          NativeLNMPPackages
		HostSHA256     string
		HostBootSHA256 string
		Changes        []string
	}{p.input(), p.HostSHA256, p.HostBootSHA256, p.Changes})
	if err != nil {
		return "", err
	}
	return sum(append([]byte("native-lnmp-packages-v2\x00"), raw...)), nil
}

func (p NativeLNMPPackagePlan) Target() (NativeLNMPPackageTarget, error) {
	raw, err := json.Marshal(struct {
		Input          NativeLNMPPackages
		HostSHA256     string
		HostBootSHA256 string
	}{p.input(), p.HostSHA256, p.HostBootSHA256})
	if err != nil {
		return NativeLNMPPackageTarget{}, err
	}
	return NativeLNMPPackageTarget{HostSHA256: p.HostSHA256, Generation: sum(append([]byte("native-lnmp-package-target-v1\x00"), raw...))}, nil
}

func DescribeNativeLNMPPackageTarget(path string) (NativeLNMPPackageTarget, error) {
	p, err := loadNativeLNMPPackages(path)
	if err != nil {
		return NativeLNMPPackageTarget{}, err
	}
	host, err := ServiceHostIdentity()
	if err != nil {
		return NativeLNMPPackageTarget{}, err
	}
	boot, err := nativeLNMPBootBaseline("")
	if err != nil {
		return NativeLNMPPackageTarget{}, err
	}
	return (NativeLNMPPackagePlan{HostSHA256: host, HostBootSHA256: boot, PolicySHA256: p.PolicySHA256, Packages: p.Packages}).Target()
}

func ExecuteNativeLNMPPackagePlan(ctx context.Context, path string, expected NativeLNMPPackagePlan, authorize func(context.Context) error) (bool, error) {
	if !expected.Valid() || authorize == nil {
		return false, errLNMPPackages
	}
	_, dispatched, err := applyNativeLNMPPackages(ctx, path, expected.SHA256, true, authorize)
	return dispatched, err
}

func ObserveNativeLNMPPackagePlan(ctx context.Context, path string, expected NativeLNMPPackagePlan) error {
	if !expected.Valid() {
		return errLNMPPackages
	}
	actual, err := DescribeNativeLNMPPackageTarget(path)
	target, targetErr := expected.Target()
	if err != nil || targetErr != nil || actual != target {
		return errors.Join(errLNMPPackages, err, targetErr)
	}
	p := expected.input()
	if err := p.checkServicePolicy(ctx); err != nil {
		return err
	}
	if err := checkLNMPCleanPackageState(ctx); err != nil {
		return err
	}
	if !p.checkInstalled(ctx) {
		return errLNMPPackages
	}
	return nil
}
