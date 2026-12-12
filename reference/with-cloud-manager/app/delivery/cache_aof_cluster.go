package delivery

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type cacheSlotOwner struct {
	id    string
	self  bool
	ready bool
	slots []CacheSlotRange
}

func parseCacheSlotOwners(raw string) ([]cacheSlotOwner, error) {
	owners := make([]cacheSlotOwner, 0, 32)
	seen := make(map[string]bool)
	for row := range strings.SplitSeq(raw, "\n") {
		fields := strings.Fields(row)
		if len(fields) < 8 || !cacheDumpDigest.MatchString(fields[0]) || seen[fields[0]] || len(owners) >= 32 {
			return nil, errCacheAOFRestore
		}
		seen[fields[0]] = true
		owner := cacheSlotOwner{id: fields[0], ready: fields[7] == "connected"}
		var primary bool
		for flag := range strings.SplitSeq(fields[2], ",") {
			switch flag {
			case "myself":
				owner.self = true
			case "master":
				primary = true
			default:
				owner.ready = false
			}
		}
		owner.ready = owner.ready && primary
		for _, slot := range fields[8:] {
			first, last, ranged := strings.Cut(slot, "-")
			if !ranged {
				last = first
			}
			low, lowErr := strconv.Atoi(first)
			high, highErr := strconv.Atoi(last)
			if lowErr != nil || highErr != nil || low < 0 || high >= cacheClusterSlots || high < low {
				return nil, errors.Join(errCacheAOFRestore, lowErr, highErr)
			}
			owner.slots = append(owner.slots, CacheSlotRange{First: low, Last: high})
		}
		owners = append(owners, owner)
	}
	return owners, nil
}

func (p CacheAOFApprovalProfile) clusterIDs(ctx context.Context, nodes []cacheAOFNode) ([]string, error) {
	ids := make([]string, len(nodes))
	seen := make(map[string]bool, len(nodes))
	for i, node := range nodes {
		id, err := p.command(ctx, node, "127.0.0.1", false, "CLUSTER", "MYID")
		if err != nil {
			return nil, err
		}
		if !cacheDumpDigest.MatchString(id) || seen[id] {
			return nil, errCacheAOFRestore
		}
		seen[id], ids[i] = true, id
	}
	return ids, nil
}

func cacheSlots(pins []CacheSlotRange) [cacheClusterSlots]bool {
	var slots [cacheClusterSlots]bool
	for _, r := range pins {
		for slot := r.First; slot <= r.Last; slot++ {
			slots[slot] = true
		}
	}
	return slots
}

func missingCacheSlots(pins, claimed []CacheSlotRange) ([]CacheSlotRange, error) {
	missing, active := cacheSlots(pins), cacheSlots(claimed)
	for slot, owned := range active {
		if owned && !missing[slot] {
			return nil, errors.New("cache AOF target owns an unapproved slot")
		}
		if owned {
			missing[slot] = false
		}
	}
	var ranges []CacheSlotRange
	for first := 0; first < len(missing); {
		if !missing[first] {
			first++
			continue
		}
		last := first
		for last+1 < len(missing) && missing[last+1] {
			last++
		}
		ranges = append(ranges, CacheSlotRange{First: first, Last: last})
		first = last + 1
	}
	return ranges, nil
}

func (p CacheAOFApprovalProfile) clusterOwners(ctx context.Context, node cacheAOFNode) ([]cacheSlotOwner, error) {
	raw, err := p.command(ctx, node, "127.0.0.1", false, "CLUSTER", "NODES")
	if err != nil {
		return nil, err
	}
	return parseCacheSlotOwners(raw)
}

