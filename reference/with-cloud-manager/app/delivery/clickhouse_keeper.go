package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var errClickHouseKeeper = errors.New("cannot verify the ClickHouse Keeper recovery topology")
var keeperReplicaPath = regexp.MustCompile(`^(/[a-zA-Z0-9_-]{1,64}){1,12}$`)

type ClickHouseKeeperProfile struct {
	Name     string                    `json:"name"`
	Database string                    `json:"database"`
	Table    string                    `json:"table"`
	Replicas []ClickHouseKeeperReplica `json:"replicas"`
}

type ClickHouseKeeperReplica struct {
	snapshotContainer
	Path         string `json:"keeper_path"`
	Keeper       string `json:"keeper_name"`
	Replica      string `json:"replica"`
	ClientConfig string `json:"client_config,omitempty"`
	MinimumRows  uint64 `json:"minimum_rows"`
}

type ClickHouseKeeperState struct {
	Path     string `json:"keeper_path"`
	Replica  string `json:"replica"`
	ReadOnly bool   `json:"read_only"`
	Active   int    `json:"active_replicas"`
	Total    int    `json:"total_replicas"`
	Pending  int    `json:"pending"`
	Rows     uint64 `json:"rows"`
	Checksum string `json:"checksum"`
}

type ClickHouseKeeperReceipt struct {
	Name     string                  `json:"name"`
	SHA256   string                  `json:"sha256"`
	Ready    bool                    `json:"ready"`
	Replicas []ClickHouseKeeperState `json:"replicas"`
}

type keeperRecoveryTarget struct {
	ClickHouseKeeperReplica
	client  ClickHouseSnapshotProfile
	started string
	members map[string]bool
}

func PlanClickHouseKeeperRecovery(ctx context.Context, file string) (ClickHouseKeeperReceipt, error) {
	return recoverClickHouseKeeper(ctx, file, "", false)
}

func ApplyClickHouseKeeperRecovery(ctx context.Context, file, fingerprint string) (ClickHouseKeeperReceipt, error) {
	if !hexDigestPattern.MatchString(fingerprint) {
		return ClickHouseKeeperReceipt{}, errClickHouseKeeper
	}
	return recoverClickHouseKeeper(ctx, file, fingerprint, true)
}

