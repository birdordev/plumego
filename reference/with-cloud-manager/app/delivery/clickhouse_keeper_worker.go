package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"
)

type KeeperEvidence struct {
	Format        int       `json:"format_version"`
	OperationID   string    `json:"operation_id"`
	PlanSHA256    string    `json:"plan_sha256"`
	TopologySHA   string    `json:"topology_sha256"`
	Healthy       int       `json:"healthy_replicas"`
	ReadBackAt    time.Time `json:"read_back_at"`
	ObservedRPOMS int64     `json:"observed_rpo_ms"`
	ObservedRTOMS int64     `json:"observed_rto_ms"`
	ObjectivesMet bool      `json:"objectives_met"`
}

func (p KeeperApproval) Evidence(operation, fingerprint string, readBack time.Time) (KeeperEvidence, bool) {
	if !identifier(operation) || !hexDigestPattern.MatchString(fingerprint) || !readBack.After(p.FailureAt) {
		return KeeperEvidence{}, false
	}
	count := 0
	for _, shard := range p.Shards {
		count += len(shard.Replicas)
	}
	rpo, rto := recoveryMillis(p.FailureAt.Sub(p.RecoveryPointAt)), recoveryMillis(readBack.Sub(p.FailureAt))
	return KeeperEvidence{Format: 1, OperationID: operation, PlanSHA256: fingerprint, TopologySHA: p.TopologySHA256,
		Healthy: count, ReadBackAt: readBack.UTC(), ObservedRPOMS: rpo, ObservedRTOMS: rto,
		ObjectivesMet: rpo <= p.MaxRPOMS && rto <= p.MaxRTOMS}, true
}

var ErrKeeperApprovalProfileMismatch = errors.New("recovery profile does not match Keeper approval")

