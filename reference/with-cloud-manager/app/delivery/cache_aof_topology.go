package delivery

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
)

const maxAOFClusterView = 256 << 10

var errAOFTopology = errors.New("inconsistent or incomplete cache AOF cluster views")

type aofClusterView struct {
	self    string
	primary map[string][]CacheSlotRange
	replica map[string]string
}

// 只将槽位写入恢复集，源节点的身份、地址和副本关系留在现场。
func captureAOFTopology(ctx context.Context, shards []CacheAOFShard, paths map[string]string) (map[string]string, error) {
	if paths == nil {
		return nil, nil
	}
	if len(shards) < 3 || len(shards) > 32 || len(shards) != len(paths) {
		return nil, errAOFTopology
	}
	var baseline aofClusterView
	seen := make(map[string]bool)
	hashes := make(map[string]string)
	for i := range shards {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		shard := &shards[i]
		path := paths[shard.Name]
		if path == "" || shard.Slots != nil || hashes[path] != "" {
			return nil, errAOFTopology
		}
		body, err := readPrivate(path, maxAOFClusterView)
		if err != nil {
			return nil, err
		}
		view, err := parseAOFClusterView(string(body))
		if err != nil {
			return nil, err
		}
		if seen[view.self] || len(view.primary) != len(shards) {
			return nil, errAOFTopology
		}
		if i == 0 {
			baseline = view
		} else if !maps.Equal(view.replica, baseline.replica) || !maps.EqualFunc(view.primary, baseline.primary, slices.Equal[[]CacheSlotRange]) {
			return nil, errAOFTopology
		}
		seen[view.self] = true
		hashes[path] = sum(body)
		shard.Slots = view.primary[view.self]
	}
	if !cacheAOFCoversSlots(shards) {
		return nil, errAOFTopology
	}
	return hashes, nil
}

func parseAOFClusterView(raw string) (aofClusterView, error) {
	var view aofClusterView
	view.replica = make(map[string]string)
	view.primary = make(map[string][]CacheSlotRange)
	var masters []string
	for row := range strings.SplitSeq(strings.TrimSpace(raw), "\n") {
		fields := strings.Fields(row)
		if len(fields) < 8 || !cacheDumpDigest.MatchString(fields[0]) || fields[7] != "connected" {
			return view, errAOFTopology
		}
		id := fields[0]
		switch fields[2] {
		case "slave", "replica":
			if len(fields) != 8 || view.replica[id] != "" || !cacheDumpDigest.MatchString(fields[3]) {
				return view, errAOFTopology
			}
			view.replica[id] = fields[3]
		case "myself,master", "master,myself", "master":
			if fields[3] != "-" || len(fields) < 9 || len(fields) > 8+128 {
				return view, errAOFTopology
			}
			masters = append(masters, row)
		default:
			return view, errAOFTopology
		}
	}
	owners, err := parseCacheSlotOwners(strings.Join(masters, "\n"))
	if err != nil {
		return view, errors.Join(errAOFTopology, err)
	}
	for _, owner := range owners {
		if owner.self {
			if view.self != "" {
				return view, errAOFTopology
			}
			view.self = owner.id
		}
		slices.SortFunc(owner.slots, func(a, b CacheSlotRange) int { return a.First - b.First })
		view.primary[owner.id] = owner.slots
	}
	if view.self == "" {
		return view, errAOFTopology
	}
	for id, parent := range view.replica {
		if view.primary[id] != nil || view.primary[parent] == nil {
			return view, errAOFTopology
		}
	}
	return view, nil
}
