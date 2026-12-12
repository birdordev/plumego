package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const keeperApprovalMaxBytes = 3200

type KeeperApprovalProfile struct {
	Topology                ClickHouseKeeperProfile `json:"topology"`
	Endpoints               map[string][]string     `json:"keeper_endpoints"`
	ReportDirectory         string                  `json:"report_directory"`
	RecoveryPointAt         time.Time               `json:"recovery_point_at"`
	FailureAt               time.Time               `json:"failure_at"`
	MaxRPOMS                *int64                  `json:"max_rpo_ms"`
	ConsoleRecovery         bool                    `json:"console_recovery,omitempty"`
	MaxRTOMS                int64                   `json:"max_rto_ms"`
	RestartReadOnlyReplicas bool                    `json:"restart_read_only_replicas,omitempty"`
}

type KeeperReplicaBinding struct {
	Replica     string `json:"replica"`
	ContainerID string `json:"container_id"`
}

type KeeperShardBinding struct {
	Keeper    string                 `json:"keeper"`
	Path      string                 `json:"path"`
	Endpoints []string               `json:"endpoints"`
	Replicas  []KeeperReplicaBinding `json:"replicas"`
	Rows      string                 `json:"rows"`
	Checksum  string                 `json:"checksum"`
}

type KeeperApproval struct {
	Name                    string               `json:"name"`
	Database                string               `json:"database"`
	Table                   string               `json:"table"`
	TopologySHA256          string               `json:"topology_sha256"`
	Shards                  []KeeperShardBinding `json:"shards"`
	CatalogGeneration       string               `json:"catalog_generation,omitempty"`
	RecoveryPointAt         time.Time            `json:"recovery_point_at"`
	FailureAt               time.Time            `json:"failure_at"`
	MaxRPOMS                int64                `json:"max_rpo_ms"`
	MaxRTOMS                int64                `json:"max_rto_ms"`
	RestartReadOnlyReplicas bool                 `json:"restart_read_only_replicas,omitempty"`
}

func (p KeeperApproval) Valid() bool {
	if !namePattern.MatchString(p.Name) || !sqlNamePattern.MatchString(p.Database) || p.Database == "system" ||
		p.Database == "information_schema" || !sqlNamePattern.MatchString(p.Table) || !hexDigestPattern.MatchString(p.TopologySHA256) ||
		len(p.Shards) == 0 || len(p.Shards) > 16 || p.RecoveryPointAt.IsZero() || p.FailureAt.Before(p.RecoveryPointAt) ||
		p.RecoveryPointAt.Location() != time.UTC || p.FailureAt.Location() != time.UTC || p.MaxRPOMS < 0 || p.MaxRTOMS <= 0 ||
		p.CatalogGeneration != "" && !hexDigestPattern.MatchString(p.CatalogGeneration) {
		return false
	}
	containers, groups := map[string]bool{}, map[string]bool{}
	for _, shard := range p.Shards {
		group := shard.Keeper + "\x00" + shard.Path
		rows, rowsErr := strconv.ParseUint(shard.Rows, 10, 64)
		if groups[group] || !identifier(shard.Keeper) || !keeperReplicaPath.MatchString(shard.Path) || !validKeeperEndpoints(shard.Endpoints) ||
			len(shard.Replicas) == 0 || len(shard.Replicas) > 16 || rowsErr != nil || rows == 0 || strconv.FormatUint(rows, 10) != shard.Rows {
			return false
		}
		if checksum, err := strconv.ParseUint(shard.Checksum, 10, 64); err != nil || strconv.FormatUint(checksum, 10) != shard.Checksum {
			return false
		}
		groups[group] = true
		names := map[string]bool{}
		for _, replica := range shard.Replicas {
			if !identifier(replica.Replica) || names[replica.Replica] || !containerIDPattern.MatchString(replica.ContainerID) ||
				containers[replica.ContainerID] {
				return false
			}
			names[replica.Replica], containers[replica.ContainerID] = true, true
		}
	}
	return len(containers) >= 2 && len(containers) <= 16
}