func recoverClickHouseKeeper(ctx context.Context, file, fingerprint string, execute bool) (ClickHouseKeeperReceipt, error) {
	var p ClickHouseKeeperProfile
	if err := DecodeFile(file, &p); err != nil {
		return ClickHouseKeeperReceipt{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	targets, err := p.resolve(ctx)
	if err != nil {
		return ClickHouseKeeperReceipt{}, err
	}
	initial, ready, err := keeperReadiness(ctx, targets)
	if err != nil {
		return ClickHouseKeeperReceipt{}, err
	}
	binding := make([]string, 1, 3*len(targets)+1)
	raw, err := json.Marshal(p)
	if err != nil {
		return ClickHouseKeeperReceipt{}, err
	}
	binding[0] = string(raw)
	for i, target := range targets {
		binding = append(binding, target.started, strconv.FormatUint(initial[i].Rows, 10), initial[i].Checksum)
	}
	receipt := ClickHouseKeeperReceipt{Name: p.Name, SHA256: sum([]byte(strings.Join(binding, "\x00"))),
		Replicas: initial, Ready: ready}
	if !execute {
		return receipt, nil
	}
	if receipt.SHA256 != fingerprint || !keeperShardDataConsistent(targets, initial) {
		return receipt, errClickHouseKeeper
	}
	if receipt.Ready {
		return receipt, nil
	}
	for i, target := range targets {
		if !receipt.Replicas[i].ReadOnly {
			continue
		}
		current, err := target.currentState(ctx)
		if err != nil || current.Rows != initial[i].Rows || current.Checksum != initial[i].Checksum {
			return receipt, errClickHouseKeeper
		}
		if current.ReadOnly {
			err = target.client.client(ctx, "SYSTEM RESTORE REPLICA "+target.tableReference()).Run()
			if err != nil {
				return receipt, errors.New("ClickHouse Keeper replica recovery command failed")
			}
		}
	}
	ticker := time.NewTicker(750 * time.Millisecond)
	defer ticker.Stop()
	for {
		receipt.Replicas, receipt.Ready, err = keeperReadiness(ctx, targets)
		if err != nil || receipt.Ready {
			return receipt, err
		}
		select {
		case <-ctx.Done():
			return receipt, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (p ClickHouseKeeperProfile) resolve(ctx context.Context) ([]keeperRecoveryTarget, error) {
	if !namePattern.MatchString(p.Name) || !sqlNamePattern.MatchString(p.Table) || len(p.Replicas) < 2 || len(p.Replicas) > 16 {
		return nil, errClickHouseKeeper
	}
	groups := make(map[string]map[string]bool)
	seen := make(map[string]bool)
	nodes := make(map[string]bool)
	targets := make([]keeperRecoveryTarget, 0, len(p.Replicas))
	for _, replica := range p.Replicas {
		group := replica.Keeper + "\x00" + replica.Path
		key := group + "\x00" + replica.Replica
		client := ClickHouseSnapshotProfile{snapshotContainer: replica.snapshotContainer, Database: p.Database,
			Table: p.Table, ClientConfig: replica.ClientConfig}
		if !client.validObject() || !replica.valid() || !keeperReplicaPath.MatchString(replica.Path) ||
			!identifier(replica.Keeper) || !identifier(replica.Replica) || seen[key] || nodes[replica.ContainerID] ||
			(replica.ClientConfig != "" && !safeAbsolute(replica.ClientConfig)) || replica.MinimumRows == 0 {
			return nil, errClickHouseKeeper
		}
		started, err := client.incarnation(ctx)
		if err != nil {
			return nil, err
		}
		seen[key], nodes[replica.ContainerID] = true, true
		if groups[group] == nil {
			groups[group] = make(map[string]bool)
		}
		groups[group][replica.Replica] = true
		targets = append(targets, keeperRecoveryTarget{ClickHouseKeeperReplica: replica, client: client, started: started})
	}
	for i := range targets {
		targets[i].members = groups[targets[i].Keeper+"\x00"+targets[i].Path]
	}
	return targets, nil
}

func keeperReadiness(ctx context.Context, targets []keeperRecoveryTarget) ([]ClickHouseKeeperState, bool, error) {
	result := make([]ClickHouseKeeperState, 0, len(targets))
	ready := true
	for _, target := range targets {
		state, err := target.currentState(ctx)
		if err != nil {
			return nil, false, err
		}
		result = append(result, state)
		ready = ready && !state.ReadOnly && state.Pending == 0 && state.Active == len(target.members) && state.Total == len(target.members)
	}
	return result, ready && keeperShardDataConsistent(targets, result), nil
}

func keeperShardDataConsistent(targets []keeperRecoveryTarget, states []ClickHouseKeeperState) bool {
	expected := make(map[string]ClickHouseKeeperState)
	for i, state := range states {
		group := targets[i].Keeper + "\x00" + state.Path
		if first, found := expected[group]; found && (first.Rows != state.Rows || first.Checksum != state.Checksum) {
			return false
		}
		expected[group] = state
	}
	return true
}

func (t keeperRecoveryTarget) tableReference() string {
	return "`" + t.client.Database + "`.`" + t.client.Table + "`"
}

func (t keeperRecoveryTarget) currentState(ctx context.Context) (ClickHouseKeeperState, error) {
	state, err := t.currentMetadata(ctx)
	if err != nil {
		return state, err
	}
	return t.readKeeperData(ctx, state)
}

func (t keeperRecoveryTarget) currentMetadata(ctx context.Context) (ClickHouseKeeperState, error) {
	var state ClickHouseKeeperState
	started, err := t.client.incarnation(ctx)
	if err != nil || started != t.started {
		return state, errClickHouseKeeper
	}
	query := fmt.Sprintf("SELECT zookeeper_name,zookeeper_path,replica_name,is_readonly,is_session_expired,total_replicas,active_replicas,queue_size,lost_part_count FROM system.replicas WHERE database='%s' AND table='%s'", t.client.Database, t.client.Table)
	raw, err := t.query(ctx, query)
	if err != nil {
		return state, err
	}
	fields := strings.Split(raw, "\t")
	if len(fields) != 9 || fields[0] != t.Keeper || fields[1] != t.Path || fields[2] != t.Replica ||
		(fields[3] != "0" && fields[3] != "1") || fields[4] != "0" || fields[8] != "0" {
		return state, errClickHouseKeeper
	}
	state.Total, err = strconv.Atoi(fields[5])
	active, activeErr := strconv.Atoi(fields[6])
	pending, pendingErr := strconv.Atoi(fields[7])
	if err != nil || activeErr != nil || pendingErr != nil || state.Total < 0 || state.Total > len(t.members) ||
		active < 0 || active > state.Total || pending < 0 {
		return state, errClickHouseKeeper
	}
	state.Path, state.Replica, state.ReadOnly = t.Path, t.Replica, fields[3] == "1"
	state.Active, state.Pending = active, pending
	if state.Total > 0 {
		query := fmt.Sprintf("SELECT name FROM system.zookeeper WHERE path='%s/replicas'", t.Path)
		if t.Keeper != "default" {
			query += fmt.Sprintf(" AND zookeeperName='%s'", t.Keeper)
		}
		names, err := t.query(ctx, query)
		if err != nil || !t.validMembers(names, state.Total) {
			return state, errClickHouseKeeper
		}
	}
	return state, nil
}

func (t keeperRecoveryTarget) readKeeperData(ctx context.Context, state ClickHouseKeeperState) (ClickHouseKeeperState, error) {
	raw, err := t.query(ctx, "SELECT count(),toString(sum(cityHash64(tuple(*)))) FROM "+t.tableReference()+" SETTINGS max_threads=2")
	values := strings.Split(raw, "\t")
	if err != nil || len(values) != 2 {
		return state, errClickHouseKeeper
	}
	state.Rows, err = strconv.ParseUint(values[0], 10, 64)
	_, checksumErr := strconv.ParseUint(values[1], 10, 64)
	if err != nil || checksumErr != nil || state.Rows < t.MinimumRows {
		return state, errClickHouseKeeper
	}
	state.Checksum = values[1]
	return state, nil
}

func (t keeperRecoveryTarget) validMembers(names string, total int) bool {
	seen := make(map[string]bool, total)
	for replica := range strings.SplitSeq(names, "\n") {
		if !t.members[replica] || seen[replica] {
			return false
		}
		seen[replica] = true
	}
	return len(seen) == total
}

func (t keeperRecoveryTarget) query(ctx context.Context, query string) (string, error) {
	var out bytes.Buffer
	cmd := t.client.client(ctx, query)
	cmd.Stdout = &snapshotWriter{ctx: ctx, dst: &out, limit: 8192}
	if err := cmd.Run(); err != nil {
		return "", errClickHouseKeeper
	}
	return strings.TrimSpace(out.String()), nil
}
