package commands

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
)

const releasePlanMaxClockSkew = 30 * time.Second

type operationReleasePlanReport struct {
	releaseRolloutCoverage
	From                time.Time `json:"from"`
	Until               time.Time `json:"until"`
	Revision            string    `json:"revision"`
	Environment         string    `json:"environment"`
	Tenant              string    `json:"tenant"`
	Project             string    `json:"project"`
	PolicySHA256        string    `json:"policy_sha256"`
	PlannedRules        int       `json:"planned_rules"`
	Version             int       `json:"version"`
	APIRevisionVerified bool      `json:"api_revision_verified"`
}

func runOperationReleasePlanCheck(ctx context.Context, base *url.URL, args []string, token string,
	output io.Writer, transport http.RoundTripper) error {
	usage := errors.New(operationsUsage)
	if len(args) < 2 || !models.ValidRequestSegment(args[0]) || !models.ValidRequestSegment(args[1]) {
		return usage
	}
	flags := flag.NewFlagSet("operations check-release-plan", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	policyFile := flags.String("policy", "", "")
	if flags.Parse(args[2:]) != nil || flags.NArg() != 0 || *policyFile == "" {
		return usage
	}
	if !projecthttp.ValidToken(token) {
		return errors.New("a valid CLOUD_MANAGER_API_TOKEN is required")
	}
	raw, err := readReleaseFile(*policyFile, maxReleasePolicy)
	if err != nil {
		return err
	}
	policy, _, err := readOperationReleasePolicy(raw, base, args[0], args[1])
	if err != nil {
		return err
	}
	if !policy.RequireRolloutCoverage {
		return errors.New("release plan check requires strict rollout coverage")
	}
	report := checkOperationReleasePlan(ctx, base, policy, releaseSHA256(raw), token, transport)
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return err
	}
	if !report.Passed {
		return errors.New("operation release plan check did not pass")
	}
	return nil
}

func checkOperationReleasePlan(ctx context.Context, base *url.URL, policy operationReleasePolicy, digest, token string,
	transport http.RoundTripper) operationReleasePlanReport {
	report := operationReleasePlanReport{Version: 1, From: policy.From, Until: policy.Until, Revision: policy.Revision,
		Environment: policy.Environment, Tenant: policy.Tenant, Project: policy.Project, PolicySHA256: digest,
		releaseRolloutCoverage: releaseRolloutCoverage{Issues: []releaseRolloutIssue{}}}
	planned := buildReleaseRolloutPlan(policy.Cases)
	report.PlannedRules = len(planned.approved)
	started := time.Now().UTC()
	switch {
	case len(planned.approved) == 0:
		report.Issues = append(report.Issues, releaseRolloutIssue{Code: "release_plan_priority_scope_missing"})
		return report
	case !started.Before(policy.Until):
		report.Issues = append(report.Issues, releaseRolloutIssue{Code: "release_plan_window_closed"})
		return report
	}
	if transport == nil {
		transport = http.DefaultTransport
	}
	revision := &releaseRevisionTransport{next: transport, expected: policy.Revision}
	project := base.JoinPath("v1", "tenants", url.PathEscape(policy.Tenant), "projects", url.PathEscape(policy.Project))
	snapshot := readBoundReleaseRollout(ctx, project, policy, token, revision)
	report.APIRevisionVerified = revision.verified()
	if snapshot == nil {
		code := "rollout_snapshot_unverified"
		if revision.hasRejected() {
			code = "api_revision_unverified"
		}
		report.Issues = append(report.Issues, releaseRolloutIssue{Code: code})
		return report
	}
	report.AsOf, report.Recovery = &snapshot.AsOf, snapshot.Recovery
	observed := time.Now().UTC()
	switch {
	case !snapshot.AsOf.Before(policy.Until) || !observed.Before(policy.Until):
		report.Issues = append(report.Issues, releaseRolloutIssue{Code: "release_plan_window_closed"})
	case snapshot.AsOf.Before(started.Add(-releasePlanMaxClockSkew)) || snapshot.AsOf.After(observed.Add(releasePlanMaxClockSkew)):
		report.Issues = append(report.Issues, releaseRolloutIssue{Code: "rollout_snapshot_outside_read_window"})
	case snapshot.Recovery.Frozen:
		report.Issues = append(report.Issues, releaseRolloutIssue{Code: "rollout_recovery_frozen"})
	default:
		planned.compare(snapshot, &report.releaseRolloutCoverage)
	}
	report.Passed = len(report.Issues) == 0
	return report
}