var keeperHostname = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]{0,252}$`)

func validKeeperEndpoints(endpoints []string) bool {
	if len(endpoints) == 0 || len(endpoints) > 8 {
		return false
	}
	for i, endpoint := range endpoints {
		host, port, err := net.SplitHostPort(endpoint)
		_, ipErr := netip.ParseAddr(host)
		n, portErr := strconv.ParseUint(port, 10, 16)
		if err != nil || portErr != nil || n == 0 || strconv.FormatUint(n, 10) != port ||
			(ipErr != nil && !keeperHostname.MatchString(host)) || slices.Contains(endpoints[:i], endpoint) {
			return false
		}
	}
	return true
}

func loadKeeperApproval(file string) (KeeperApprovalProfile, error) {
	var p KeeperApprovalProfile
	if err := DecodeFile(file, &p); err != nil {
		return p, err
	}
	if p.MaxRPOMS == nil || *p.MaxRPOMS < 0 || p.MaxRTOMS <= 0 || p.RecoveryPointAt.IsZero() ||
		p.FailureAt.Before(p.RecoveryPointAt) || p.FailureAt.After(time.Now()) || !canonicalPrivateRecoveryDir(p.ReportDirectory) {
		return p, errClickHouseKeeper
	}
	names := map[string]bool{}
	for _, t := range p.Topology.Replicas {
		if !validKeeperEndpoints(p.Endpoints[t.Keeper]) {
			return p, errClickHouseKeeper
		}
		names[t.Keeper] = true
	}
	if len(names) != len(p.Endpoints) {
		return p, errClickHouseKeeper
	}
	p.RecoveryPointAt, p.FailureAt = p.RecoveryPointAt.UTC(), p.FailureAt.UTC()
	return p, nil
}

func PrepareKeeperApproval(ctx context.Context, file string) (KeeperApproval, error) {
	p, err := loadKeeperApproval(file)
	if err != nil {
		return KeeperApproval{}, err
	}
	return p.prepare(ctx)
}

func (p KeeperApprovalProfile) prepare(ctx context.Context) (KeeperApproval, error) {
	targets, states, ready, err := p.observeKeeperTopology(ctx)
	if err != nil || ready {
		return KeeperApproval{}, errors.Join(errClickHouseKeeper, err)
	}
	if p.RestartReadOnlyReplicas {
		for i, target := range targets {
			if states[i].ReadOnly {
				if err := target.requireMissingReplicaNode(ctx); err != nil {
					return KeeperApproval{}, err
				}
			}
		}
	}
	return p.bindKeeperTopology(targets, states)
}

func (p KeeperApprovalProfile) observeKeeperTopology(ctx context.Context) ([]keeperRecoveryTarget, []ClickHouseKeeperState, bool, error) {
	targets, err := p.Topology.resolve(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	for _, t := range targets {
		if err := p.verifyKeeperEndpoint(ctx, t); err != nil {
			return nil, nil, false, err
		}
	}
	states, ready, err := keeperReadiness(ctx, targets)
	return targets, states, ready, err
}

func (p KeeperApprovalProfile) verifyKeeperEndpoint(ctx context.Context, t keeperRecoveryTarget) error {
	query := fmt.Sprintf("SELECT host,port,is_expired FROM system.zookeeper_connection WHERE name='%s'", t.Keeper)
	value, err := t.query(ctx, query)
	parts := strings.Split(value, "\t")
	if err != nil || len(parts) != 3 || parts[2] != "0" || !slices.Contains(p.Endpoints[t.Keeper], net.JoinHostPort(parts[0], parts[1])) {
		return errors.Join(errClickHouseKeeper, err)
	}
	return nil
}

func (p KeeperApprovalProfile) bindKeeperTopology(targets []keeperRecoveryTarget, states []ClickHouseKeeperState) (KeeperApproval, error) {
	if len(targets) == 0 || len(targets) != len(states) || !keeperShardDataConsistent(targets, states) {
		return KeeperApproval{}, errClickHouseKeeper
	}
	p.ConsoleRecovery = false
	raw, err := json.Marshal(p)
	if err != nil {
		return KeeperApproval{}, err
	}
	started := []string{string(raw)}
	plan := KeeperApproval{Name: p.Topology.Name, Database: p.Topology.Database, Table: p.Topology.Table,
		RecoveryPointAt: p.RecoveryPointAt, FailureAt: p.FailureAt, MaxRPOMS: *p.MaxRPOMS, MaxRTOMS: p.MaxRTOMS,
		RestartReadOnlyReplicas: p.RestartReadOnlyReplicas}
	groups := map[string]int{}
	for i, t := range targets {
		state := states[i]
		key := t.Keeper + "\x00" + t.Path
		group, exists := groups[key]
		if !exists {
			group = len(plan.Shards)
			groups[key] = group
			plan.Shards = append(plan.Shards, KeeperShardBinding{Keeper: t.Keeper, Path: t.Path,
				Endpoints: p.Endpoints[t.Keeper], Rows: strconv.FormatUint(state.Rows, 10), Checksum: state.Checksum})
		}
		shard := &plan.Shards[group]
		shard.Replicas = append(shard.Replicas, KeeperReplicaBinding{Replica: t.Replica, ContainerID: t.ContainerID})
		started = append(started, t.started)
	}
	plan.TopologySHA256 = sum([]byte(strings.Join(started, "\x00")))
	raw, err = json.Marshal(plan)
	if err != nil || !plan.Valid() || len(raw) > keeperApprovalMaxBytes {
		return KeeperApproval{}, errors.Join(errClickHouseKeeper, err)
	}
	return plan, nil
}
