package delivery

import (
	"context"
	"os"
	"path/filepath"
	"time"
)

type PITRWitness struct {
	Table     string `json:"table"`
	KeyColumn string `json:"key_column"`
	BeforeKey *int64 `json:"before_key"`
	AfterKey  *int64 `json:"after_key"`
	Column    string `json:"column"`
	SHA256    string `json:"sha256"`
}

func (w PITRWitness) valid() bool {
	return sqlNamePattern.MatchString(w.Table) && sqlNamePattern.MatchString(w.KeyColumn) && sqlNamePattern.MatchString(w.Column) &&
		w.BeforeKey != nil && w.AfterKey != nil && *w.BeforeKey != *w.AfterKey && hexDigestPattern.MatchString(w.SHA256)
}

type PITREvidence struct {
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

func (r PITREvidence) matches(expected PITREvidence, valid bool) bool {
	if !valid || r.Format != 1 && r.Format != pitrFullSealFormat {
		return false
	}
	expected.Format = r.Format
	return r == expected
}

func pitrEvidence(operation, fingerprint, seal, sample string, lastCommit, failure, readBack time.Time, maxRPO, maxRTO int64) (PITREvidence, bool) {
	if !identifier(operation) || !hexDigestPattern.MatchString(fingerprint) || !hexDigestPattern.MatchString(seal) ||
		lastCommit.IsZero() || lastCommit.After(failure) || !readBack.After(failure) {
		return PITREvidence{}, false
	}
	rpo := recoveryMillis(failure.Sub(lastCommit))
	rto := recoveryMillis(readBack.Sub(failure))
	return PITREvidence{Format: 1, OperationID: operation, PlanSHA256: fingerprint, SampleSHA256: sample,
		SealSHA256: seal, LastCommitAt: lastCommit.UTC(), ReadBackAt: readBack.UTC(), ObservedRPOMS: rpo,
		ObservedRTOMS: rto, ObjectivesMet: rpo <= maxRPO && rto <= maxRTO}, true
}

func pitrExecutable(ctx context.Context, path string) (string, error) {
	if !validUnitPath(path) {
		return "", errPostgresPITR
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real != path {
		return "", errPostgresPITR
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	name := filepath.Base(path)
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Mode().Perm()&0100 == 0 ||
		info.Size() == 0 || info.Size() > 128<<20 {
		return "", errPostgresPITR
	}
	return hashProjectRuntimeFile(ctx, root, name, info.Size())
}
