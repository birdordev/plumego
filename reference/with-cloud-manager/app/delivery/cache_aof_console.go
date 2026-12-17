package delivery

import (
	"context"
	"errors"
)

var errCacheAOFEnrollment = errors.New("cache AOF recovery enrollment changed")

type CacheAOFRecoveryTarget struct {
	Name          string `json:"name"`
	Engine        string `json:"engine"`
	RecoveryPoint string `json:"recovery_point"`
	Shards        int    `json:"shards"`
	Generation    string `json:"generation"`
}

func (t CacheAOFRecoveryTarget) ConsoleKey() string {
	return sum([]byte("cache-aof-target-v1\x00" + t.Name))
}

func (t CacheAOFRecoveryTarget) Valid() bool {
	return len(t.Name) <= 32 && namePattern.MatchString(t.Name) && namePattern.MatchString(t.RecoveryPoint) &&
		(t.Engine == "redis" || t.Engine == "valkey") && (t.Shards == 1 || t.Shards >= 3 && t.Shards <= 32) &&
		hexDigestPattern.MatchString(t.Generation)
}

func cacheAOFGeneration(binding string) string {
	return sum([]byte("cache-aof-catalog-v1\x00" + binding))
}

func (p CacheAOFApproval) ConsoleTarget() CacheAOFRecoveryTarget {
	return CacheAOFRecoveryTarget{Name: p.Name, Engine: p.Engine, RecoveryPoint: p.RecoveryPoint,
		Shards: len(p.Shards), Generation: p.CatalogGeneration}
}

func DescribeCacheAOFRecovery(file string) (*CacheAOFRecoveryTarget, error) {
	p, err := loadCacheAOFApproval(file)
	if err != nil || !p.ConsoleRecovery {
		return nil, err
	}
	plan, err := p.approval()
	if err != nil {
		return nil, err
	}
	target := plan.ConsoleTarget()
	return &target, nil
}

func PrepareConsoleCacheAOFRestore(ctx context.Context, file string) (CacheAOFApproval, error) {
	return prepareCacheAOFRestore(ctx, file, true)
}

func prepareCacheAOFRestore(ctx context.Context, file string, console bool) (CacheAOFApproval, error) {
	p, err := loadCacheAOFApproval(file)
	if console && (err != nil || !p.ConsoleRecovery) {
		return CacheAOFApproval{}, errors.Join(errCacheAOFEnrollment, err)
	}
	if err != nil {
		return CacheAOFApproval{}, err
	}
	plan, err := p.approval()
	if err != nil {
		return plan, err
	}
	nodes, err := p.preflight(ctx, plan.BindingSHA256)
	if err != nil {
		return plan, restorePhase("destination", err)
	}
	if _, err := p.readArtifacts(ctx, "", p.pendingShards(nodes)); err != nil {
		return plan, restorePhase("artifact", err)
	}
	if console {
		return plan, checkCacheAOFEnrollment(file, plan.ConsoleTarget())
	}
	return plan, ctx.Err()
}

func checkCacheAOFEnrollment(file string, expected CacheAOFRecoveryTarget) error {
	current, err := DescribeCacheAOFRecovery(file)
	if err != nil || current == nil || *current != expected {
		return errors.Join(errCacheAOFEnrollment, err)
	}
	return nil
}
