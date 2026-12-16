package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type CacheAOFRestoreEvidence struct {
	Format            int       `json:"format_version"`
	OperationID       string    `json:"operation_id"`
	PlanSHA256        string    `json:"plan_sha256"`
	ManifestSHA256    string    `json:"manifest_sha256"`
	ObservationSHA256 string    `json:"observation_sha256"`
	VerifiedShards    int       `json:"verified_shards"`
	VerifiedSlots     int       `json:"verified_slots"`
	ReadBackAt        time.Time `json:"read_back_at"`
	ObservedRPOMS     int64     `json:"observed_rpo_ms"`
	ObservedRTOMS     int64     `json:"observed_rto_ms"`
	ObjectivesMet     bool      `json:"objectives_met"`
}

func (p CacheAOFApproval) Evidence(operation, fingerprint, observation string, readBack time.Time) (CacheAOFRestoreEvidence, bool) {
	if !identifier(operation) || !hexDigestPattern.MatchString(fingerprint) || !hexDigestPattern.MatchString(observation) || !readBack.After(p.FailureAt) {
		return CacheAOFRestoreEvidence{}, false
	}
	rpo, rto := recoveryMillis(p.FailureAt.Sub(p.WindowStart)), recoveryMillis(readBack.Sub(p.FailureAt))
	report := CacheAOFRestoreEvidence{Format: 1, OperationID: operation, PlanSHA256: fingerprint, ManifestSHA256: p.ManifestSHA256,
		ObservationSHA256: observation, VerifiedShards: len(p.Shards), ReadBackAt: readBack.UTC(), ObservedRPOMS: rpo, ObservedRTOMS: rto,
		ObjectivesMet: rpo <= p.MaxRPOMS && rto <= p.MaxRTOMS}
	if p.Network != "" {
		report.VerifiedSlots = cacheClusterSlots
	}
	return report, true
}

func PrepareCacheAOFRestore(ctx context.Context, file string) (CacheAOFApproval, error) {
	p, err := loadCacheAOFApproval(file)
	if err != nil {
		return CacheAOFApproval{}, err
	}
	plan, err := p.approval()
	if err != nil {
		return plan, err
	}
	nodes, err := p.preflight(ctx, plan.BindingSHA256)
	if err != nil {
		return plan, err
	}
	for _, shard := range p.pendingShards(nodes) {
		if err := privateDirectory(shard.Directory); err != nil {
			return plan, fmt.Errorf("cache AOF shard %s: %w", shard.Name, err)
		}
	}
	return plan, ctx.Err()
}

func ExecuteCacheAOFRestore(ctx context.Context, file, operation, fingerprint string, approved CacheAOFApproval,
	execute bool, authorize func(context.Context) error) (_ CacheAOFRestoreEvidence, _ bool, retErr error) {
	var empty CacheAOFRestoreEvidence
	p, err := loadCacheAOFApproval(file)
	if err != nil {
		return empty, false, restorePhase("profile", err)
	}
	if p.Name != approved.Name {
		return empty, false, ErrCacheAOFProfileMismatch
	}
	if !identifier(operation) || !approved.Valid() || execute && authorize == nil {
		return empty, false, restorePhase("plan", errCacheAOFRestore)
	}
	actual, err := p.approval()
	if err != nil {
		return empty, false, restorePhase("plan", err)
	}
	if !execute {
		// Enrollment gates writes. Reconciliation still checks the full approved profile and target.
		actual.CatalogGeneration = approved.CatalogGeneration
	}
	raw, err := json.Marshal(actual)
	if err != nil {
		return empty, false, restorePhase("plan", err)
	}
	if sum(raw) != fingerprint || actual.BindingSHA256 != approved.BindingSHA256 || !slices.Equal(actual.Shards, approved.Shards) {
		return empty, false, restorePhase("plan", errCacheAOFRestore)
	}
	if execute && actual.CatalogGeneration != "" {
		gate := authorize
		authorize = func(ctx context.Context) error {
			if err := gate(ctx); err != nil {
				return err
			}
			return checkCacheAOFEnrollment(file, actual.ConsoleTarget())
		}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Hour)
	defer cancel()
	var root *os.Root
	if execute {
		var lock *os.File
		root, lock, err = lockDeliveryDirectory(ctx, p.ReportDirectory, errCacheAOFRestore)
		if err == nil {
			defer func() { retErr = errors.Join(retErr, restorePhase("journal_close", lock.Close())) }()
		}
	} else {
		root, err = os.OpenRoot(p.ReportDirectory)
	}
	if err != nil {
		return empty, false, restorePhase("journal_open", err)
	}
	defer func() { retErr = errors.Join(retErr, restorePhase("journal_close", root.Close())) }()
	nodes, err := p.preflight(ctx, actual.BindingSHA256)
	if err != nil {
		return empty, false, restorePhase("destination", err)
	}
	var dispatched bool
	if execute {
		dispatched, err = p.restore(ctx, nodes, actual.BindingSHA256, authorize)
		if err != nil {
			return empty, dispatched, err
		}
	}
	observation, err := p.readBack(ctx, nodes, actual.BindingSHA256, execute, authorize)
	if err != nil {
		return empty, dispatched, err
	}
	report, err := recordCacheAOFRestore(root, actual, operation, fingerprint, observation)
	return report, dispatched, restorePhase("receipt", err)
}

