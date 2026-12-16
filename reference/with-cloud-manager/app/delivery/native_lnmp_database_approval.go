package delivery

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

type NativeLNMPDatabasePlan struct {
	Site           string `json:"site"`
	Database       string `json:"database"`
	User           string `json:"user"`
	HostSHA256     string `json:"host_sha256"`
	HostBootSHA256 string `json:"host_boot_sha256"`
	TargetSHA256   string `json:"target_sha256"`
	BindingSHA256  string `json:"binding_sha256"`
	SHA256         string `json:"sha256"`
}

func (p NativeLNMPDatabasePlan) fingerprint() (string, error) {
	p.SHA256 = ""
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return sum(append([]byte("native-lnmp-database-plan-v1\x00"), raw...)), nil
}

func (p NativeLNMPDatabasePlan) Valid() bool {
	if !namePattern.MatchString(p.Site) || !sqlNamePattern.MatchString(p.Database) || !sqlNamePattern.MatchString(p.User) ||
		!hexDigestPattern.MatchString(p.HostSHA256) || !hexDigestPattern.MatchString(p.HostBootSHA256) ||
		!hexDigestPattern.MatchString(p.TargetSHA256) || !hexDigestPattern.MatchString(p.BindingSHA256) {
		return false
	}
	fingerprint, err := p.fingerprint()
	return err == nil && fingerprint == p.SHA256
}

// 文件代次只取设备、inode 和状态变更时间，避免公开可用于猜测口令的内容摘要。
func (d nativeLNMPDatabase) passwordFileGeneration() (string, error) {
	generation := "lnmp-password-files-v1"
	for _, path := range []string{d.site.Password, d.bootstrap.AdminPassword} {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
			return "", errors.Join(errLNMPDatabase, err)
		}
		identity, changed := workspaceRangeStat(info)
		if identity == "" || changed == "" {
			return "", errLNMPDatabase
		}
		generation += "\x00" + identity + "\x00" + changed
	}
	return sum([]byte(generation)), nil
}

func (d nativeLNMPDatabase) plan() (plan NativeLNMPDatabasePlan, err error) {
	parent, err := os.Lstat(filepath.Dir(d.site.MySQLData))
	if err != nil {
		return plan, err
	}
	identity := lnmpDirectoryIdentity(parent, 0)
	if identity == "" {
		return plan, errLNMPDatabase
	}
	host, err := ServiceHostIdentity()
	if err != nil {
		return plan, err
	}
	boot, err := nativeLNMPBootBaseline("")
	if err != nil {
		return plan, err
	}
	raw, err := json.Marshal(struct {
		Server               NativeLNMPBinary
		Client               NativeLNMPBinary
		ServiceUser          string
		UID, GID             int
		ApplicationFile      string
		AdministratorFile    string
		ParentIdentity       string
		CredentialGeneration string `json:",omitempty"`
	}{d.site.MySQL, d.bootstrap.Client, d.site.MySQLUser, d.uid, d.gid, d.site.Password, d.bootstrap.AdminPassword, identity, d.credentialGeneration})
	if err != nil {
		return plan, err
	}
	plan = NativeLNMPDatabasePlan{Site: d.site.Name, Database: d.site.Database, User: d.site.DBUser,
		HostSHA256: host, HostBootSHA256: boot, TargetSHA256: sum([]byte(d.site.MySQLData)), BindingSHA256: sum(raw)}
	plan.SHA256, err = plan.fingerprint()
	return plan, err
}

// PlanNativeLNMPDatabase verifies the pinned bootstrap inputs and the absent destination.
func PlanNativeLNMPDatabase(ctx context.Context, profile string) (NativeLNMPDatabasePlan, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	d, err := loadNativeLNMPDatabase(ctx, profile)
	if err != nil {
		return NativeLNMPDatabasePlan{}, err
	}
	if _, err := os.Lstat(d.site.MySQLData); err == nil {
		return NativeLNMPDatabasePlan{}, errors.Join(errLNMPDatabase, os.ErrExist)
	} else if !errors.Is(err, os.ErrNotExist) {
		return NativeLNMPDatabasePlan{}, errors.Join(errLNMPDatabase, err)
	}
	return d.plan()
}

// DescribeNativeLNMPDatabase reads the configured identity for the connector catalog.
func DescribeNativeLNMPDatabase(profile string) (NativeLNMPDatabasePlan, error) {
	d, err := describeNativeLNMPDatabase(profile)
	if err != nil {
		return NativeLNMPDatabasePlan{}, err
	}
	return d.plan()
}

// ExecuteNativeLNMPDatabase authorizes staging and publication separately under the destination lock.
func ExecuteNativeLNMPDatabase(ctx context.Context, profile, operation string, expected NativeLNMPDatabasePlan,
	authorize func(context.Context) error,
) (NativeLNMPDatabaseEvidence, bool, error) {
	if !expected.Valid() || !identifier(operation) || authorize == nil {
		return NativeLNMPDatabaseEvidence{}, false, errLNMPDatabase
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	d, err := loadNativeLNMPDatabase(ctx, profile)
	if err != nil {
		return NativeLNMPDatabaseEvidence{}, false, err
	}
	if err := d.matchesApproval(expected); err != nil {
		return NativeLNMPDatabaseEvidence{}, false, err
	}
	gate := func(parent *os.File) error {
		if err := authorize(ctx); err != nil {
			return err
		}
		current, err := loadNativeLNMPDatabase(ctx, profile)
		if err != nil {
			return err
		}
		if err := current.matchesApproval(expected); err != nil {
			return err
		}
		if subtle.ConstantTimeCompare([]byte(d.appPassword), []byte(current.appPassword)) != 1 ||
			subtle.ConstantTimeCompare([]byte(d.adminPassword), []byte(current.adminPassword)) != 1 {
			return errLNMPDatabase
		}
		return errors.Join(checkLNMPNewTarget(parent, d.site.MySQLData), ctx.Err())
	}
	var evidence NativeLNMPDatabaseEvidence
	dispatched := false
	_, err = d.initializeDatabase(ctx, func(parent *os.File) error {
		if err := gate(parent); err != nil {
			return err
		}
		dispatched = true
		return nil
	}, func(parent *os.File, stage string) error {
		if err := gate(parent); err != nil {
			return err
		}
		var err error
		evidence, err = d.writeBootstrapEvidence(stage, operation, expected)
		return err
	})
	if err != nil {
		return NativeLNMPDatabaseEvidence{}, dispatched, err
	}
	return evidence, dispatched, nil
}

func (d nativeLNMPDatabase) matchesApproval(expected NativeLNMPDatabasePlan) error {
	actual, err := d.plan()
	if err != nil || actual != expected {
		return errors.Join(errLNMPDatabase, err)
	}
	return nil
}
