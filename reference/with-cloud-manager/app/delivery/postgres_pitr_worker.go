package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const postgresPITRApprovalReceipt = "recovery-report.json"

func ExecutePostgresPITR(ctx context.Context, path, operation, fingerprint string, approved PostgresPITRApproval,
	execute bool, authorize func(context.Context) error) (_ PITREvidence, _ bool, retErr error) {
	p, err := readPostgresPITRApproval(path)
	if err != nil || !identifier(operation) || !hexDigestPattern.MatchString(fingerprint) {
		return PITREvidence{}, false, errPostgresPITR
	}
	bound, err := p.plan(approved.WALSHA256)
	console := approved.CatalogGeneration != ""
	if console {
		bound.CatalogGeneration = pitrCatalogGeneration(bound.BindingSHA256)
	}
	if err != nil || bound != approved {
		return PITREvidence{}, false, errPostgresPITR
	}
	if !execute {
		report, err := p.observe(ctx, operation, fingerprint, approved)
		return report, false, err
	}
	if authorize == nil || console && !p.ConsoleRecovery {
		return PITREvidence{}, false, errPostgresPITR
	}
	if console {
		authorize = guardPITRConsoleWrite(authorize, path, approved.ConsoleTarget(), DescribePostgresPITRTarget)
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Minute)
	defer cancel()
	if err := p.preflight(ctx); err != nil {
		return PITREvidence{}, false, err
	}
	parent := filepath.Dir(p.Restore.Destination)
	root, lock, err := lockDeliveryDirectory(ctx, parent, errPostgresPITR)
	if err != nil {
		return PITREvidence{}, false, err
	}
	defer func() { retErr = errors.Join(retErr, lock.Close(), root.Close()) }()
	if _, err := root.Lstat(approved.Target); !errors.Is(err, os.ErrNotExist) {
		return PITREvidence{}, false, errPostgresPITR
	}
	if err := authorize(ctx); err != nil {
		return PITREvidence{}, false, err
	}
	report, err := p.recover(ctx, root, operation, fingerprint, approved, authorize)
	return report, true, err
}

func (p PostgresPITRApprovalProfile) recover(ctx context.Context, root *os.Root, operation, fingerprint string,
	approved PostgresPITRApproval, authorize func(context.Context) error) (_ PITREvidence, retErr error) {
	stage, err := os.MkdirTemp(root.Name(), ".pitr-")
	if err != nil {
		return PITREvidence{}, err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(stage)) }()
	trial := p.Restore
	trial.Destination, trial.WALArchive = stage, filepath.Join(stage, "wal")
	walDigest, err := p.freezeWAL(ctx, trial.WALArchive)
	if err != nil || walDigest != approved.WALSHA256 {
		return PITREvidence{}, errPostgresPITR
	}
	data, socket := filepath.Join(stage, "data"), filepath.Join(stage, "socket")
	for _, dir := range [...]string{data, socket} {
		if err := os.Mkdir(dir, 0700); err != nil {
			return PITREvidence{}, err
		}
	}
	if _, err := copyPostgresBase(ctx, p.Restore.BaseBackup, data, trial.MaxBytes); err != nil {
		return PITREvidence{}, err
	}
	if err := trial.verify(ctx, data); err != nil {
		return PITREvidence{}, err
	}
	if err := trial.isolate(data); err != nil {
		return PITREvidence{}, err
	}
	if err := authorize(ctx); err != nil {
		return PITREvidence{}, err
	}
	lastCommit, readBack, err := p.verifiedReplay(ctx, data, socket)
	if err != nil {
		return PITREvidence{}, err
	}

	final := p.Restore
	final.WALArchive = filepath.Join(final.Destination, "wal")
	if err := final.isolate(data); err != nil {
		return PITREvidence{}, err
	}
	stageRoot, err := os.OpenRoot(stage)
	if err != nil {
		return PITREvidence{}, err
	}
	defer func() { retErr = errors.Join(retErr, stageRoot.Close()) }()
	sealStage := func(ctx context.Context, root *os.Root) (string, error) {
		return postgresPITRFullSeal(ctx, root, p.Restore.MaxBytes)
	}
	seal, err := sealStage(ctx, stageRoot)
	if err != nil {
		return PITREvidence{}, err
	}
	report, valid := approved.Evidence(operation, fingerprint, seal, lastCommit, readBack)
	if !valid {
		return PITREvidence{}, errPostgresPITR
	}
	report.Format = postgresPITRFullSealFormat
	raw, err := json.Marshal(report)
	if err != nil {
		return PITREvidence{}, err
	}
	if err := publishSiteContent(stageRoot, postgresPITRApprovalReceipt, raw); err != nil {
		return PITREvidence{}, err
	}
	if err := syncPostgresStage(ctx, stage); err != nil {
		return PITREvidence{}, err
	}
	if err := publishPITRStage(ctx, root, stageRoot, approved.Target, postgresPITRApprovalReceipt, raw, seal, sealStage, authorize); err != nil {
		return PITREvidence{}, err
	}
	return report, nil
}