func (p CacheAOFApprovalProfile) preflight(ctx context.Context, binding string) ([]cacheAOFNode, error) {
	if err := p.verifyEngine(ctx); err != nil {
		return nil, err
	}
	nodes := make([]cacheAOFNode, len(p.Shards))
	for i := range nodes {
		var err error
		nodes[i], err = p.inspectNode(ctx, i, binding)
		if err != nil {
			return nil, err
		}
	}
	return nodes, p.verifyNetwork(ctx, nodes)
}

func (p CacheAOFApprovalProfile) pendingShards(nodes []cacheAOFNode) []CacheAOFShard {
	pending := make([]CacheAOFShard, 0, len(nodes))
	for i, node := range nodes {
		if node.status != "running" {
			pending = append(pending, p.Shards[i])
		}
	}
	return pending
}

func (p CacheAOFApprovalProfile) restore(ctx context.Context, nodes []cacheAOFNode, binding string,
	authorize func(context.Context) error) (sent bool, retErr error) {
	for _, node := range nodes {
		sent = sent || node.id != ""
	}
	pending := p.pendingShards(nodes)
	if len(pending) == 0 {
		return sent, nil
	}
	work, err := os.MkdirTemp(p.ReportDirectory, ".cache-aof-execution-")
	if err != nil {
		return sent, restorePhase("staging", err)
	}
	defer func() { retErr = errors.Join(retErr, restorePhase("staging_cleanup", os.RemoveAll(work))) }()
	staged := filepath.Join(work, "artifacts")
	if _, err := p.readArtifacts(ctx, staged, pending); err != nil {
		return sent, restorePhase("artifact", err)
	}
	for i, node := range nodes {
		if node.status == "running" {
			continue
		}
		if err := p.authorizeCacheAOFNode(ctx, nodes, i, binding, authorize); err != nil {
			return sent, err
		}
		if node.id == "" {
			sent = true
			if err := p.createNode(ctx, i, binding); err != nil {
				return sent, restorePhase("container_create", err)
			}
			node, err = p.inspectNode(ctx, i, binding)
			if err != nil || node.status != "created" {
				return sent, restorePhase("container_create", errors.Join(errCacheAOFRestore, err))
			}
			nodes[i] = node
			if err := p.authorizeCacheAOFNode(ctx, nodes, i, binding, authorize); err != nil {
				return sent, err
			}
		}
		if err := p.uploadNode(ctx, node, p.Shards[i], staged); err != nil {
			return sent, restorePhase("upload", err)
		}
		if err := p.authorizeCacheAOFNode(ctx, nodes, i, binding, authorize); err != nil {
			return sent, err
		}
		if err := p.docker(ctx, "container", "start", node.id).Run(); err != nil {
			return sent, restorePhase("container_start", err)
		}
		current, err := p.inspectNode(ctx, i, binding)
		if err != nil || current.id != node.id || current.status != "running" {
			return sent, restorePhase("container_start", errors.Join(errCacheAOFRestore, err))
		}
		nodes[i] = current
	}
	return sent, nil
}

