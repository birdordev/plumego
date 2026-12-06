package commands

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	operationhttp "with-cloud-manager/app/handlers/operations"
	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

type releaseRolloutCoverage struct {
	AsOf                *time.Time                       `json:"as_of,omitempty"`
	Accounts            int                              `json:"accounts"`
	EnabledRules        int                              `json:"enabled_rules"`
	AccountRevisions    map[string]string                `json:"account_revisions,omitempty"`
	CredentialRevisions map[string]string                `json:"credential_revisions,omitempty"`
	Recovery            *dbschema.OperationRecoveryState `json:"recovery,omitempty"`
	Issues              []releaseRolloutIssue            `json:"issues"`
	ExactRulesRequired  bool                             `json:"exact_rules_required,omitempty"`
	Passed              bool                             `json:"passed"`
}

type releaseRolloutIssue struct {
	Code          string        `json:"code"`
	Case          string        `json:"case,omitempty"`
	Account       string        `json:"account,omitempty"`
	Provider      string        `json:"provider,omitempty"`
	Region        string        `json:"region,omitempty"`
	Action        string        `json:"action,omitempty"`
	Kind          provider.Kind `json:"kind,omitempty"`
	CopyDirection string        `json:"copy_direction,omitempty"`
	PeerAccount   string        `json:"peer_account,omitempty"`
	PeerRegion    string        `json:"peer_region,omitempty"`
}

type releaseRolloutProof struct {
	version operations.RolloutVersion
	kind    provider.Kind
}

type releaseResizePair struct {
	native, audit []string
}

func releaseResizePairs(cases []operationReleaseCase) map[[4]string][]releaseResizePair {
	type group struct {
		scope                               [4]string
		apiVersion, currentType, targetType string
	}
	indices := make(map[group]int)
	pairs := make(map[[4]string][]releaseResizePair)
	for _, c := range cases {
		resize := c.InstanceResize
		if resize == nil {
			continue
		}
		key := group{c.scope(), c.ProviderAPIVersion, resize.CurrentType, resize.TargetType}
		scoped := pairs[key.scope]
		index, exists := indices[key]
		if !exists {
			index = len(scoped)
			indices[key] = index
			scoped = append(scoped, releaseResizePair{})
			pairs[key.scope] = scoped
		}
		switch resize.ReceiptSource {
		case "native":
			scoped[index].native = append(scoped[index].native, c.Name)
		case "audit":
			scoped[index].audit = append(scoped[index].audit, c.Name)
		}
	}
	return pairs
}

func completeReleaseResizePairs(cases []operationReleaseCase) bool {
	for _, scoped := range releaseResizePairs(cases) {
		for _, pair := range scoped {
			if len(pair.native) == 0 || len(pair.audit) == 0 {
				return false
			}
		}
	}
	return true
}

type releaseCopyPair struct {
	Provider, SourceAccount, SourceRegion, DestinationAccount, DestinationRegion string
}

func validReleaseRolloutSource(policy operationReleasePolicy, c operationReleaseCase) bool {
	if !policy.RequireRolloutCoverage || c.Action != "copy-image" || c.ExpectedStatus != "succeeded" {
		return c.SourceAccount == "" && c.SourceRegion == ""
	}
	source := operations.BacklogFilter{Account: c.SourceAccount, Region: c.SourceRegion}
	return source.Account != "" && source.Region != "" && source.Region != c.Region && source.Valid()
}

func readReleaseRollout(ctx context.Context, project *url.URL, policy operationReleasePolicy, token string,
	transport http.RoundTripper) *operations.ProjectRolloutSnapshot {
	started := time.Now().UTC()
	snapshot := readBoundReleaseRollout(ctx, project, policy, token, transport)
	if snapshot == nil || snapshot.AsOf.Before(policy.Until) {
		return nil
	}
	if policy.RequireExactRolloutCoverage &&
		(snapshot.AsOf.Before(started.Add(-releasePlanMaxClockSkew)) || snapshot.AsOf.After(time.Now().UTC().Add(releasePlanMaxClockSkew))) {
		return nil
	}
	return snapshot
}

func readBoundReleaseRollout(ctx context.Context, project *url.URL, policy operationReleasePolicy, token string,
	transport http.RoundTripper) *operations.ProjectRolloutSnapshot {
	var snapshot operations.ProjectRolloutSnapshot
	plan := projecthttp.Request{Target: project.JoinPath(operationhttp.ProjectRolloutPath), Method: http.MethodGet,
		Status: http.StatusOK, ResponseLimit: operationhttp.ProjectRolloutResponseLimit}
	if !readReleaseRequest(ctx, plan, token, transport, &snapshot) ||
		snapshot.Tenant != policy.Tenant || snapshot.Project != policy.Project || snapshot.Validate() != nil {
		return nil
	}
	return &snapshot
}

