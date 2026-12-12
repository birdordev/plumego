package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

type PostgresPITRWitness struct {
	Table     string `json:"table"`
	KeyColumn string `json:"key_column"`
	BeforeKey *int64 `json:"before_key"`
	AfterKey  *int64 `json:"after_key"`
	Column    string `json:"column"`
	SHA256    string `json:"sha256"`
}

type PostgresPITRApprovalProfile struct {
	Restore        PostgresPITRProfile `json:"restore"`
	Name           string              `json:"name"`
	Database       string              `json:"database"`
	Role           string              `json:"role"`
	Postgres       string              `json:"postgres"`
	PostgresSHA256 string              `json:"postgres_sha256"`
	PSQL           string              `json:"psql"`
	PSQLSHA256     string              `json:"psql_sha256"`
	VerifySHA256   string              `json:"pg_verifybackup_sha256"`
	Witness        PostgresPITRWitness `json:"witness"`
	FailureAt      time.Time           `json:"failure_at"`
	MaxRPOMS       *int64              `json:"max_rpo_ms"`
	MaxRTOMS       int64               `json:"max_rto_ms"`
}

type PostgresPITRApproval struct {
	Name           string    `json:"name"`
	Database       string    `json:"database"`
	Target         string    `json:"target"`
	BindingSHA256  string    `json:"binding_sha256"`
	ManifestSHA256 string    `json:"manifest_sha256"`
	WALSHA256      string    `json:"wal_sha256"`
	SampleSHA256   string    `json:"sample_sha256"`
	RecoverUntil   time.Time `json:"recover_until"`
	FailureAt      time.Time `json:"failure_at"`
	MaxRPOMS       int64     `json:"max_rpo_ms"`
	MaxRTOMS       int64     `json:"max_rto_ms"`
}

func (p PostgresPITRApproval) Valid() bool {
	return namePattern.MatchString(p.Name) && sqlNamePattern.MatchString(p.Database) && namePattern.MatchString(p.Target) &&
		hexDigestPattern.MatchString(p.BindingSHA256) && hexDigestPattern.MatchString(p.ManifestSHA256) &&
		hexDigestPattern.MatchString(p.WALSHA256) && hexDigestPattern.MatchString(p.SampleSHA256) &&
		!p.RecoverUntil.IsZero() && !p.FailureAt.Before(p.RecoverUntil) &&
		p.RecoverUntil.Location() == time.UTC && p.RecoverUntil.Truncate(time.Microsecond).Equal(p.RecoverUntil) &&
		p.FailureAt.Location() == time.UTC && p.MaxRPOMS >= 0 && p.MaxRTOMS > 0
}

type PostgresPITREvidence struct {
	Format        int       `json:"format_version"`
	OperationID   string    `json:"operation_id"`
	PlanSHA256    string    `json:"plan_sha256"`
	SampleSHA256  string    `json:"sample_sha256"`
	SealSHA256    string    `json:"seal_sha256"`
	LastCommitAt  time.Time `json:"last_commit_at"`
	ReadBackAt    time.Time `json:"read_back_at"`
	ObservedRPOMS int64     `json:"observed_rpo_ms"`
	ObservedRTOMS int64     `json:"observed_rto_ms"`
	ObjectivesMet bool      `json:"objectives_met"`
}

func (p PostgresPITRApproval) Evidence(operation, fingerprint, seal string, lastCommit, readBack time.Time) (PostgresPITREvidence, bool) {
	if !identifier(operation) || !hexDigestPattern.MatchString(fingerprint) || !hexDigestPattern.MatchString(seal) ||
		lastCommit.IsZero() || lastCommit.After(p.RecoverUntil) || !readBack.After(p.FailureAt) {
		return PostgresPITREvidence{}, false
	}
	rpo := recoveryMillis(p.FailureAt.Sub(lastCommit))
	rto := recoveryMillis(readBack.Sub(p.FailureAt))
	return PostgresPITREvidence{Format: 1, OperationID: operation, PlanSHA256: fingerprint, SampleSHA256: p.SampleSHA256,
		SealSHA256: seal, LastCommitAt: lastCommit.UTC(), ReadBackAt: readBack.UTC(), ObservedRPOMS: rpo,
		ObservedRTOMS: rto, ObjectivesMet: rpo <= p.MaxRPOMS && rto <= p.MaxRTOMS}, true
}

func readPostgresPITRApproval(path string) (PostgresPITRApprovalProfile, error) {
	var p PostgresPITRApprovalProfile
	if err := DecodeFile(path, &p); err != nil {
		return p, err
	}
	w := p.Witness
	if p.MaxRPOMS == nil || *p.MaxRPOMS < 0 || p.MaxRTOMS <= 0 || p.FailureAt.After(time.Now()) ||
		p.FailureAt.Before(p.Restore.RecoverUntil) || p.Restore.RecoverUntil.IsZero() ||
		!namePattern.MatchString(p.Name) || !namePattern.MatchString(filepath.Base(p.Restore.Destination)) ||
		!sqlNamePattern.MatchString(p.Database) || !sqlNamePattern.MatchString(p.Role) ||
		!sqlNamePattern.MatchString(w.Table) || !sqlNamePattern.MatchString(w.KeyColumn) || !sqlNamePattern.MatchString(w.Column) ||
		w.BeforeKey == nil || w.AfterKey == nil || *w.BeforeKey == *w.AfterKey || !hexDigestPattern.MatchString(w.SHA256) {
		return p, errPostgresPITR
	}
	p.Restore.RecoverUntil = p.Restore.RecoverUntil.UTC().Truncate(time.Microsecond)
	p.FailureAt = p.FailureAt.UTC()
	return p, nil
}

func (p PostgresPITRApprovalProfile) plan(wal string) (PostgresPITRApproval, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return PostgresPITRApproval{}, err
	}
	plan := PostgresPITRApproval{Name: p.Name, Database: p.Database, Target: filepath.Base(p.Restore.Destination),
		BindingSHA256: sum(raw), ManifestSHA256: p.Restore.ManifestSHA, WALSHA256: wal, SampleSHA256: p.Witness.SHA256,
		RecoverUntil: p.Restore.RecoverUntil, FailureAt: p.FailureAt, MaxRPOMS: *p.MaxRPOMS, MaxRTOMS: p.MaxRTOMS}
	if !plan.Valid() {
		return PostgresPITRApproval{}, errPostgresPITR
	}
	return plan, nil
}

func PlanPostgresPITR(ctx context.Context, profile string) (PostgresPITRApproval, error) {
	p, err := readPostgresPITRApproval(profile)
	if err != nil {
		return PostgresPITRApproval{}, err
	}
	if err := p.preflight(ctx); err != nil {
		return PostgresPITRApproval{}, err
	}
	wal, err := p.freezeWAL(ctx, "")
	if err != nil {
		return PostgresPITRApproval{}, err
	}
	return p.plan(wal)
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
		digest, err := postgresPITRExecutable(ctx, executable.path)
		if err != nil || digest != executable.expected {
			return errPostgresPITR
		}
	}
	return nil
}
