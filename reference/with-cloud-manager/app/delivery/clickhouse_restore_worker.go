package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type ClickHouseRestoreEvidence struct {
	Format         int       `json:"format_version"`
	OperationID    string    `json:"operation_id"`
	PlanSHA256     string    `json:"plan_sha256"`
	ManifestSHA256 string    `json:"manifest_sha256"`
	VerifiedShards int       `json:"verified_shards"`
	ReadBackAt     time.Time `json:"read_back_at"`
	ObservedRPOMS  int64     `json:"observed_rpo_ms"`
	ObservedRTOMS  int64     `json:"observed_rto_ms"`
	ObjectivesMet  bool      `json:"objectives_met"`
}

type ClickHouseRestoreFailure struct {
	Phase string
	Err   error
}

var ErrClickHouseRestoreProfileMismatch = errors.New("ClickHouse restore profile does not match approval")

func (e *ClickHouseRestoreFailure) Error() string { return e.Phase + ": " + e.Err.Error() }
func (e *ClickHouseRestoreFailure) Unwrap() error { return e.Err }

func clickHouseRestoreFailure(phase string, err error) error {
	if err == nil {
		return nil
	}
	return &ClickHouseRestoreFailure{Phase: phase, Err: err}
}

func (p ClickHouseRestoreApproval) Evidence(operation, fingerprint string, readBack time.Time) (ClickHouseRestoreEvidence, bool) {
	if !identifier(operation) || !hexDigestPattern.MatchString(fingerprint) || !readBack.After(p.FailureAt) {
		return ClickHouseRestoreEvidence{}, false
	}
	rpo, rto := recoveryMillis(p.FailureAt.Sub(p.WindowStart)), recoveryMillis(readBack.Sub(p.FailureAt))
	return ClickHouseRestoreEvidence{Format: 1, OperationID: operation, PlanSHA256: fingerprint, ManifestSHA256: p.ManifestSHA256,
		VerifiedShards: len(p.Shards), ReadBackAt: readBack.UTC(), ObservedRPOMS: rpo, ObservedRTOMS: rto,
		ObjectivesMet: rpo <= p.MaxRPOMS && rto <= p.MaxRTOMS}, true
}

