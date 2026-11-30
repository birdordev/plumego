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
	"with-cloud-manager/internal/operations"
)

type releaseRolloutCoverage struct {
	AsOf                *time.Time            `json:"as_of,omitempty"`
	Accounts            int                   `json:"accounts"`
	EnabledRules        int                   `json:"enabled_rules"`
	AccountRevisions    map[string]string     `json:"account_revisions,omitempty"`
	CredentialRevisions map[string]string     `json:"credential_revisions,omitempty"`
	Issues              []releaseRolloutIssue `json:"issues"`
	Passed              bool                  `json:"passed"`
}

type releaseRolloutIssue struct {
	Code          string `json:"code"`
	Account       string `json:"account,omitempty"`
	Provider      string `json:"provider,omitempty"`
	Region        string `json:"region,omitempty"`
	Action        string `json:"action,omitempty"`
	CopyDirection string `json:"copy_direction,omitempty"`
	PeerAccount   string `json:"peer_account,omitempty"`
	PeerRegion    string `json:"peer_region,omitempty"`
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
	var snapshot operations.ProjectRolloutSnapshot
	plan := projecthttp.Request{Target: project.JoinPath(operationhttp.ProjectRolloutPath), Method: http.MethodGet,
		Status: http.StatusOK, ResponseLimit: operationhttp.ProjectRolloutResponseLimit}
	if !readReleaseRequest(ctx, plan, token, transport, &snapshot) ||
		snapshot.Tenant != policy.Tenant || snapshot.Project != policy.Project || snapshot.AsOf.Before(policy.Until) || snapshot.Validate() != nil {
		return nil
	}
	return &snapshot
}

func verifyReleaseRollout(snapshot *operations.ProjectRolloutSnapshot, verified map[[4]string][]operations.RolloutVersion,
	copies map[releaseCopyPair][]operations.OperationRolloutBinding) *releaseRolloutCoverage {
	result := &releaseRolloutCoverage{Issues: []releaseRolloutIssue{}}
	if snapshot == nil {
		result.Issues = append(result.Issues, releaseRolloutIssue{Code: "rollout_snapshot_unverified"})
		return result
	}
	result.AsOf = &snapshot.AsOf
	result.Accounts = len(snapshot.Accounts)
	result.AccountRevisions = make(map[string]string, len(snapshot.Accounts))
	result.CredentialRevisions = make(map[string]string, len(snapshot.Accounts))
	accounts := make(map[string]operations.AccountRollout, len(snapshot.Accounts))
	for _, account := range snapshot.Accounts {
		accounts[account.Account] = account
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
			var issue string
			if rule.Action == "copy-image" {
				issue = releaseCopyRuleIssue(account, rule, accounts, copies)
			} else {
				versions := verified[[4]string{account.Provider, account.Account, rule.Region, rule.Action}]
				switch {
				case len(versions) == 0:
					issue = "rollout_scope_unverified"
				case !slices.Contains(versions, account.Version()):
					issue = "rollout_revision_unverified"
				}
			}
			if issue != "" {
				result.Issues = append(result.Issues, releaseRolloutIssue{Code: issue, Account: account.Account,
					Provider: account.Provider, Region: rule.Region, Action: rule.Action, CopyDirection: rule.CopyDirection,
					PeerAccount: rule.PeerAccount, PeerRegion: rule.PeerRegion})
			}
		}
	}
	result.Passed = len(result.Issues) == 0
	return result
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
