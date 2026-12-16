package delivery

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const cacheClusterSlots = 16384

var ErrCacheAOFProfileMismatch = errors.New("cache AOF profile does not match approval")
var cacheDumpDigest = regexp.MustCompile(`^[a-f0-9]{40}$`)
var cacheKeyType = regexp.MustCompile(`^(string|list|set|zset|hash|stream)$`)

type CacheAOFApprovalProfile struct {
	CacheAOFRestoreProfile
	Name            string                      `json:"name"`
	DockerBinary    string                      `json:"docker_binary"`
	EngineSocket    string                      `json:"engine_socket"`
	EngineID        string                      `json:"engine_id"`
	NetworkID       string                      `json:"network_id,omitempty"`
	ReportDirectory string                      `json:"report_directory"`
	WindowStart     time.Time                   `json:"window_start"`
	WindowEnd       time.Time                   `json:"window_end"`
	FailureAt       time.Time                   `json:"failure_at"`
	MaxRPOMS        *int64                      `json:"max_rpo_ms"`
	MaxRTOMS        int64                       `json:"max_rto_ms"`
	Checks          map[string]CacheAOFReadBack `json:"checks"`
	ConsoleRecovery bool                        `json:"console_recovery,omitempty"`
}

type CacheAOFReadBack struct {
	Keys      *int64            `json:"keys"`
	Witnesses []CacheAOFWitness `json:"witnesses"`
}

type CacheAOFWitness struct {
	Key      string `json:"key"`
	Type     string `json:"type"`
	DumpSHA1 string `json:"dump_sha1"`
	ExpiryMS int64  `json:"expiry_ms"`
}

type CacheAOFShardSummary struct {
	Name     string `json:"name"`
	Artifact string `json:"artifact"`
	Slots    int    `json:"slots"`
}

type CacheAOFApproval struct {
	Name              string                 `json:"name"`
	RecoveryPoint     string                 `json:"recovery_point"`
	Engine            string                 `json:"engine"`
	Network           string                 `json:"network,omitempty"`
	BindingSHA256     string                 `json:"binding_sha256"`
	ManifestSHA256    string                 `json:"manifest_sha256"`
	WindowStart       time.Time              `json:"window_start"`
	WindowEnd         time.Time              `json:"window_end"`
	FailureAt         time.Time              `json:"failure_at"`
	MaxRPOMS          int64                  `json:"max_rpo_ms"`
	MaxRTOMS          int64                  `json:"max_rto_ms"`
	Shards            []CacheAOFShardSummary `json:"shards"`
	CatalogGeneration string                 `json:"catalog_generation,omitempty"`
}

func (p CacheAOFApproval) Valid() bool {
	if !namePattern.MatchString(p.Name) || len(p.Name) > 32 || !namePattern.MatchString(p.RecoveryPoint) ||
		(p.Engine != "redis" && p.Engine != "valkey") || !hexDigestPattern.MatchString(p.BindingSHA256) ||
		!hexDigestPattern.MatchString(p.ManifestSHA256) || p.WindowStart.IsZero() || !p.WindowEnd.After(p.WindowStart) ||
		p.WindowEnd.Sub(p.WindowStart) > 24*time.Hour || p.FailureAt.Before(p.WindowEnd) || p.MaxRPOMS < 0 || p.MaxRTOMS <= 0 ||
		len(p.Shards) == 0 || len(p.Shards) > 32 || p.Network != "" && !shortDigest(p.Network) ||
		p.CatalogGeneration != "" && p.CatalogGeneration != cacheAOFGeneration(p.BindingSHA256) {
		return false
	}
	if p.Network == "" {
		return len(p.Shards) == 1 && validCacheAOFShardSummary(p.Shards[0]) && p.Shards[0].Slots == 0
	}
	if len(p.Shards) < 3 {
		return false
	}
	var total int
	seen := make(map[string]bool, len(p.Shards))
	for _, s := range p.Shards {
		if !validCacheAOFShardSummary(s) || s.Slots <= 0 || s.Slots >= cacheClusterSlots || seen[s.Name] {
			return false
		}
		seen[s.Name] = true
		total += s.Slots
	}
	return total == cacheClusterSlots
}

func validCacheAOFShardSummary(s CacheAOFShardSummary) bool {
	return len(s.Name) <= 32 && namePattern.MatchString(s.Name) && shortDigest(s.Artifact)
}

