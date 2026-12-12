package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

func ExecuteKeeperApproval(ctx context.Context, file, operation, fingerprint string, approved KeeperApproval,
	execute bool, authorize func(context.Context) error) (KeeperEvidence, bool, error) {
	p, err := loadKeeperApproval(file)
	if err != nil || !identifier(operation) || !hexDigestPattern.MatchString(fingerprint) || !approved.Valid() {
		return KeeperEvidence{}, false, errClickHouseKeeper
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	if execute {
		if authorize == nil {
			return KeeperEvidence{}, false, errClickHouseKeeper
		}
		root, lock, err := lockDeliveryDirectory(ctx, p.ReportDirectory, errClickHouseKeeper)
		if err != nil {
			return KeeperEvidence{}, false, err
		}
		defer func() { _ = errors.Join(lock.Close(), root.Close()) }()
	}
	targets, states, ready, err := p.observeKeeperTopology(ctx)
	if err != nil || !p.matchesKeeperApproval(targets, states, approved) {
		return KeeperEvidence{}, false, errClickHouseKeeper
	}
	if !execute {
		if !ready {
			return KeeperEvidence{}, false, errClickHouseKeeper
		}
		report, err := p.recordKeeperEvidence(operation, fingerprint, approved)
		return report, false, err
	}
	if ready {
		return KeeperEvidence{}, false, errClickHouseKeeper
	}
	dispatched, err := p.restoreKeeperReplicas(ctx, targets, states, authorize)
	if err != nil || !dispatched {
		if err == nil {
			err = errClickHouseKeeper
		}
		return KeeperEvidence{}, dispatched, err
	}
	if err := p.waitKeeperReady(ctx, targets); err != nil {
		return KeeperEvidence{}, dispatched, err
	}
	finalTargets, finalStates, ready, err := p.observeKeeperTopology(ctx)
	if err != nil || !ready || !p.matchesKeeperApproval(finalTargets, finalStates, approved) {
		return KeeperEvidence{}, dispatched, errClickHouseKeeper
	}
	report, err := p.recordKeeperEvidence(operation, fingerprint, approved)
	return report, dispatched, err
}

func (p KeeperApprovalProfile) matchesKeeperApproval(targets []keeperRecoveryTarget, states []ClickHouseKeeperState, expected KeeperApproval) bool {
	actual, err := p.bindKeeperTopology(targets, states)
	if err != nil {
		return false
	}
	left, err := json.Marshal(actual)
	if err != nil {
		return false
	}
	right, err := json.Marshal(expected)
	return err == nil && bytes.Equal(left, right)
}

func (p KeeperApprovalProfile) restoreKeeperReplicas(ctx context.Context, targets []keeperRecoveryTarget, states []ClickHouseKeeperState,
	authorize func(context.Context) error) (bool, error) {
	dispatched := false
	for i, target := range targets {
		if err := p.verifyKeeperEndpoint(ctx, target); err != nil {
			return dispatched, err
		}
		current, err := target.currentState(ctx)
		if err != nil || current.Rows != states[i].Rows || current.Checksum != states[i].Checksum || ctx.Err() != nil {
			return dispatched, errClickHouseKeeper
		}
		if !current.ReadOnly {
			continue
		}
		latest, err := target.currentMetadata(ctx)
		if err != nil || p.verifyKeeperEndpoint(ctx, target) != nil {
			return dispatched, errClickHouseKeeper
		}
		if !latest.ReadOnly {
			continue
		}
		if err := authorize(ctx); err != nil {
			return dispatched, err
		}
		dispatched = true
		if err := target.client.client(ctx, "SYSTEM RESTORE REPLICA "+target.tableReference()).Run(); err != nil {
			// 响应丢失时只通过 Keeper 和 ClickHouse 的当前状态判断，避免重复发送。
			confirmed, observeErr := target.currentMetadata(ctx)
			if observeErr != nil || confirmed.ReadOnly || p.verifyKeeperEndpoint(ctx, target) != nil {
				return dispatched, errClickHouseKeeper
			}
		}
	}
	return dispatched, nil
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

func (p KeeperApprovalProfile) recordKeeperEvidence(operation, fingerprint string, approved KeeperApproval) (KeeperEvidence, error) {
	root, err := os.OpenRoot(p.ReportDirectory)
	if err != nil {
		return KeeperEvidence{}, err
	}
	defer func() { _ = root.Close() }()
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
	if err != nil || len(body) > 4096 || decodeSiteJSON(body, &report) != nil {
		return KeeperEvidence{}, errClickHouseKeeper
	}
	expected, valid := approved.Evidence(operation, fingerprint, report.ReadBackAt)
	if !valid || report != expected || report.ReadBackAt.After(time.Now()) {
		return KeeperEvidence{}, errClickHouseKeeper
	}
	return report, nil
}