func (p PostgresPITRApprovalProfile) observe(ctx context.Context, operation, fingerprint string, approved PostgresPITRApproval) (_ PITREvidence, retErr error) {
	dir := p.Restore.Destination
	var report PITREvidence
	if !canonicalPrivateRecoveryDir(dir) || !canonicalPrivateRecoveryDir(filepath.Join(dir, "data")) ||
		DecodeFile(filepath.Join(dir, postgresPITRApprovalReceipt), &report) != nil {
		return report, errPostgresPITR
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return PITREvidence{}, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	var seal string
	switch report.Format {
	case 1:
		seal, err = postgresPITRSeal(ctx, root)
	case postgresPITRFullSealFormat:
		seal, err = postgresPITRFullSeal(ctx, root, p.Restore.MaxBytes)
	default:
		return PITREvidence{}, errPostgresPITR
	}
	if err != nil || !approved.MatchesEvidence(operation, fingerprint, seal, report) || report.ReadBackAt.After(time.Now()) {
		return PITREvidence{}, errors.Join(errPostgresPITR, err)
	}
	return report, nil
}

func (p PostgresPITRApprovalProfile) verifiedReplay(ctx context.Context, data, socket string) (lastCommit, readBack time.Time, retErr error) {
	if len(filepath.Join(socket, ".s.PGSQL.5432")) > 103 {
		return lastCommit, readBack, errPostgresPITR
	}
	server := exec.CommandContext(ctx, p.Postgres, "-D", data)
	server.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
	server.Cancel = func() error { return server.Process.Signal(os.Interrupt) }
	server.WaitDelay = 10 * time.Second
	if err := server.Start(); err != nil {
		return lastCommit, readBack, errPostgresPITR
	}
	exited := make(chan error, 1)
	go func() { exited <- server.Wait() }()
	defer func() {
		err := server.Process.Signal(os.Interrupt)
		wait := time.NewTimer(10 * time.Second)
		defer wait.Stop()
		select {
		case status := <-exited:
			if status != nil || err != nil && !errors.Is(err, os.ErrProcessDone) {
				retErr = errors.Join(retErr, errPostgresPITR)
			}
		case <-wait.C:
			killErr := server.Process.Kill()
			exitErr := <-exited
			retErr = errors.Join(retErr, errPostgresPITR, killErr, exitErr)
		}
	}()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		lastCommit, retErr = p.readPITRWitness(ctx, socket)
		if retErr != nil || !lastCommit.IsZero() {
			return lastCommit, time.Now().UTC(), retErr
		}
		select {
		case status := <-exited:
			exited <- status
			return lastCommit, readBack, errPostgresPITR
		case <-ctx.Done():
			return lastCommit, readBack, ctx.Err()
		case <-tick.C:
		}
	}
}

func (p PostgresPITRApprovalProfile) readPITRWitness(ctx context.Context, socket string) (time.Time, error) {
	call, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	pause, err := p.queryPITR(call, socket, "SELECT pg_catalog.pg_is_in_recovery() AND pg_catalog.pg_get_wal_replay_pause_state()='paused';")
	if err != nil {
		var status *exec.ExitError
		if (errors.As(err, &status) && status.ExitCode() == 2) || call.Err() != nil {
			return time.Time{}, nil
		}
		return time.Time{}, errPostgresPITR
	}
	if pause != "t" {
		return time.Time{}, nil
	}
	w := p.Witness
	query := fmt.Sprintf(`SELECT CASE WHEN NOT pg_catalog.pg_is_in_recovery()
 OR pg_catalog.pg_get_wal_replay_pause_state() <> 'paused' THEN 'invalid'
 WHEN (SELECT count(*) FROM "public"."%[1]s" WHERE "%[2]s"=%[3]d) <> 1
 OR EXISTS (SELECT 1 FROM "public"."%[1]s" WHERE "%[2]s"=%[4]d)
 OR (SELECT pg_catalog.encode(pg_catalog.sha256(pg_catalog.convert_to("%[5]s"::text,'UTF8')), 'hex')
 FROM "public"."%[1]s" WHERE "%[2]s"=%[3]d LIMIT 1) IS DISTINCT FROM '%[6]s' THEN 'invalid'
 ELSE pg_catalog.to_char(pg_catalog.pg_last_xact_replay_timestamp() AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS.US"Z"') END;`,
		w.Table, w.KeyColumn, *w.BeforeKey, *w.AfterKey, w.Column, w.SHA256)
	result, err := p.queryPITR(call, socket, query)
	if err != nil {
		return time.Time{}, errPostgresPITR
	}
	commit, err := time.Parse(time.RFC3339Nano, result)
	if err != nil || commit.After(p.Restore.RecoverUntil) {
		return time.Time{}, errPostgresPITR
	}
	return commit, nil
}

func (p PostgresPITRApprovalProfile) queryPITR(ctx context.Context, socket, query string) (string, error) {
	cmd := exec.CommandContext(ctx, p.PSQL, "--no-psqlrc", "--no-password", "--quiet", "--tuples-only", "--no-align", "--set=ON_ERROR_STOP=1",
		"--host", socket, "--username", p.Role, "--dbname", p.Database, "--command", query)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "PGCONNECT_TIMEOUT=3", "PGOPTIONS=-c search_path=pg_catalog"}
	value, err := cmd.Output()
	return strings.TrimSpace(string(value)), err
}
