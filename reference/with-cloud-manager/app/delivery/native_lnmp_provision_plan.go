package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
)

var errNativeLNMPProvision = errors.New("cannot verify the native LNMP website provisioning plan")

type NativeLNMPProvisionProfile struct {
	Packages string `json:"package_profile"`
	Database string `json:"database_profile"`
	Bundle   string `json:"bundle"`
	Journal  string `json:"journal"`
}

type NativeLNMPProvisionPlan struct {
	Site                string                 `json:"site"`
	Version             string                 `json:"version"`
	Packages            NativeLNMPPackagePlan  `json:"packages"`
	Database            NativeLNMPDatabasePlan `json:"database"`
	ReleaseArtifactSHA  string                 `json:"release_artifact_sha256"`
	ProvisionBindingSHA string                 `json:"provision_binding_sha256"`
	SHA256              string                 `json:"sha256"`
}

type NativeLNMPProvisionTarget struct {
	Site       string `json:"site"`
	Version    string `json:"version"`
	Identity   string `json:"identity"`
	Generation string `json:"generation"`
}

func DescribeNativeLNMPProvisionTarget(path string) (NativeLNMPProvisionTarget, error) {
	site, err := loadNativeLNMPProvision(path)
	if err != nil {
		return NativeLNMPProvisionTarget{}, err
	}
	packages, err := DescribeNativeLNMPPackageTarget(site.config.Packages)
	if err != nil {
		return NativeLNMPProvisionTarget{}, err
	}
	plan, err := site.describe()
	if err != nil {
		return NativeLNMPProvisionTarget{}, err
	}
	return plan.target(packages), nil
}

func (p NativeLNMPProvisionPlan) Target() (NativeLNMPProvisionTarget, error) {
	packages, err := p.Packages.Target()
	if err != nil {
		return NativeLNMPProvisionTarget{}, err
	}
	return p.target(packages), nil
}

func (p NativeLNMPProvisionPlan) target(packages NativeLNMPPackageTarget) NativeLNMPProvisionTarget {
	return NativeLNMPProvisionTarget{Site: p.Site, Version: p.Version, Identity: p.Database.TargetSHA256,
		Generation: sum([]byte("native-lnmp-provision-target-v1\x00" + p.ProvisionBindingSHA + p.Database.SHA256 + packages.Generation))}
}

type nativeLNMPProvision struct {
	config  NativeLNMPProvisionProfile
	db      nativeLNMPDatabase
	release NativeLNMPReleaseProfile
}

func PlanNativeLNMPProvision(ctx context.Context, profile string) (NativeLNMPProvisionPlan, error) {
	site, err := loadNativeLNMPProvision(profile)
	if err != nil {
		return NativeLNMPProvisionPlan{}, err
	}
	for _, target := range []string{site.db.site.MySQLData, site.config.Bundle} {
		if _, err := os.Lstat(target); err == nil {
			return NativeLNMPProvisionPlan{}, errors.Join(errNativeLNMPProvision, os.ErrExist)
		} else if !errors.Is(err, os.ErrNotExist) {
			return NativeLNMPProvisionPlan{}, errors.Join(errNativeLNMPProvision, err)
		}
	}
	packages, err := PlanNativeLNMPPackages(ctx, site.config.Packages)
	if err != nil {
		return NativeLNMPProvisionPlan{}, err
	}
	return site.plan(packages)
}

func loadNativeLNMPProvision(path string) (nativeLNMPProvision, error) {
	var p nativeLNMPProvision
	if err := DecodeFile(path, &p.config); err != nil {
		return p, err
	}
	d, err := describeNativeLNMPDatabase(p.config.Database)
	if err != nil {
		return p, err
	}
	p.db = d
	if !d.site.validForBundle(p.config.Bundle, true) || privateDirectory(p.config.Journal) != nil ||
		!safeAbsolute(p.config.Packages) {
		return p, errNativeLNMPProvision
	}
	for _, other := range []string{p.config.Bundle, d.site.MySQLData, d.site.Content, d.site.Config} {
		if !disjointSnapshotLocations(p.config.Journal, other) {
			return p, errNativeLNMPProvision
		}
	}
	for _, bin := range []NativeLNMPBinary{d.site.Nginx, d.site.PHP, d.site.MySQL} {
		if !validUnitPath(bin.Path) || !hexDigestPattern.MatchString(bin.SHA256) {
			return p, errNativeLNMPProvision
		}
	}
	receipt, err := json.Marshal(d.site.nativeLNMPBundleReceipt(p.config.Bundle, d.site.render()))
	if err != nil {
		return p, err
	}
	p.release.Candidate = NativeLNMPReleaseBundle{Profile: d.bootstrap.Site, Bundle: p.config.Bundle, SHA256: sum(receipt)}
	return p, nil
}

func (p nativeLNMPProvision) describe() (NativeLNMPProvisionPlan, error) {
	database, err := p.db.plan()
	if err != nil {
		return NativeLNMPProvisionPlan{}, err
	}
	journal, err := os.Lstat(p.config.Journal)
	if err != nil {
		return NativeLNMPProvisionPlan{}, err
	}
	identity := lnmpDirectoryIdentity(journal, 0)
	if identity == "" {
		return NativeLNMPProvisionPlan{}, errNativeLNMPProvision
	}
	binding, err := json.Marshal(struct {
		Profile         NativeLNMPProvisionProfile
		Site            NativeLNMPProfile
		JournalIdentity string
	}{p.config, p.db.site, identity})
	if err != nil {
		return NativeLNMPProvisionPlan{}, err
	}
	return NativeLNMPProvisionPlan{Site: database.Site, Version: p.db.site.Version,
		Database: database, ReleaseArtifactSHA: p.release.Candidate.SHA256, ProvisionBindingSHA: sum(binding)}, nil
}

func (p nativeLNMPProvision) plan(packages NativeLNMPPackagePlan) (NativeLNMPProvisionPlan, error) {
	plan, err := p.describe()
	if err != nil {
		return plan, err
	}
	plan.Packages = packages
	plan.SHA256, err = plan.fingerprint()
	if err != nil || !plan.Valid() {
		return NativeLNMPProvisionPlan{}, errors.Join(errNativeLNMPProvision, err)
	}
	return plan, nil
}

func (p NativeLNMPProvisionPlan) fingerprint() (string, error) {
	p.SHA256 = ""
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return sum(append([]byte("native-lnmp-provision-v1\x00"), raw...)), nil
}

func (p NativeLNMPProvisionPlan) Valid() bool {
	if !p.Packages.Valid() || !p.Database.Valid() || p.Site != p.Database.Site || !versionPattern.MatchString(p.Version) ||
		p.Packages.HostSHA256 != p.Database.HostSHA256 || p.Packages.HostBootSHA256 != p.Database.HostBootSHA256 ||
		!hexDigestPattern.MatchString(p.ReleaseArtifactSHA) || !hexDigestPattern.MatchString(p.ProvisionBindingSHA) {
		return false
	}
	fingerprint, err := p.fingerprint()
	return err == nil && fingerprint == p.SHA256
}

func (p nativeLNMPProvision) verifyProfile(expected NativeLNMPProvisionPlan) error {
	current, err := p.plan(expected.Packages)
	if err != nil || current.SHA256 != expected.SHA256 {
		return errors.Join(errNativeLNMPProvision, err)
	}
	target, err := DescribeNativeLNMPPackageTarget(p.config.Packages)
	approved, approvedErr := expected.Packages.Target()
	if err != nil || approvedErr != nil || target != approved {
		return errors.Join(errNativeLNMPProvision, err, approvedErr)
	}
	return nil
}
