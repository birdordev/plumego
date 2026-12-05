package commands

import (
	"maps"
	"slices"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

type releasePreflightInventoryReads struct {
	read     func([]string, time.Time) *identity.ProjectAccountBindingEvidence
	accounts map[string]identity.CloudAccountBindingEvidence
	recovery dbschema.OperationRecoveryState
	asOf     time.Time
	changed  bool
}

func (r *releasePreflightInventoryReads) observe(accounts []string, minimum time.Time) *identity.ProjectAccountBindingEvidence {
	snapshot := r.read(accounts, minimum)
	if snapshot == nil {
		return nil
	}
	if r.accounts == nil {
		r.accounts = make(map[string]identity.CloudAccountBindingEvidence)
		r.recovery = *snapshot.Recovery
	}
	if !r.recovery.Equal(*snapshot.Recovery) {
		r.changed = true
	}
	for _, account := range snapshot.Accounts {
		if previous, seen := r.accounts[account.Account]; seen && previous != account {
			r.changed = true
		}
		r.accounts[account.Account] = account
	}
	if snapshot.AsOf.After(r.asOf) {
		r.asOf = snapshot.AsOf
	}
	return snapshot
}

func (r *releasePreflightInventoryReads) recheck(rollout *operations.ProjectRolloutSnapshot) string {
	const (
		changed    = "cloud_preflight_binding_snapshot_changed"
		unverified = "cloud_preflight_binding_snapshot_unverified"
	)
	if len(r.accounts) == 0 {
		return ""
	}
	minimum := r.asOf
	if rollout != nil {
		if rollout.Recovery == nil {
			return unverified
		}
		if !r.recovery.Equal(*rollout.Recovery) {
			return changed
		}
		if rollout.AsOf.After(minimum) {
			minimum = rollout.AsOf
		}
	}
	if r.changed {
		return changed
	}
	for accounts := range slices.Chunk(slices.Sorted(maps.Keys(r.accounts)), identity.CloudAccountBindingLimit) {
		snapshot := r.read(accounts, minimum)
		if snapshot == nil {
			return unverified
		}
		if !r.recovery.Equal(*snapshot.Recovery) {
			return changed
		}
		for _, account := range snapshot.Accounts {
			if r.accounts[account.Account] != account {
				return changed
			}
		}
		minimum = snapshot.AsOf
	}
	return ""
}