func PrepareClickHouseRestore(ctx context.Context, file string) (_ ClickHouseRestoreApproval, retErr error) {
	p, err := loadClickHouseRestore(file)
	if err != nil {
		return ClickHouseRestoreApproval{}, err
	}
	plan, targets, err := p.resolve(ctx)
	if err != nil {
		return plan, err
	}
	if !plan.Valid() {
		return plan, errClickHouseRestore
	}
	root, err := os.OpenRoot(p.ReportDirectory)
	if err != nil {
		return plan, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	remaining := false
	for _, t := range targets {
		id := clickHouseRestoreID(plan.BindingSHA256, t.shard.Number)
		status, err := t.status(ctx, id)
		if err != nil {
			return plan, err
		}
		switch status {
		case "RESTORED":
			if err := clickHouseRestoreIntent(root, id, plan.BindingSHA256); err != nil {
				return plan, err
			}
			if err := t.verifyWitnesses(ctx); err != nil {
				return plan, err
			}
		case "RESTORING":
			if err := clickHouseRestoreIntent(root, id, plan.BindingSHA256); err != nil {
				return plan, err
			}
			remaining = true
		case "":
			if err := clickHouseRestoreUnclaimed(ctx, root, t, id); err != nil {
				return plan, err
			}
			remaining = true
		default:
			return plan, errClickHouseRestore
		}
	}
	if !remaining {
		return plan, errClickHouseRestore
	}
	return plan, nil
}

func ExecuteClickHouseRestore(ctx context.Context, file, operation, fingerprint string, approved ClickHouseRestoreApproval,
	execute bool, authorize func(context.Context) error) (_ ClickHouseRestoreEvidence, _ bool, retErr error) {
	p, err := loadClickHouseRestore(file)
	if err != nil {
		return ClickHouseRestoreEvidence{}, false, clickHouseRestoreFailure("profile", err)
	}
	if p.Name != approved.Name || p.destinationObject().object() != approved.Destination {
		return ClickHouseRestoreEvidence{}, false, ErrClickHouseRestoreProfileMismatch
	}
	if !identifier(operation) || !hexDigestPattern.MatchString(fingerprint) || !approved.Valid() || execute && authorize == nil {
		return ClickHouseRestoreEvidence{}, false, clickHouseRestoreFailure("plan", errClickHouseRestore)
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Minute)
	defer cancel()
	var root *os.Root
	if execute {
		var lock *os.File
		root, lock, err = lockDeliveryDirectory(ctx, p.ReportDirectory, errClickHouseRestore)
		if err == nil {
			defer func() { retErr = errors.Join(retErr, clickHouseRestoreFailure("journal_close", lock.Close())) }()
		}
	} else {
		root, err = os.OpenRoot(p.ReportDirectory)
	}
	if err != nil {
		return ClickHouseRestoreEvidence{}, false, clickHouseRestoreFailure("journal_open", err)
	}
	defer func() { retErr = errors.Join(retErr, clickHouseRestoreFailure("journal_close", root.Close())) }()
	actual, targets, err := p.resolve(ctx)
	if err != nil {
		return ClickHouseRestoreEvidence{}, false, clickHouseRestoreFailure("preflight", err)
	}
	if !sameClickHouseRestorePlan(actual, approved) {
		return ClickHouseRestoreEvidence{}, false, clickHouseRestoreFailure("plan", errClickHouseRestore)
	}
	var dispatched bool
	if execute {
		dispatched, err = p.runClickHouseRestore(ctx, root, targets, approved, authorize)
		if err != nil {
			return ClickHouseRestoreEvidence{}, dispatched, err
		}
	}
	for _, t := range targets {
		id := clickHouseRestoreID(approved.BindingSHA256, t.shard.Number)
		status, err := t.status(ctx, id)
		if err != nil {
			return ClickHouseRestoreEvidence{}, dispatched, clickHouseRestoreFailure("readback", err)
		}
		if status != "RESTORED" {
			return ClickHouseRestoreEvidence{}, dispatched, clickHouseRestoreFailure("readback", errClickHouseRestore)
		}
		if err := clickHouseRestoreIntent(root, id, approved.BindingSHA256); err != nil {
			return ClickHouseRestoreEvidence{}, dispatched, clickHouseRestoreFailure("native_intent", err)
		}
		if err := t.verifyWitnesses(ctx); err != nil {
			return ClickHouseRestoreEvidence{}, dispatched, clickHouseRestoreFailure("readback", err)
		}
	}
	if execute {
		if err := authorize(ctx); err != nil {
			return ClickHouseRestoreEvidence{}, dispatched, clickHouseRestoreFailure("authorization", err)
		}
	}
	report, err := recordClickHouseRestore(root, operation, fingerprint, approved)
	return report, dispatched, clickHouseRestoreFailure("receipt", err)
}

func sameClickHouseRestorePlan(left, right ClickHouseRestoreApproval) bool {
	a, err := json.Marshal(left)
	if err != nil {
		return false
	}
	b, err := json.Marshal(right)
	return err == nil && bytes.Equal(a, b)
}

func clickHouseRestoreIntent(root *os.Root, id, binding string) error {
	body, err := readSiteDestination(root, "restore-"+id+".intent")
	if err != nil {
		return err
	}
	if string(body) != binding {
		return errClickHouseRestore
	}
	return nil
}

func clickHouseRestoreUnclaimed(ctx context.Context, root *os.Root, target clickHouseRestoreTarget, id string) error {
	_, err := root.Lstat("restore-" + id + ".intent")
	if !errors.Is(err, os.ErrNotExist) {
		return errors.Join(errClickHouseRestore, err)
	}
	return target.checkEmpty(ctx)
}

func (p ClickHouseRestoreProfile) runClickHouseRestore(ctx context.Context, root *os.Root, targets []clickHouseRestoreTarget,
	plan ClickHouseRestoreApproval, authorize func(context.Context) error) (_ bool, retErr error) {
	local, err := os.MkdirTemp(root.Name(), ".ch-restore-")
	if err != nil {
		return false, clickHouseRestoreFailure("staging", err)
	}
	defer func() { retErr = errors.Join(retErr, clickHouseRestoreFailure("staging_cleanup", os.RemoveAll(local))) }()
	pending := make([]clickHouseRestoreStage, len(targets))
	inFlight := false
	for i, t := range targets {
		id := clickHouseRestoreID(plan.BindingSHA256, t.shard.Number)
		status, err := t.status(ctx, id)
		if err != nil {
			return inFlight, clickHouseRestoreFailure("native_status", err)
		}
		switch status {
		case "RESTORED", "RESTORING":
			if err := clickHouseRestoreIntent(root, id, plan.BindingSHA256); err != nil {
				return inFlight, clickHouseRestoreFailure("native_intent", err)
			}
			if err := t.awaitRestore(ctx, id); err != nil {
				return true, clickHouseRestoreFailure("native_status", err)
			}
			inFlight = true
		case "":
			if err := clickHouseRestoreUnclaimed(ctx, root, t, id); err != nil {
				return inFlight, clickHouseRestoreFailure("destination", err)
			}
			pending[i], err = p.stageShard(ctx, t, filepath.Join(local, fmt.Sprintf("shard-%02d", t.shard.Number)), id)
			if err != nil {
				return inFlight, clickHouseRestoreFailure("artifact", err)
			}
		default:
			return inFlight, clickHouseRestoreFailure("native_status", errClickHouseRestore)
		}
	}
	dispatched := inFlight
	for i, staged := range pending {
		if staged.root == "" {
			continue
		}
		t := targets[i]
		id := clickHouseRestoreID(plan.BindingSHA256, t.shard.Number)
		sent, err := p.dispatchClickHouseRestore(ctx, root, t, staged, id, plan.BindingSHA256, authorize)
		dispatched = dispatched || sent
		if err != nil {
			return dispatched, err
		}
	}
	return dispatched, nil
}

func (p ClickHouseRestoreProfile) dispatchClickHouseRestore(ctx context.Context, root *os.Root, t clickHouseRestoreTarget,
	staged clickHouseRestoreStage, id, binding string, authorize func(context.Context) error) (sent bool, retErr error) {
	if err := t.current(ctx); err != nil {
		return false, clickHouseRestoreFailure("destination", err)
	}
	if err := clickHouseRestoreUnclaimed(ctx, root, t, id); err != nil {
		return false, clickHouseRestoreFailure("destination", err)
	}
	if err := authorize(ctx); err != nil {
		return false, clickHouseRestoreFailure("authorization", err)
	}
	files, err := staged.upload(ctx, t)
	clean := files != nil
	defer func() {
		if clean {
			call, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			client := ClickHouseChainProfile{ClickHouseSnapshotProfile: t.client}
			retErr = errors.Join(retErr, clickHouseRestoreFailure("native_cleanup", client.cleanupNativeChain(call, t.started, staged.root, files)))
		}
	}()
	if err != nil {
		return false, clickHouseRestoreFailure("upload", err)
	}
	if err := t.current(ctx); err != nil {
		return false, clickHouseRestoreFailure("destination", err)
	}
	if err := clickHouseRestoreUnclaimed(ctx, root, t, id); err != nil {
		return false, clickHouseRestoreFailure("destination", err)
	}
	if err := authorize(ctx); err != nil {
		return false, clickHouseRestoreFailure("authorization", err)
	}
	if err := publishSiteContent(root, "restore-"+id+".intent", []byte(binding)); err != nil {
		return false, clickHouseRestoreFailure("native_intent", err)
	}
	clean = false
	archive := filepath.Join(staged.root, clickHouseChainZIP(staged.parts[len(staged.parts)-1].ID))
	query := fmt.Sprintf("RESTORE %s AS %s FROM File('%s') SETTINGS id='%s' ASYNC",
		p.sourceObject().statementObject(), p.destinationObject().restoreAlias(), archive, id)
	// 即使发送响应丢失，仍以同一个原生任务 ID 核对执行结果。
	_, requestErr := t.query(ctx, query)
	if requestErr != nil {
		// 即使验证稍后失败，也要记录原生请求没有收到确认。
		if err := publishSiteContent(root, "restore-"+id+".unacknowledged", []byte("native response unavailable")); err != nil {
			return true, clickHouseRestoreFailure("native_reconciliation", errors.Join(requestErr, err))
		}
	}
	if err := t.awaitRestore(ctx, id); err != nil {
		return true, clickHouseRestoreFailure("native_restore", errors.Join(requestErr, err))
	}
	clean = true
	if requestErr != nil {
		if err := publishSiteContent(root, "restore-"+id+".reconciled", []byte("native restore task confirmed complete")); err != nil {
			return true, clickHouseRestoreFailure("native_reconciliation", errors.Join(requestErr, err))
		}
	}
	return true, nil
}

func (p ClickHouseSnapshotProfile) restoreAlias() string {
	if p.Table == "" {
		return "`" + p.Database + "`"
	}
	return "`" + p.Database + "`.`" + p.Table + "`"
}

func recordClickHouseRestore(root *os.Root, operation, fingerprint string, plan ClickHouseRestoreApproval) (ClickHouseRestoreEvidence, error) {
	name := operation + "-" + fingerprint[:12] + ".json"
	report, ok := plan.Evidence(operation, fingerprint, time.Now().UTC())
	if !ok {
		return report, errClickHouseRestore
	}
	raw, err := json.Marshal(report)
	if err != nil {
		return report, err
	}
	err = publishSiteContent(root, name, raw)
	if _, linkErr := err.(*os.LinkError); !linkErr || !errors.Is(err, os.ErrExist) {
		return report, err
	}
	body, err := readSiteDestination(root, name)
	if err != nil {
		return report, err
	}
	if len(body) > 4096 {
		return report, errClickHouseRestore
	}
	if err := decodeSiteJSON(body, &report); err != nil {
		return report, err
	}
	expected, valid := plan.Evidence(operation, fingerprint, report.ReadBackAt)
	if !valid || expected != report || report.ReadBackAt.After(time.Now()) {
		return report, errClickHouseRestore
	}
	return report, nil
}
