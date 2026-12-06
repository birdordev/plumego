package commands

import (
	"strconv"

	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

type releasePlanRule struct {
	Provider, Account string
	operations.RolloutRule
}

func (r releasePlanRule) issue(code, caseName string) releaseRolloutIssue {
	return releaseRolloutIssue{Code: code, Case: caseName, Provider: r.Provider, Account: r.Account,
		Region: r.Region, Action: r.Action, CopyDirection: r.CopyDirection, PeerAccount: r.PeerAccount, PeerRegion: r.PeerRegion}
}

type releasePlannedScope struct {
	rule     releasePlanRule
	caseName string
	kind     provider.Kind
}

type releaseRolloutPlan struct {
	approved map[releasePlanRule]bool
	cases    []releasePlannedScope
}

func buildReleaseRolloutPlan(cases []operationReleaseCase) releaseRolloutPlan {
	plan := releaseRolloutPlan{approved: make(map[releasePlanRule]bool)}
	for _, c := range cases {
		if c.ExpectedStatus != "succeeded" {
			continue
		}
		if !provider.SupportsWorkloadOperations(c.Provider) {
			continue
		}
		destination := releasePlanRule{Provider: c.Provider, Account: c.Account,
			RolloutRule: operations.RolloutRule{Region: c.Region, Action: c.Action}}
		kind := c.ExpectedResourceKind
		if c.Target != nil {
			kind = c.Target.ResourceKind
		}
		if c.WorkloadRestart != nil || c.CronJobSuspension != nil || c.NodeDrain != nil || c.NodeScheduling != nil {
			kind = provider.KubernetesCluster
		}
		if c.Action == "copy-image" {
			kind = provider.Image
			destination.CopyDirection, destination.PeerAccount, destination.PeerRegion = "destination", c.SourceAccount, c.SourceRegion
			source := releasePlanRule{Provider: c.Provider, Account: c.SourceAccount,
				RolloutRule: operations.RolloutRule{Region: c.SourceRegion, Action: c.Action,
					CopyDirection: "source", PeerAccount: c.Account, PeerRegion: c.Region}}
			plan.approved[source] = true
			plan.cases = append(plan.cases, releasePlannedScope{rule: source, caseName: c.Name, kind: kind})
		}
		plan.approved[destination] = true
		plan.cases = append(plan.cases, releasePlannedScope{rule: destination, caseName: c.Name, kind: kind})
	}
	return plan
}

func (p releaseRolloutPlan) compare(snapshot *operations.ProjectRolloutSnapshot, report *releaseRolloutCoverage) {
	report.Accounts = len(snapshot.Accounts)
	report.AccountRevisions = make(map[string]string, report.Accounts)
	report.CredentialRevisions = make(map[string]string, report.Accounts)
	enabled := make(map[releasePlanRule]bool)
	for _, account := range snapshot.Accounts {
		report.AccountRevisions[account.Account] = strconv.FormatInt(account.Revision, 10)
		report.CredentialRevisions[account.Account] = strconv.FormatInt(account.CredentialRevision, 10)
		if account.Revision == 0 {
			report.Issues = append(report.Issues, releaseRolloutIssue{Code: "rollout_allowlist_missing", Account: account.Account, Provider: account.Provider})
		}
		report.EnabledRules += len(account.Rules)
		for _, rule := range account.Rules {
			key := releasePlanRule{Provider: account.Provider, Account: account.Account, RolloutRule: rule}
			enabled[key] = true
			if !p.approved[key] {
				report.Issues = append(report.Issues, key.issue("rollout_rule_unplanned", ""))
			}
		}
	}
	p.appendMissingRules(enabled, report)
}

func (p releaseRolloutPlan) appendMissingRules(enabled map[releasePlanRule]bool, report *releaseRolloutCoverage) {
	for _, planned := range p.cases {
		if !enabled[planned.rule] {
			report.Issues = append(report.Issues, planned.rule.issue("rollout_rule_not_enabled", planned.caseName))
		}
	}
}