func sameReleaseRollout(first, latest *operations.ProjectRolloutSnapshot) bool {
	if latest.AsOf.Before(first.AsOf) || !first.Recovery.Equal(*latest.Recovery) ||
		!first.RecoveryFrozenAt.Equal(latest.RecoveryFrozenAt) || !first.RecoveryCutoffAt.Equal(latest.RecoveryCutoffAt) ||
		first.ThawProofSHA256 != latest.ThawProofSHA256 || len(first.Accounts) != len(latest.Accounts) {
		return false
	}
	accounts := make(map[string]operations.AccountRollout, len(latest.Accounts))
	for _, account := range latest.Accounts {
		accounts[account.Account] = account
	}
	for _, account := range first.Accounts {
		current, found := accounts[account.Account]
		if !found || current.Provider != account.Provider || current.Shared != account.Shared || current.Version() != account.Version() ||
			current.BindingFingerprint != account.BindingFingerprint || !slices.Equal(current.Rules, account.Rules) {
			return false
		}
	}
	return true
}

func verifyReleaseRollout(snapshot *operations.ProjectRolloutSnapshot, cases []operationReleaseCase,
	operationsByCase map[string]releaseVerifiedOperation, preflight map[releasePreflightScope]bool, exact bool) *releaseRolloutCoverage {
	result := &releaseRolloutCoverage{Issues: []releaseRolloutIssue{}, ExactRulesRequired: exact}
	if snapshot == nil {
		result.Issues = append(result.Issues, releaseRolloutIssue{Code: "rollout_snapshot_unverified"})
		return result
	}
	result.AsOf = &snapshot.AsOf
	result.Accounts = len(snapshot.Accounts)
	result.Recovery = snapshot.Recovery
	if snapshot.Recovery.Frozen {
		result.Issues = append(result.Issues, releaseRolloutIssue{Code: "rollout_recovery_frozen"})
		return result
	}
	verified, copies := releaseRolloutProofs(cases, operationsByCase, snapshot.Recovery.ThawedAt)
	resizePairs := releaseResizePairs(cases)
	result.AccountRevisions = make(map[string]string, len(snapshot.Accounts))
	result.CredentialRevisions = make(map[string]string, len(snapshot.Accounts))
	accounts := make(map[string]operations.AccountRollout, len(snapshot.Accounts))
	for _, account := range snapshot.Accounts {
		accounts[account.Account] = account
	}
	var enabled map[releasePlanRule]bool
	if exact {
		enabled = make(map[releasePlanRule]bool)
	}
	for _, account := range snapshot.Accounts {
		result.AccountRevisions[account.Account] = strconv.FormatInt(account.Revision, 10)
		result.CredentialRevisions[account.Account] = strconv.FormatInt(account.CredentialRevision, 10)
		result.EnabledRules += len(account.Rules)
		if account.Revision == 0 {
			result.Issues = append(result.Issues, releaseRolloutIssue{Code: "rollout_allowlist_missing", Account: account.Account, Provider: account.Provider})
			continue
		}
		for _, rule := range account.Rules {
			if exact {
				enabled[releasePlanRule{Provider: account.Provider, Account: account.Account, RolloutRule: rule}] = true
			}
			scope := releaseRolloutIssue{Account: account.Account, Provider: account.Provider, Region: rule.Region, Action: rule.Action,
				CopyDirection: rule.CopyDirection, PeerAccount: rule.PeerAccount, PeerRegion: rule.PeerRegion}
			var issue string
			var kinds []provider.Kind
			if rule.Action == "copy-image" {
				issue = releaseCopyRuleIssue(account, rule, accounts, copies)
				kinds = []provider.Kind{provider.Image}
			} else {
				proofs := verified[[4]string{account.Provider, account.Account, rule.Region, rule.Action}]
				for _, proof := range proofs {
					if proof.version == account.Version() && !slices.Contains(kinds, proof.kind) {
						kinds = append(kinds, proof.kind)
					}
				}
				switch {
				case len(proofs) == 0:
					issue = "rollout_scope_unverified"
				case len(kinds) == 0:
					issue = "rollout_revision_unverified"
				}
			}
			if issue != "" {
				scope.Code = issue
				result.Issues = append(result.Issues, scope)
				continue
			}
			if rule.Action == "resize-instance" {
				pairs := resizePairs[[4]string{account.Provider, account.Account, rule.Region, rule.Action}]
				result.Issues = appendReleaseResizeProofIssues(result.Issues, scope, pairs, operationsByCase, account.Version(), snapshot.Recovery.ThawedAt)
			}
			if preflight != nil {
				result.Issues = appendReleaseRolloutPreflightIssues(result.Issues, scope, kinds, preflight)
			}
		}
	}
	if exact {
		buildReleaseRolloutPlan(cases).appendMissingRules(enabled, result)
	}
	result.Passed = len(result.Issues) == 0
	return result
}