func loadCacheAOFApproval(path string, requireArchives bool) (CacheAOFApprovalProfile, error) {
	var p CacheAOFApprovalProfile
	if err := DecodeFile(path, &p); err != nil {
		return p, err
	}
	if !namePattern.MatchString(p.Name) || len(p.Name) > 32 || !safeAbsolute(p.DockerBinary) || !safeAbsolute(p.EngineSocket) ||
		!identifier(p.EngineID) || !canonicalPrivateRecoveryDir(p.ReportDirectory) || !p.valid(filepath.Join(p.ReportDirectory, "artifacts"), requireArchives) ||
		len(p.Checks) != len(p.Shards) || p.MaxRPOMS == nil || p.FailureAt.After(time.Now()) {
		return p, errCacheAOFRestore
	}
	cluster := p.NetworkID != ""
	if cluster && (!hexDigestPattern.MatchString(p.NetworkID) || len(p.Shards) < 3 || len(p.Shards[0].Slots) == 0) ||
		!cluster && (len(p.Shards) != 1 || len(p.Shards[0].Slots) != 0) {
		return p, errCacheAOFRestore
	}
	for _, shard := range p.Shards {
		if len(shard.Name) > 32 || !p.Checks[shard.Name].valid(shard) {
			return p, fmt.Errorf("invalid cache AOF witness configuration for %s: %w", shard.Name, errCacheAOFRestore)
		}
	}
	p.WindowStart, p.WindowEnd, p.FailureAt = p.WindowStart.UTC(), p.WindowEnd.UTC(), p.FailureAt.UTC()
	return p, nil
}

func (c CacheAOFReadBack) valid(shard CacheAOFShard) bool {
	if c.Keys == nil || *c.Keys < int64(len(c.Witnesses)) || len(c.Witnesses) > 16 || *c.Keys > 0 && len(c.Witnesses) == 0 {
		return false
	}
	seen := make(map[string]bool, len(c.Witnesses))
	for _, w := range c.Witnesses {
		if len(w.Key) == 0 || len(w.Key) > 256 || strings.ContainsRune(w.Key, 0) || seen[w.Key] || !cacheKeyType.MatchString(w.Type) ||
			!cacheDumpDigest.MatchString(w.DumpSHA1) || w.ExpiryMS != -1 && w.ExpiryMS <= 0 ||
			len(shard.Slots) != 0 && !slotInRanges(cacheKeySlot(w.Key), shard.Slots) {
			return false
		}
		seen[w.Key] = true
	}
	return true
}

func slotInRanges(slot int, ranges []CacheSlotRange) bool {
	for _, r := range ranges {
		if slot >= r.First && slot <= r.Last {
			return true
		}
	}
	return false
}

func cacheKeySlot(key string) int {
	if _, suffix, ok := strings.Cut(key, "{"); ok {
		if tag, _, ok := strings.Cut(suffix, "}"); ok && tag != "" {
			key = tag
		}
	}
	var crc uint16
	for i := range len(key) {
		crc ^= uint16(key[i]) << 8
		for range 8 {
			if crc&0x8000 == 0 {
				crc <<= 1
			} else {
				crc = crc<<1 ^ 0x1021
			}
		}
	}
	return int(crc % cacheClusterSlots)
}

func (p CacheAOFApprovalProfile) approval() (CacheAOFApproval, error) {
	enrolled := p.ConsoleRecovery
	p.ConsoleRecovery = false
	private, err := json.Marshal(p)
	if err != nil {
		return CacheAOFApproval{}, err
	}
	plan := CacheAOFApproval{Name: p.Name, RecoveryPoint: p.RecoveryPoint, Engine: p.Engine, BindingSHA256: sum(private),
		WindowStart: p.WindowStart, WindowEnd: p.WindowEnd, FailureAt: p.FailureAt, MaxRPOMS: *p.MaxRPOMS, MaxRTOMS: p.MaxRTOMS}
	if enrolled {
		plan.CatalogGeneration = cacheAOFGeneration(plan.BindingSHA256)
	}
	if p.NetworkID != "" {
		plan.Network = p.NetworkID[:12]
	}
	var manifests strings.Builder
	for _, shard := range p.Shards {
		pins, err := json.Marshal(shard.Files)
		if err != nil {
			return CacheAOFApproval{}, err
		}
		fingerprint := sum(append([]byte(shard.ManifestSHA256), pins...))
		manifests.WriteString(fingerprint)
		preview := CacheAOFShardSummary{Name: shard.Name, Artifact: fingerprint[:12]}
		for _, span := range shard.Slots {
			preview.Slots += span.Last - span.First + 1
		}
		plan.Shards = append(plan.Shards, preview)
	}
	plan.ManifestSHA256 = sum([]byte(manifests.String()))
	if !plan.Valid() {
		return CacheAOFApproval{}, errCacheAOFRestore
	}
	return plan, nil
}