func ExecuteKeeperApproval(ctx context.Context, file, operation, fingerprint string, approved KeeperApproval,
	execute bool, authorize func(context.Context) error) (_ KeeperEvidence, _ bool, retErr error) {
	p, err := loadKeeperApproval(file)
	if err != nil {
		return KeeperEvidence{}, false, restorePhase("profile", err)
	}
	if p.Topology.Name != approved.Name || p.Topology.Database != approved.Database || p.Topology.Table != approved.Table {
		return KeeperEvidence{}, false, ErrKeeperApprovalProfileMismatch
	}
	if !identifier(operation) || !hexDigestPattern.MatchString(fingerprint) || !approved.Valid() || execute && authorize == nil {
		return KeeperEvidence{}, false, restorePhase("plan", errClickHouseKeeper)
	}
	if approved.CatalogGeneration != "" {
		target, err := p.consoleTarget()
		if err != nil || target != approved.ConsoleTarget() || execute && !p.ConsoleRecovery {
			return KeeperEvidence{}, false, restorePhase("profile", errors.Join(errClickHouseConsole, err))
		}
		if execute {
			authorize = guardClickHouseConsoleWrite(authorize, file, target, DescribeClickHouseKeeper)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	if execute {
		root, lock, err := lockDeliveryDirectory(ctx, p.ReportDirectory, errClickHouseKeeper)
		if err != nil {
			return KeeperEvidence{}, false, restorePhase("journal_open", err)
		}
		defer func() {
			retErr = errors.Join(retErr, restorePhase("journal_close", errors.Join(lock.Close(), root.Close())))
		}()
	}
	targets, states, ready, err := p.observeKeeperTopology(ctx)
	if err != nil {
		return KeeperEvidence{}, false, restorePhase("preflight", err)
	}
	if err := p.checkKeeperApproval(targets, states, approved); err != nil {
		return KeeperEvidence{}, false, restorePhase("plan", err)
	}
	if !execute {
		if !ready {
			return KeeperEvidence{}, false, restorePhase("readback", errClickHouseKeeper)
		}
		report, err := p.recordKeeperEvidence(operation, fingerprint, approved)
		return report, false, restorePhase("receipt", err)
	}
	if ready {
		return KeeperEvidence{}, false, errClickHouseKeeper
	}
	dispatch, err := p.restoreKeeperReplicas(ctx, targets, states, authorize)
	dispatched := dispatch.sent
	defer func() { retErr = errors.Join(retErr, dispatch.recovered) }()
	if err != nil || !dispatched {
		if err == nil {
			err = errClickHouseKeeper
		}
		return KeeperEvidence{}, dispatched, err
	}
	if err := p.waitKeeperReady(ctx, targets); err != nil {
		return KeeperEvidence{}, dispatched, restorePhase("readback", err)
	}
	finalTargets, finalStates, ready, err := p.observeKeeperTopology(ctx)
	if err != nil || !ready {
		return KeeperEvidence{}, dispatched, restorePhase("readback", errors.Join(errClickHouseKeeper, err))
	}
	if err := p.checkKeeperApproval(finalTargets, finalStates, approved); err != nil {
		return KeeperEvidence{}, dispatched, restorePhase("readback", err)
	}
	if approved.CatalogGeneration != "" {
		if err := authorize(ctx); err != nil {
			return KeeperEvidence{}, dispatched, restorePhase("authorization", err)
		}
	}
	report, err := p.recordKeeperEvidence(operation, fingerprint, approved)
	return report, dispatched, restorePhase("receipt", err)
}

func (p KeeperApprovalProfile) checkKeeperApproval(targets []keeperRecoveryTarget, states []ClickHouseKeeperState, expected KeeperApproval) error {
	actual, err := p.bindKeeperTopology(targets, states)
	if err != nil {
		return err
	}
	actual.CatalogGeneration = expected.CatalogGeneration
	left, err := json.Marshal(actual)
	if err != nil {
		return err
	}
	right, err := json.Marshal(expected)
	if err != nil {
		return err
	}
	if !bytes.Equal(left, right) {
		return errClickHouseKeeper
	}
	return nil
}

type keeperDispatch struct {
	sent      bool
	recovered error
}

func (p KeeperApprovalProfile) restoreKeeperReplicas(ctx context.Context, targets []keeperRecoveryTarget, states []ClickHouseKeeperState,
	authorize func(context.Context) error) (keeperDispatch, error) {
	var dispatched keeperDispatch
	for i, target := range targets {
		current, err := p.checkKeeperReplicaBaseline(ctx, target, states[i])
		if err != nil {
			return dispatched, err
		}
		if !current.ReadOnly {
			continue
		}
		if p.RestartReadOnlyReplicas {
			sent, err := p.restartKeeperReplica(ctx, target, current, authorize)
			dispatched.sent = dispatched.sent || sent
			if err != nil {
				return dispatched, err
			}
		}
		if err := authorize(ctx); err != nil {
			return dispatched, restorePhase("authorization", err)
		}
		latest, err := p.checkKeeperReplicaBaseline(ctx, target, states[i])
		if err != nil {
			return dispatched, restorePhase("native_restore_baseline", err)
		}
		if !latest.ReadOnly {
			continue
		}
		dispatched.sent = true
		if err := target.client.client(ctx, "SYSTEM RESTORE REPLICA "+target.tableReference()).Run(); err != nil {
			// 响应丢失时只通过 Keeper 和 ClickHouse 的当前状态判断，避免重复发送。
			confirmed, observeErr := target.currentMetadata(ctx)
			if observeErr != nil || confirmed.ReadOnly {
				return dispatched, restorePhase("native_restore", errors.Join(errClickHouseKeeper, err, observeErr))
			}
			if endpointErr := p.verifyKeeperEndpoint(ctx, target); endpointErr != nil {
				return dispatched, restorePhase("native_restore", errors.Join(err, endpointErr))
			}
			dispatched.recovered = errors.Join(dispatched.recovered, restorePhase("native_dispatch_reconciled", err))
		}
	}
	return dispatched, nil
}

func (p KeeperApprovalProfile) checkKeeperReplicaBaseline(ctx context.Context, target keeperRecoveryTarget,
	baseline ClickHouseKeeperState,
) (ClickHouseKeeperState, error) {
	current, err := target.currentState(ctx)
	if err != nil || current.Rows != baseline.Rows || current.Checksum != baseline.Checksum {
		return current, errors.Join(errClickHouseKeeper, err)
	}
	if err := p.verifyKeeperEndpoint(ctx, target); err != nil {
		return current, err
	}
	started, err := target.client.incarnation(ctx)
	if err != nil || started != target.started {
		return current, errors.Join(errClickHouseKeeper, err)
	}
	return current, ctx.Err()
}

func (p KeeperApprovalProfile) restartKeeperReplica(ctx context.Context, target keeperRecoveryTarget,
	baseline ClickHouseKeeperState, authorize func(context.Context) error) (bool, error) {
	if err := authorize(ctx); err != nil {
		return false, restorePhase("authorization", err)
	}
	latest, err := p.checkKeeperReplicaBaseline(ctx, target, baseline)
	if err != nil || !latest.ReadOnly {
		return false, restorePhase("replica_restart_baseline", errors.Join(errClickHouseKeeper, err))
	}
	if err := target.requireMissingReplicaNode(ctx); err != nil {
		return false, restorePhase("replica_restart", err)
	}
	if err := target.client.client(ctx, "SYSTEM RESTART REPLICA "+target.tableReference()).Run(); err != nil {
		return true, restorePhase("replica_restart", err)
	}
	current, err := p.checkKeeperReplicaBaseline(ctx, target, baseline)
	if err != nil || !current.ReadOnly {
		return true, restorePhase("replica_restart_readback", errors.Join(errClickHouseKeeper, err))
	}
	if err := target.requireMissingReplicaNode(ctx); err != nil {
		return true, restorePhase("replica_restart_readback", err)
	}
	return true, nil
}

func (t keeperRecoveryTarget) requireMissingReplicaNode(ctx context.Context) error {
	query := fmt.Sprintf("SELECT count() FROM system.zookeeper WHERE path='%s/replicas' AND name='%s'", t.Path, t.Replica)
	if t.Keeper != "default" {
		query += fmt.Sprintf(" AND zookeeperName='%s'", t.Keeper)
	}
	count, err := t.query(ctx, query)
	if err != nil {
		return err
	}
	if count != "0" {
		return errors.New("replica metadata is present in Keeper")
	}
	return nil
}

func (p KeeperApprovalProfile) waitKeeperReady(ctx context.Context, targets []keeperRecoveryTarget) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		ready := true
		for _, target := range targets {
			if err := p.verifyKeeperEndpoint(ctx, target); err != nil {
				return err
			}
			s, err := target.currentMetadata(ctx)
			if err != nil {
				return err
			}
			ready = ready && !s.ReadOnly && s.Pending == 0 && s.Total == len(target.members) && s.Active == s.Total
		}
		if ready {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (p KeeperApprovalProfile) recordKeeperEvidence(operation, fingerprint string, approved KeeperApproval) (_ KeeperEvidence, retErr error) {
	root, err := os.OpenRoot(p.ReportDirectory)
	if err != nil {
		return KeeperEvidence{}, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	name := operation + "-" + fingerprint[:12] + ".json"
	report, ok := approved.Evidence(operation, fingerprint, time.Now().UTC())
	if !ok {
		return KeeperEvidence{}, errClickHouseKeeper
	}
	raw, err := json.Marshal(report)
	if err != nil {
		return KeeperEvidence{}, err
	}
	if err := publishSiteContent(root, name, raw); err == nil {
		return report, nil
	} else if !errors.Is(err, os.ErrExist) {
		return KeeperEvidence{}, err
	}
	body, err := readSiteDestination(root, name)
	if err != nil || len(body) > 4096 {
		return KeeperEvidence{}, errors.Join(errClickHouseKeeper, err)
	}
	if err := decodeSiteJSON(body, &report); err != nil {
		return KeeperEvidence{}, errors.Join(errClickHouseKeeper, err)
	}
	expected, valid := approved.Evidence(operation, fingerprint, report.ReadBackAt)
	if !valid || report != expected || report.ReadBackAt.After(time.Now()) {
		return KeeperEvidence{}, errClickHouseKeeper
	}
	return report, nil
}
