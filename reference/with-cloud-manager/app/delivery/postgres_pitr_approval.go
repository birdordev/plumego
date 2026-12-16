package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
)

type PostgresPITRApprovalProfile struct {
	Restore         PostgresPITRProfile `json:"restore"`
	Name            string              `json:"name"`
	Database        string              `json:"database"`
	Role            string              `json:"role"`
	Postgres        string              `json:"postgres"`
	PostgresSHA256  string              `json:"postgres_sha256"`
	PSQL            string              `json:"psql"`
	PSQLSHA256      string              `json:"psql_sha256"`
	VerifySHA256    string              `json:"pg_verifybackup_sha256"`
	Witness         PITRWitness         `json:"witness"`
	FailureAt       time.Time           `json:"failure_at"`
	MaxRPOMS        *int64              `json:"max_rpo_ms"`
	MaxRTOMS        int64               `json:"max_rto_ms"`
	ConsoleRecovery bool                `json:"console_recovery,omitempty"`
}

type PostgresPITRApproval struct {
	Name              string    `json:"name"`
	Database          string    `json:"database"`
	Target            string    `json:"target"`
	BindingSHA256     string    `json:"binding_sha256"`
	ManifestSHA256    string    `json:"manifest_sha256"`
	WALSHA256         string    `json:"wal_sha256"`
	SampleSHA256      string    `json:"sample_sha256"`
	RecoverUntil      time.Time `json:"recover_until"`
	FailureAt         time.Time `json:"failure_at"`
	MaxRPOMS          int64     `json:"max_rpo_ms"`
	MaxRTOMS          int64     `json:"max_rto_ms"`
	CatalogGeneration string    `json:"catalog_generation,omitempty"`
}

func (p PostgresPITRApproval) Valid() bool {
	return namePattern.MatchString(p.Name) && sqlNamePattern.MatchString(p.Database) && namePattern.MatchString(p.Target) &&
		hexDigestPattern.MatchString(p.BindingSHA256) && hexDigestPattern.MatchString(p.ManifestSHA256) &&
		hexDigestPattern.MatchString(p.WALSHA256) && hexDigestPattern.MatchString(p.SampleSHA256) &&
		!p.RecoverUntil.IsZero() && !p.FailureAt.Before(p.RecoverUntil) &&
		p.RecoverUntil.Location() == time.UTC && p.RecoverUntil.Truncate(time.Microsecond).Equal(p.RecoverUntil) &&
		p.FailureAt.Location() == time.UTC && p.MaxRPOMS >= 0 && p.MaxRTOMS > 0 &&
		validPITRCatalogGeneration(p.BindingSHA256, p.CatalogGeneration)
}

func (p PostgresPITRApproval) Evidence(operation, fingerprint, seal string, lastCommit, readBack time.Time) (PITREvidence, bool) {
	if lastCommit.After(p.RecoverUntil) {
		return PITREvidence{}, false
	}
	return pitrEvidence(operation, fingerprint, seal, p.SampleSHA256, lastCommit, p.FailureAt, readBack, p.MaxRPOMS, p.MaxRTOMS)
}

// MatchesEvidence 核验 PostgreSQL 恢复回执的版本及审批绑定。
func (p PostgresPITRApproval) MatchesEvidence(operation, fingerprint, seal string, report PITREvidence) bool {
	if report.Format != 1 && report.Format != postgresPITRFullSealFormat {
		return false
	}
	expected, valid := p.Evidence(operation, fingerprint, seal, report.LastCommitAt, report.ReadBackAt)
	expected.Format = report.Format
	return valid && expected == report
}

func readPostgresPITRApproval(path string) (PostgresPITRApprovalProfile, error) {
	var p PostgresPITRApprovalProfile
	if err := DecodeFile(path, &p); err != nil {
		return p, err
	}
	if p.MaxRPOMS == nil || *p.MaxRPOMS < 0 || p.MaxRTOMS <= 0 || p.FailureAt.After(time.Now()) ||
		p.FailureAt.Before(p.Restore.RecoverUntil) || p.Restore.RecoverUntil.IsZero() ||
		!namePattern.MatchString(p.Name) || !namePattern.MatchString(filepath.Base(p.Restore.Destination)) ||
		!sqlNamePattern.MatchString(p.Database) || !sqlNamePattern.MatchString(p.Role) ||
		!p.Witness.valid() {
		return p, errPostgresPITR
	}
	p.Restore.RecoverUntil = p.Restore.RecoverUntil.UTC().Truncate(time.Microsecond)
	p.FailureAt = p.FailureAt.UTC()
	return p, nil
}

func (p PostgresPITRApprovalProfile) binding() (string, error) {
	p.ConsoleRecovery = false
	return pitrProfileBinding(p)
}

func (p PostgresPITRApprovalProfile) plan(wal string) (PostgresPITRApproval, error) {
	binding, err := p.binding()
	if err != nil {
		return PostgresPITRApproval{}, err
	}
	plan := PostgresPITRApproval{Name: p.Name, Database: p.Database, Target: filepath.Base(p.Restore.Destination),
		BindingSHA256: binding, ManifestSHA256: p.Restore.ManifestSHA, WALSHA256: wal, SampleSHA256: p.Witness.SHA256,
		RecoverUntil: p.Restore.RecoverUntil, FailureAt: p.FailureAt, MaxRPOMS: *p.MaxRPOMS, MaxRTOMS: p.MaxRTOMS}
	if !plan.Valid() {
		return PostgresPITRApproval{}, errPostgresPITR
	}
	return plan, nil
}

func PlanPostgresPITR(ctx context.Context, profile string) (PostgresPITRApproval, error) {
	return planPostgresPITR(ctx, profile, false)
}

func PlanConsolePostgresPITR(ctx context.Context, profile string) (PostgresPITRApproval, error) {
	return planPostgresPITR(ctx, profile, true)
}

func planPostgresPITR(ctx context.Context, profile string, console bool) (PostgresPITRApproval, error) {
	p, err := readPostgresPITRApproval(profile)
	if err != nil {
		return PostgresPITRApproval{}, err
	}
	if console && !p.ConsoleRecovery {
		return PostgresPITRApproval{}, errPostgresPITR
	}
	if err := p.preflight(ctx); err != nil {
		return PostgresPITRApproval{}, err
	}
	wal, err := p.freezeWAL(ctx, "")
	if err != nil {
		return PostgresPITRApproval{}, err
	}
	plan, err := p.plan(wal)
	if err == nil && console {
		plan.CatalogGeneration = pitrCatalogGeneration(plan.BindingSHA256)
	}
	return plan, err
}

func (p PostgresPITRApprovalProfile) preflight(ctx context.Context) error {
	if err := p.Restore.validate(); err != nil {
		return err
	}
	if _, err := os.Lstat(p.Restore.Destination); !errors.Is(err, os.ErrNotExist) {
		return errPostgresPITR
	}
	meta, err := readPrivate(filepath.Join(p.Restore.BaseBackup, "backup_manifest"), 64<<20)
	if err != nil || sum(meta) != p.Restore.ManifestSHA || verifyPostgresArchiveIdentity(p.Restore.WALArchive, meta) != nil {
		return errPostgresPITR
	}
	for _, executable := range [...]struct{ path, expected string }{{p.Postgres, p.PostgresSHA256}, {p.PSQL, p.PSQLSHA256}, {p.Restore.VerifyBackup, p.VerifySHA256}} {
		digest, err := pitrExecutable(ctx, executable.path)
		if err != nil || digest != executable.expected {
			return errPostgresPITR
		}
	}
	return nil
}