func appendReleaseResizeProofIssues(issues []releaseRolloutIssue, scope releaseRolloutIssue, pairs []releaseResizePair,
	verified map[string]releaseVerifiedOperation, version operations.RolloutVersion, thawedAt time.Time) []releaseRolloutIssue {
	matches := func(name string) bool {
		op, found := verified[name]
		return found && op.binding != nil && op.binding.Destination == version &&
			(thawedAt.IsZero() || op.dispatchEvent.RecordedAt.After(thawedAt))
	}
	for _, pair := range pairs {
		for _, names := range [...][]string{pair.native, pair.audit} {
			if len(names) != 0 && !slices.ContainsFunc(names, matches) {
				missing := scope
				missing.Code, missing.Case = "rollout_resize_receipt_source_unverified", names[0]
				issues = append(issues, missing)
			}
		}
	}
	return issues
}

func releaseRolloutProofs(cases []operationReleaseCase, verified map[string]releaseVerifiedOperation, thawedAt time.Time) (
	map[[4]string][]releaseRolloutProof, map[releaseCopyPair][]operations.OperationRolloutBinding) {
	proofs := make(map[[4]string][]releaseRolloutProof)
	copies := make(map[releaseCopyPair][]operations.OperationRolloutBinding)
	for _, c := range cases {
		op, ok := verified[c.Name]
		if !ok || c.ExpectedStatus != "succeeded" || (!thawedAt.IsZero() && !op.dispatchEvent.RecordedAt.After(thawedAt)) {
			continue
		}
		var binding operations.OperationRolloutBinding
		if op.binding != nil {
			binding = *op.binding
		}
		if c.SourceAccount != "" {
			pair := releaseCopyPair{c.Provider, c.SourceAccount, c.SourceRegion, c.Account, c.Region}
			copies[pair] = append(copies[pair], binding)
		} else {
			scope := c.scope()
			proofs[scope] = append(proofs[scope], releaseRolloutProof{version: binding.Destination, kind: op.operation.ResourceKind})
		}
	}
	return proofs, copies
}

func appendReleaseRolloutPreflightIssues(issues []releaseRolloutIssue, scope releaseRolloutIssue, kinds []provider.Kind,
	verified map[releasePreflightScope]bool) []releaseRolloutIssue {
	for _, kind := range kinds {
		missing := scope
		switch {
		case !kind.Valid():
			missing.Code = "rollout_preflight_kind_unverified"
		case !verified[releasePreflightScope{scope.Provider, scope.Account, scope.Region, kind}]:
			missing.Code = "rollout_preflight_scope_unverified"
			missing.Kind = kind
		default:
			continue
		}
		issues = append(issues, missing)
	}
	return issues
}

func releaseCopyRuleIssue(account operations.AccountRollout, rule operations.RolloutRule, accounts map[string]operations.AccountRollout,
	verified map[releaseCopyPair][]operations.OperationRolloutBinding) string {
	if rule.CopyDirection == "" {
		return "rollout_copy_pair_missing"
	}
	pair := releaseCopyPair{account.Provider, account.Account, rule.Region, rule.PeerAccount, rule.PeerRegion}
	if rule.CopyDirection == "destination" {
		pair = releaseCopyPair{account.Provider, rule.PeerAccount, rule.PeerRegion, account.Account, rule.Region}
	}
	versions := verified[pair]
	source, destination := accounts[pair.SourceAccount], accounts[pair.DestinationAccount]
	if len(versions) == 0 || source.Provider != pair.Provider || destination.Provider != pair.Provider ||
		!slices.Contains(source.Rules, operations.RolloutRule{Action: "copy-image", CopyDirection: "source", Region: pair.SourceRegion,
			PeerAccount: pair.DestinationAccount, PeerRegion: pair.DestinationRegion}) ||
		!slices.Contains(destination.Rules, operations.RolloutRule{Action: "copy-image", CopyDirection: "destination", Region: pair.DestinationRegion,
			PeerAccount: pair.SourceAccount, PeerRegion: pair.SourceRegion}) {
		return "rollout_copy_pair_unverified"
	}
	if !slices.Contains(versions, operations.OperationRolloutBinding{Destination: destination.Version(), Source: source.Version()}) {
		return "rollout_copy_revision_unverified"
	}
	return ""
}
