package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

type MySQLPITRApprovalProfile struct {
	Restore           MySQLPITRProfile `json:"restore"`
	Name              string           `json:"name"`
	Database          string           `json:"database"`
	MySQLD            string           `json:"mysqld"`
	MySQLDSHA256      string           `json:"mysqld_sha256"`
	MySQL             string           `json:"mysql"`
	MySQLSHA256       string           `json:"mysql_sha256"`
	MySQLBinlogSHA256 string           `json:"mysqlbinlog_sha256"`
	Witness           PITRWitness      `json:"witness"`
	FailureAt         time.Time        `json:"failure_at"`
	MaxRPOMS          *int64           `json:"max_rpo_ms"`
	MaxRTOMS          int64            `json:"max_rto_ms"`
	ConsoleRecovery   bool             `json:"console_recovery,omitempty"`
}

type MySQLPITRApproval struct {
	Name              string    `json:"name"`
	Database          string    `json:"database"`
	Target            string    `json:"target"`
	BindingSHA256     string    `json:"binding_sha256"`
	DumpSHA256        string    `json:"dump_sha256"`
	LogsSHA256        string    `json:"logs_sha256"`
	StopLog           string    `json:"stop_log"`
	StopPosition      int64     `json:"stop_position"`
	SampleSHA256      string    `json:"sample_sha256"`
	LastCommitAt      time.Time `json:"last_commit_at"`
	FailureAt         time.Time `json:"failure_at"`
	MaxRPOMS          int64     `json:"max_rpo_ms"`
	MaxRTOMS          int64     `json:"max_rto_ms"`
	CatalogGeneration string    `json:"catalog_generation,omitempty"`
}

func (p MySQLPITRApproval) Valid() bool {
	return namePattern.MatchString(p.Name) && validMySQLPITRDatabase(p.Database) && namePattern.MatchString(p.Target) &&
		hexDigestPattern.MatchString(p.BindingSHA256) && hexDigestPattern.MatchString(p.DumpSHA256) &&
		hexDigestPattern.MatchString(p.LogsSHA256) && hexDigestPattern.MatchString(p.SampleSHA256) &&
		mysqlPITRLogName.MatchString(p.StopLog) && p.StopPosition >= 4+mysqlBinlogHeaderBytes+8 && p.StopPosition <= 1<<32-1 &&
		!p.LastCommitAt.IsZero() && !p.FailureAt.Before(p.LastCommitAt) && p.LastCommitAt.Nanosecond() == 0 &&
		p.LastCommitAt.Location() == time.UTC && p.FailureAt.Location() == time.UTC && p.MaxRPOMS >= 0 && p.MaxRTOMS > 0 &&
		validPITRCatalogGeneration(p.BindingSHA256, p.CatalogGeneration)
}

func (p MySQLPITRApproval) Evidence(operation, fingerprint, seal string, readBack time.Time) (PITREvidence, bool) {
	return pitrEvidence(operation, fingerprint, seal, p.SampleSHA256, p.LastCommitAt, p.FailureAt, readBack, p.MaxRPOMS, p.MaxRTOMS)
}

// MatchesEvidence 核验 MySQL 恢复回执的版本及审批绑定。
func (p MySQLPITRApproval) MatchesEvidence(operation, fingerprint, seal string, report PITREvidence) bool {
	return report.matches(p.Evidence(operation, fingerprint, seal, report.ReadBackAt))
}

func readMySQLPITRApproval(path string) (MySQLPITRApprovalProfile, error) {
	var p MySQLPITRApprovalProfile
	if err := DecodeFile(path, &p); err != nil {
		return p, err
	}
	w := p.Witness
	if p.MaxRPOMS == nil || *p.MaxRPOMS < 0 || p.MaxRTOMS <= 0 || p.FailureAt.IsZero() || p.FailureAt.After(time.Now()) ||
		len(p.Restore.Logs) == 0 || !namePattern.MatchString(p.Name) || !validMySQLPITRDatabase(p.Database) ||
		!namePattern.MatchString(filepath.Base(p.Restore.Destination)) ||
		!w.valid() {
		return p, errMySQLPITR
	}
	p.FailureAt = p.FailureAt.UTC()
	return p, nil
}

func validMySQLPITRDatabase(name string) bool {
	if !sqlNamePattern.MatchString(name) {
		return false
	}
	switch name {
	case "mysql", "sys", "information_schema", "performance_schema":
		return false
	default:
		return true
	}
}

func (p MySQLPITRApprovalProfile) binding() (string, error) {
	p.ConsoleRecovery = false
	return pitrProfileBinding(p)
}

func (p MySQLPITRApprovalProfile) plan(lastCommit time.Time) (MySQLPITRApproval, error) {
	binding, err := p.binding()
	if err != nil {
		return MySQLPITRApproval{}, err
	}
	logs, err := json.Marshal(p.Restore.Logs)
	if err != nil {
		return MySQLPITRApproval{}, err
	}
	plan := MySQLPITRApproval{Name: p.Name, Database: p.Database, Target: filepath.Base(p.Restore.Destination),
		BindingSHA256: binding, DumpSHA256: p.Restore.DumpSHA256, LogsSHA256: sum(logs), SampleSHA256: p.Witness.SHA256,
		StopLog: p.Restore.Logs[len(p.Restore.Logs)-1].Name, StopPosition: p.Restore.StopPosition, LastCommitAt: lastCommit.UTC(),
		FailureAt: p.FailureAt, MaxRPOMS: *p.MaxRPOMS, MaxRTOMS: p.MaxRTOMS}
	if !plan.Valid() {
		return MySQLPITRApproval{}, errMySQLPITR
	}
	return plan, nil
}

func (p MySQLPITRApprovalProfile) preflight(ctx context.Context) error {
	if os.Geteuid() <= 0 || !p.Restore.valid() || !p.Restore.validManagedArchive() {
		return errMySQLPITR
	}
	if _, err := os.Lstat(p.Restore.Destination); !errors.Is(err, os.ErrNotExist) {
		return errMySQLPITR
	}
	for _, program := range [...]struct{ path, expected string }{{p.MySQLD, p.MySQLDSHA256},
		{p.MySQL, p.MySQLSHA256}, {p.Restore.MySQLBinlog, p.MySQLBinlogSHA256}} {
		actual, err := pitrExecutable(ctx, program.path)
		if err != nil || actual != program.expected {
			return errMySQLPITR
		}
	}
	return nil
}

func PlanMySQLPITR(ctx context.Context, path string) (MySQLPITRApproval, error) {
	return planMySQLPITR(ctx, path, false)
}

func PlanConsoleMySQLPITR(ctx context.Context, path string) (MySQLPITRApproval, error) {
	return planMySQLPITR(ctx, path, true)
}

func planMySQLPITR(ctx context.Context, path string, console bool) (MySQLPITRApproval, error) {
	p, err := readMySQLPITRApproval(path)
	if err != nil {
		return MySQLPITRApproval{}, err
	}
	if console && !p.ConsoleRecovery {
		return MySQLPITRApproval{}, errMySQLPITR
	}
	if err := p.preflight(ctx); err != nil {
		return MySQLPITRApproval{}, err
	}
	cutoff, err := p.Restore.planCutoff(ctx)
	if err != nil {
		return MySQLPITRApproval{}, err
	}
	plan, err := p.plan(cutoff)
	if err == nil && console {
		plan.CatalogGeneration = pitrCatalogGeneration(plan.BindingSHA256)
	}
	return plan, err
}