func (p CacheAOFApprovalProfile) authorizeCacheAOFNode(ctx context.Context, nodes []cacheAOFNode, i int, binding string,
	authorize func(context.Context) error,
) error {
	if err := authorize(ctx); err != nil {
		return restorePhase("authorization", err)
	}
	if err := p.verifyEngine(ctx); err != nil {
		return restorePhase("destination", err)
	}
	if err := p.verifyNetwork(ctx, nodes); err != nil {
		return restorePhase("destination", err)
	}
	current, err := p.inspectNode(ctx, i, binding)
	if err != nil || current != nodes[i] {
		return restorePhase("destination", errors.Join(errCacheAOFRestore, err))
	}
	return ctx.Err()
}

func (p CacheAOFApprovalProfile) readBack(ctx context.Context, nodes []cacheAOFNode, binding string,
	execute bool, authorize func(context.Context) error) (string, error) {
	for _, node := range nodes {
		if node.status != "running" {
			return "", restorePhase("readback", errors.New("cache AOF target has not started"))
		}
		if err := p.ready(ctx, node); err != nil {
			return "", restorePhase("readback", err)
		}
	}
	if err := p.verifyNetwork(ctx, nodes); err != nil {
		return "", restorePhase("destination", err)
	}
	var ids []string
	if p.NetworkID != "" {
		var err error
		ids, err = p.clusterIDs(ctx, nodes)
		if err != nil {
			return "", restorePhase("topology", err)
		}
		if execute {
			guard := func(ctx context.Context) error {
				if err := authorize(ctx); err != nil {
					return err
				}
				if err := p.checkCacheAOFNodes(ctx, nodes, binding); err != nil {
					return err
				}
				current, err := p.clusterIDs(ctx, nodes)
				if err != nil || !slices.Equal(current, ids) {
					return errors.Join(errCacheAOFRestore, err)
				}
				return ctx.Err()
			}
			if err := p.configureCluster(ctx, nodes, ids, guard); err != nil {
				return "", restorePhase("topology", err)
			}
			if err := p.waitCluster(ctx, nodes, ids); err != nil {
				return "", restorePhase("topology", err)
			}
		}
	}
	if execute {
		if err := authorize(ctx); err != nil {
			return "", restorePhase("authorization", err)
		}
		if err := p.checkCacheAOFNodes(ctx, nodes, binding); err != nil {
			return "", restorePhase("destination", err)
		}
	}
	if p.NetworkID != "" {
		if err := p.verifyCluster(ctx, nodes, ids); err != nil {
			return "", restorePhase("topology", err)
		}
	}
	if err := p.verifyData(ctx, nodes); err != nil {
		return "", restorePhase("readback", err)
	}
	if err := p.checkCacheAOFNodes(ctx, nodes, binding); err != nil {
		return "", restorePhase("destination", err)
	}
	var observations strings.Builder
	for _, node := range nodes {
		observations.WriteString(node.id + "\x00" + node.started + "\x00")
	}
	observations.WriteString(strings.Join(ids, "\x00"))
	return sum([]byte(observations.String())), nil
}

func (p CacheAOFApprovalProfile) checkCacheAOFNodes(ctx context.Context, nodes []cacheAOFNode, binding string) error {
	current, err := p.preflight(ctx, binding)
	if err != nil {
		return err
	}
	if !slices.Equal(current, nodes) {
		return errors.New("cache AOF target changed during recovery")
	}
	return ctx.Err()
}

func recordCacheAOFRestore(root *os.Root, plan CacheAOFApproval, operation, fingerprint, observation string) (CacheAOFRestoreEvidence, error) {
	name := "aof-" + operation + "-" + fingerprint[:12] + ".json"
	report, ok := plan.Evidence(operation, fingerprint, observation, time.Now().UTC())
	if !ok {
		return report, errCacheAOFRestore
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
		return report, errCacheAOFRestore
	}
	if err := decodeSiteJSON(body, &report); err != nil {
		return report, err
	}
	expected, valid := plan.Evidence(operation, fingerprint, observation, report.ReadBackAt)
	if !valid || expected != report || report.ReadBackAt.After(time.Now()) {
		return report, errCacheAOFRestore
	}
	return report, nil
}
