package commands

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/handlers/accounts"
	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

type releasePreflightBindingReaders struct {
	rollout   func() *operations.ProjectRolloutSnapshot
	inventory func([]string, time.Time) *identity.ProjectAccountBindingEvidence
}

func (r releasePreflightBindingReaders) verify(manifest cloudPreflightManifest, binding *cloudPreflightProjectBinding,
	minimum time.Time, requireFingerprint bool,
) *dbschema.OperationRecoveryState {
	approvedAccounts := manifest.accounts()
	if binding == nil || binding.Tenant != manifest.Tenant || binding.Project != manifest.Project || len(binding.Revisions) != len(approvedAccounts) {
		return nil
	}
	for _, account := range approvedAccounts {
		if binding.Revisions[account] <= 0 {
			return nil
		}
	}
	inventoryAccounts := manifest.inventoryPreflightAccounts()
	requireFingerprint = requireFingerprint || len(inventoryAccounts) > 0
	rolloutAccounts, inventory := map[string]operations.AccountRollout{}, map[string]identity.CloudAccountBindingEvidence{}
	var recovery *dbschema.OperationRecoveryState
	if len(inventoryAccounts) < len(approvedAccounts) {
		snapshot := r.rollout()
		if snapshot == nil {
			return nil
		}
		if snapshot.AsOf.After(minimum) {
			minimum = snapshot.AsOf
		}
		recovery = snapshot.Recovery
		for _, account := range snapshot.Accounts {
			rolloutAccounts[account.Account] = account
			requireFingerprint = requireFingerprint || account.BindingFingerprint != ""
		}
	}
	if len(inventoryAccounts) > 0 {
		snapshot := r.inventory(inventoryAccounts, minimum)
		if snapshot == nil || snapshot.Recovery == nil || binding.Recovery == nil || !binding.Recovery.Equal(*snapshot.Recovery) ||
			(recovery != nil && !recovery.Equal(*snapshot.Recovery)) {
			return nil
		}
		recovery = snapshot.Recovery
		for _, account := range snapshot.Accounts {
			inventory[account.Account] = account
		}
	}
	for _, entry := range manifest.Cases {
		expected := identity.CloudAccountBinding{Provider: entry.Provider, RemoteIdentity: entry.ExpectedIdentity, CredentialRef: entry.CredentialRef}
		revision := binding.Revisions[entry.Account]
		if current, found := inventory[entry.Account]; found {
			if current.Provider != entry.Provider || current.CredentialRevision != revision || current.BindingFingerprint != expected.Fingerprint() ||
				(entry.requiresAccountOwnership() && !current.Owned) {
				return nil
			}
			continue
		}
		current := rolloutAccounts[entry.Account]
		if current.Provider != entry.Provider || current.CredentialRevision != revision ||
			(requireFingerprint && current.BindingFingerprint != expected.Fingerprint()) {
			return nil
		}
	}
	return recovery
}

func (m cloudPreflightManifest) inventoryPreflightAccounts() []string {
	inventory := make(map[string]struct{})
	for _, entry := range m.Cases {
		if !provider.SupportsWorkloadOperations(entry.Provider) || entry.hasSiteSnapshotProbes() {
			inventory[entry.Account] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(inventory))
}

func readReleasePreflightBindings(ctx context.Context, project *url.URL, policy operationReleasePolicy, token string,
	transport http.RoundTripper, requested []string, minimum time.Time,
) *identity.ProjectAccountBindingEvidence {
	target := project.JoinPath(accounts.PreflightBindingsPath)
	target.RawQuery = url.Values{"account": requested}.Encode()
	plan := projecthttp.Request{Target: target, Method: http.MethodGet, Status: http.StatusOK, ResponseLimit: accounts.PreflightBindingsResponseLimit}
	var result identity.ProjectAccountBindingEvidence
	if !readReleaseRequest(ctx, plan, token, transport, &result) || result.Tenant != policy.Tenant || result.Project != policy.Project ||
		result.AsOf.Before(minimum) || result.Recovery == nil || !result.Recovery.ValidAt(result.AsOf) || len(result.Accounts) != len(requested) {
		return nil
	}
	remaining := make(map[string]bool, len(requested))
	for _, account := range requested {
		remaining[account] = true
	}
	for _, current := range result.Accounts {
		if !remaining[current.Account] || (current.Mode != "read_only" && current.Mode != "write_enabled") ||
			current.CredentialRevision <= 0 || current.BindingFingerprint == "" {
			return nil
		}
		delete(remaining, current.Account)
	}
	return &result
}