func (p CacheAOFApprovalProfile) configureCluster(ctx context.Context, nodes []cacheAOFNode, ids []string, authorize func(context.Context) error) error {
	byID := make(map[string]int, len(ids))
	for i, id := range ids {
		byID[id] = i
	}
	for i, node := range nodes {
		owners, err := p.clusterOwners(ctx, node)
		if err != nil {
			return err
		}
		self := false
		for _, owner := range owners {
			ownerIndex, known := byID[owner.id]
			if !known || !owner.ready || owner.self != (ownerIndex == i) {
				return errors.New("cache AOF target sees an unexpected cluster member")
			}
			missing, err := missingCacheSlots(p.Shards[ownerIndex].Slots, owner.slots)
			if err != nil {
				return err
			}
			if !owner.self {
				continue
			}
			self = true
			if len(missing) != 0 {
				args := appendCacheSlotArgs([]string{"CLUSTER", "ADDSLOTSRANGE"}, missing)
				if err := p.clusterWrite(ctx, node, authorize, args...); err != nil {
					return err
				}
			}
		}
		if !self {
			return errCacheAOFRestore
		}
	}
	peers, err := p.clusterOwners(ctx, nodes[0])
	if err != nil {
		return err
	}
	connected := make(map[string]bool, len(peers))
	for _, peer := range peers {
		connected[peer.id] = peer.ready
	}
	for i := 1; i < len(nodes); i++ {
		if !connected[ids[i]] {
			if err := p.clusterWrite(ctx, nodes[0], authorize, "CLUSTER", "MEET", nodes[i].ip.String(), "6379", "16379"); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p CacheAOFApprovalProfile) clusterWrite(ctx context.Context, node cacheAOFNode, authorize func(context.Context) error, args ...string) error {
	if err := authorize(ctx); err != nil {
		return restorePhase("authorization", err)
	}
	res, err := p.command(ctx, node, "127.0.0.1", false, args...)
	if err != nil {
		return err
	}
	if res != "OK" {
		return errCacheAOFRestore
	}
	return nil
}

func appendCacheSlotArgs(args []string, ranges []CacheSlotRange) []string {
	for _, span := range ranges {
		args = append(args, strconv.Itoa(span.First), strconv.Itoa(span.Last))
	}
	return args
}

func (p CacheAOFApprovalProfile) verifyCluster(ctx context.Context, nodes []cacheAOFNode, ids []string) error {
	byID := make(map[string]int, len(ids))
	for i, id := range ids {
		byID[id] = i
	}
	for i, node := range nodes {
		info, err := p.command(ctx, node, "127.0.0.1", false, "CLUSTER", "INFO")
		if err != nil {
			return err
		}
		fields := cacheInfo(info)
		if fields["cluster_state"] != "ok" || fields["cluster_slots_ok"] != strconv.Itoa(cacheClusterSlots) ||
			fields["cluster_known_nodes"] != strconv.Itoa(len(nodes)) || fields["cluster_size"] != strconv.Itoa(len(nodes)) {
			return errors.New("cache AOF cluster has not converged")
		}
		owners, err := p.clusterOwners(ctx, node)
		if err != nil {
			return err
		}
		if len(owners) != len(nodes) {
			return errCacheAOFRestore
		}
		for _, owner := range owners {
			index, known := byID[owner.id]
			if !known || !owner.ready || owner.self != (index == i) {
				return errCacheAOFRestore
			}
			if cacheSlots(owner.slots) != cacheSlots(p.Shards[index].Slots) {
				return errors.New("cache AOF slot ownership does not match approval")
			}
		}
	}
	return nil
}

func cacheInfo(info string) map[string]string {
	fields := make(map[string]string)
	for row := range strings.SplitSeq(info, "\n") {
		if key, value, ok := strings.Cut(strings.TrimSpace(row), ":"); ok {
			fields[key] = value
		}
	}
	return fields
}

func (p CacheAOFApprovalProfile) waitCluster(ctx context.Context, nodes []cacheAOFNode, ids []string) error {
	verify, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		err := p.verifyCluster(verify, nodes, ids)
		if err == nil {
			return nil
		}
		select {
		case <-verify.Done():
			return errors.Join(verify.Err(), err)
		case <-ticker.C:
		}
	}
}

const cacheAOFLocalSlotCount = `local n=0; for i=1,#ARGV,2 do for slot=tonumber(ARGV[i]),tonumber(ARGV[i+1]) do n=n+redis.call('CLUSTER','COUNTKEYSINSLOT',slot) end end; return n`
const cacheAOFReadWitness = `local t=redis.call('TYPE',KEYS[1]).ok; if t=='none' then return {} end; return {t,redis.sha1hex(redis.call('DUMP',KEYS[1])),tostring(redis.call('PEXPIRETIME',KEYS[1]))}`

func (p CacheAOFApprovalProfile) verifyData(ctx context.Context, nodes []cacheAOFNode) error {
	for i, node := range nodes {
		shard := p.Shards[i]
		check := p.Checks[shard.Name]
		if err := p.verifyShard(ctx, nodes, node, shard, check, i); err != nil {
			return fmt.Errorf("cache AOF shard %s: %w", shard.Name, err)
		}
	}
	return nil
}

func (p CacheAOFApprovalProfile) verifyShard(ctx context.Context, nodes []cacheAOFNode, node cacheAOFNode, shard CacheAOFShard, check CacheAOFReadBack, index int) error {
	info, err := p.command(ctx, node, "127.0.0.1", false, "INFO", "server", "replication", "persistence")
	if err != nil {
		return err
	}
	fields := cacheInfo(info)
	mode, version := fields["redis_mode"], fields["redis_version"]
	if p.Engine == "valkey" {
		mode, version = fields["server_mode"], fields["valkey_version"]
	}
	cluster := p.NetworkID != ""
	if version == "" || p.Engine == "redis" && fields["valkey_version"] != "" || fields["role"] != "master" ||
		fields["loading"] != "0" || fields["aof_enabled"] != "1" || cluster && mode != "cluster" || !cluster && mode != "standalone" {
		return errors.New("cache AOF server has unexpected version, role, or persistence settings")
	}
	count, err := p.command(ctx, node, "127.0.0.1", false, "DBSIZE")
	if err != nil {
		return err
	}
	if count != strconv.FormatInt(*check.Keys, 10) {
		return errors.New("cache AOF key count does not match approval")
	}
	reader := node
	if cluster {
		args := appendCacheSlotArgs([]string{"EVAL_RO", cacheAOFLocalSlotCount, "0"}, shard.Slots)
		owned, err := p.command(ctx, node, "127.0.0.1", false, args...)
		if err != nil {
			return err
		}
		if owned != count {
			return errors.New("cache AOF target stores keys outside its approved slots")
		}
		reader = nodes[(index+1)%len(nodes)]
	}
	for _, witness := range check.Witnesses {
		raw, err := p.command(ctx, reader, "127.0.0.1", cluster, "EVAL_RO", cacheAOFReadWitness, "1", witness.Key)
		if err != nil {
			return err
		}
		expected := witness.Type + "\n" + witness.DumpSHA1 + "\n" + strconv.FormatInt(witness.ExpiryMS, 10)
		if raw != expected {
			return errors.New("cache AOF data witness does not match approval")
		}
	}
	return nil
}
