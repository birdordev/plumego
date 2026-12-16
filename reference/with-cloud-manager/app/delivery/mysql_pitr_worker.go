package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const mysqlPITRReport = "recovery-report.json"

func ExecuteMySQLPITR(ctx context.Context, path, operation, fingerprint string, approved MySQLPITRApproval,
	execute bool, authorize func(context.Context) error) (_ PITREvidence, _ bool, retErr error) {
	p, err := readMySQLPITRApproval(path)
	if err != nil || !identifier(operation) || !hexDigestPattern.MatchString(fingerprint) {
		return PITREvidence{}, false, errMySQLPITR
	}
	bound, err := p.plan(approved.LastCommitAt)
	console := approved.CatalogGeneration != ""
	if console {
		bound.CatalogGeneration = pitrCatalogGeneration(bound.BindingSHA256)
	}
	if err != nil || bound != approved {
		return PITREvidence{}, false, errMySQLPITR
	}
	if !execute {
		report, err := p.observeMySQLPITR(ctx, operation, fingerprint, approved)
		return report, false, err
	}
	if authorize == nil || console && !p.ConsoleRecovery {
		return PITREvidence{}, false, errMySQLPITR
	}
	if console {
		authorize = guardPITRConsoleWrite(authorize, path, approved.ConsoleTarget(), DescribeMySQLPITRTarget)
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Minute)
	defer cancel()
	if err := p.preflight(ctx); err != nil {
		return PITREvidence{}, false, err
	}
	root, lock, err := lockDeliveryDirectory(ctx, filepath.Dir(p.Restore.Destination), errMySQLPITR)
	if err != nil {
		return PITREvidence{}, false, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), root.Close()) }()
	if _, err := root.Lstat(approved.Target); !errors.Is(err, os.ErrNotExist) {
		return PITREvidence{}, false, errMySQLPITR
	}
	if err := authorize(ctx); err != nil {
		return PITREvidence{}, false, err
	}
	report, err := p.restoreMySQLPITR(ctx, root, operation, fingerprint, approved, authorize)
	return report, true, err
}

func (p MySQLPITRApprovalProfile) restoreMySQLPITR(ctx context.Context, parent *os.Root, operation, fingerprint string,
	approved MySQLPITRApproval, authorize func(context.Context) error) (_ PITREvidence, retErr error) {
	stage, err := os.MkdirTemp(parent.Name(), ".mysql-pitr-")
	if err != nil {
		return PITREvidence{}, err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(stage)) }()
	receipt, err := p.Restore.render(ctx, stage, &approved.LastCommitAt)
	if err != nil {
		return PITREvidence{}, err
	}
	if err := authorize(ctx); err != nil {
		return PITREvidence{}, err
	}
	root, err := os.OpenRoot(stage)
	if err != nil {
		return PITREvidence{}, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	sql, err := openWorkspaceReadOnly(root, "restore.sql")
	if err != nil {
		return PITREvidence{}, err
	}
	hash := sha256.New()
	check := &snapshotWriter{ctx: ctx, dst: hash, limit: p.Restore.MaxBytes}
	readBack, replayErr := p.replayMySQL(ctx, stage, io.TeeReader(io.LimitReader(sql, receipt.Bytes+1), check))
	if err := errors.Join(replayErr, sql.Close()); err != nil {
		return PITREvidence{}, err
	}
	if check.written != receipt.Bytes || hex.EncodeToString(hash.Sum(nil)) != receipt.SHA256 {
		return PITREvidence{}, errMySQLPITR
	}
	if err := root.Remove("restore.sql"); err != nil {
		return PITREvidence{}, err
	}
	config := filepath.Join(stage, "my.cnf")
	if err := mysqlPITRConfig(config, p.Restore.Destination); err != nil {
		return PITREvidence{}, err
	}
	if err := syncDeliveryDirectory(config); err != nil {
		return PITREvidence{}, err
	}
	replay, err := json.Marshal(receipt)
	if err != nil {
		return PITREvidence{}, err
	}
	if err := publishSiteContent(root, "replay-receipt.json", replay); err != nil {
		return PITREvidence{}, err
	}
	sealStage := func(ctx context.Context, root *os.Root) (string, error) {
		return mysqlPITRFullSeal(ctx, root, p.Restore.MaxBytes)
	}
	seal, err := sealStage(ctx, root)
	if err != nil {
		return PITREvidence{}, err
	}
	report, valid := approved.Evidence(operation, fingerprint, seal, readBack)
	if !valid {
		return PITREvidence{}, errMySQLPITR
	}
	report.Format = pitrFullSealFormat
	raw, err := json.Marshal(report)
	if err != nil {
		return PITREvidence{}, err
	}
	if err := publishSiteContent(root, mysqlPITRReport, raw); err != nil {
		return PITREvidence{}, err
	}
	if err := publishPITRStage(ctx, parent, root, approved.Target, mysqlPITRReport, raw, seal, sealStage, authorize); err != nil {
		return PITREvidence{}, err
	}
	return report, nil
}

func (p MySQLPITRApprovalProfile) observeMySQLPITR(ctx context.Context, operation, fingerprint string, approved MySQLPITRApproval) (_ PITREvidence, retErr error) {
	var report PITREvidence
	dir := p.Restore.Destination
	if !canonicalPrivateRecoveryDir(dir) || !canonicalPrivateRecoveryDir(filepath.Join(dir, "data")) ||
		DecodeFile(filepath.Join(dir, mysqlPITRReport), &report) != nil {
		return report, errMySQLPITR
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return report, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	var seal string
	switch report.Format {
	case 1:
		seal, err = mysqlPITRSeal(ctx, root)
	case pitrFullSealFormat:
		seal, err = mysqlPITRFullSeal(ctx, root, p.Restore.MaxBytes)
	default:
		return PITREvidence{}, errMySQLPITR
	}
	if err != nil || !approved.MatchesEvidence(operation, fingerprint, seal, report) || report.ReadBackAt.After(time.Now()) {
		return PITREvidence{}, errors.Join(errMySQLPITR, err)
	}
	return report, nil
}

func mysqlPITRSeal(ctx context.Context, root *os.Root) (string, error) {
	if _, err := root.Lstat("socket/mysql.pid"); !errors.Is(err, os.ErrNotExist) {
		return "", errMySQLPITR
	}
	hash := sha256.New()
	for _, name := range [...]string{"my.cnf", "replay-receipt.json", "data/auto.cnf", "data/mysql.ibd"} {
		info, err := root.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 128<<20 {
			return "", errMySQLPITR
		}
		digest, err := hashProjectRuntimeFile(ctx, root, name, info.Size())
		if err != nil {
			return "", err
		}
		if _, err := fmt.Fprintf(hash, "%s\x00%s\n", name, digest); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
