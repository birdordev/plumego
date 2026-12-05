package commands

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

const releasePlanMaxClockSkew = 30 * time.Second

type operationReleasePlanReport struct {
	releaseRolloutCoverage
	From                     time.Time                     `json:"from"`
	Until                    time.Time                     `json:"until"`
	Revision                 string                        `json:"revision"`
	Environment              string                        `json:"environment"`
	Tenant                   string                        `json:"tenant"`
	Project                  string                        `json:"project"`
	PolicySHA256             string                        `json:"policy_sha256"`
	PlannedRules             int                           `json:"planned_rules"`
	Version                  int                           `json:"version"`
	APIRevisionVerified      bool                          `json:"api_revision_verified"`
	RolloutPreflightVerified *bool                         `json:"rollout_preflight_verified,omitempty"`
	CloudPreflight           []releaseCloudPreflightResult `json:"cloud_preflight,omitempty"`
}

func runOperationReleasePlanCheck(ctx context.Context, base *url.URL, args []string, token string,
	output io.Writer, transport http.RoundTripper) (retErr error) {
	usage := errors.New(operationsUsage)
	if len(args) < 2 || !models.ValidRequestSegment(args[0]) || !models.ValidRequestSegment(args[1]) {
		return usage
	}
	flags := flag.NewFlagSet("operations check-release-plan", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	policyFile := flags.String("policy", "", "")
	indexFile := flags.String("preflight-index", "", "")
	archiveDir := flags.String("artifacts", "", "")
	if flags.Parse(args[2:]) != nil || flags.NArg() != 0 || *policyFile == "" || (*indexFile == "") != (*archiveDir == "") {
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
	digest := releaseSHA256(raw)
	var preflight *releasePlanPreflight
	if *indexFile != "" {
		batches, err := readReleasePlanPreflightIndex(*indexFile, digest, policy)
		if err != nil {
			return err
		}
		root, err := os.OpenRoot(*archiveDir)
		if err != nil {
			return errors.New("cannot open release preflight archive")
		}
		defer func() { retErr = errors.Join(retErr, root.Close()) }()
		preflight = &releasePlanPreflight{archive: releaseArchive{root: root}, batches: batches}
	}
	report := checkOperationReleasePlan(ctx, base, policy, digest, token, transport, preflight)
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return err
	}
	if !report.Passed {
		return errors.New("operation release plan check did not pass")
	}
	return nil
}

func checkOperationReleasePlan(ctx context.Context, base *url.URL, policy operationReleasePolicy, digest, token string,
	transport http.RoundTripper, preflight *releasePlanPreflight) operationReleasePlanReport {
	report := operationReleasePlanReport{Version: 1, From: policy.From, Until: policy.Until, Revision: policy.Revision,
		Environment: policy.Environment, Tenant: policy.Tenant, Project: policy.Project, PolicySHA256: digest,
		releaseRolloutCoverage: releaseRolloutCoverage{Issues: []releaseRolloutIssue{}}}
	planned := buildReleaseRolloutPlan(policy.Cases)
	report.PlannedRules = len(planned.approved)
	if preflight != nil {
		report.RolloutPreflightVerified = new(bool)
	}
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
	readRollout := func() *operations.ProjectRolloutSnapshot {
		return readBoundReleaseRollout(ctx, project, policy, token, revision)
	}
	snapshot := readRollout()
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
	issue := releasePlanSnapshotTimeIssue(snapshot.AsOf, started, policy.Until)
	switch {
	case issue != "":
		report.Issues = append(report.Issues, releaseRolloutIssue{Code: issue})
	case snapshot.Recovery.Frozen:
		report.Issues = append(report.Issues, releaseRolloutIssue{Code: "rollout_recovery_frozen"})
	default:
		planned.compare(snapshot, &report.releaseRolloutCoverage)
		if preflight != nil {
			inventoryReads := releasePreflightInventoryReads{
				read: func(accounts []string, minimum time.Time) *identity.ProjectAccountBindingEvidence {
					evidence := readReleasePreflightBindings(ctx, project, policy, token, revision, accounts, minimum)
					if evidence == nil || releasePlanSnapshotTimeIssue(evidence.AsOf, started, policy.Until) != "" {
						return nil
					}
					return evidence
				}}
			preflight.verify(policy, snapshot, planned, &report, inventoryReads.observe)
			if len(report.Issues) == 0 && *report.RolloutPreflightVerified {
				latest := readRollout()
				issue := recheckReleasePlanSnapshot(snapshot, latest, started, policy.Until, revision, &inventoryReads)
				if issue == "" {
					report.AsOf = &latest.AsOf
				} else {
					report.Issues = append(report.Issues, releaseRolloutIssue{Code: issue})
					*report.RolloutPreflightVerified = false
				}
			}
			report.APIRevisionVerified = revision.verified()
		}
	}
	report.Passed = len(report.Issues) == 0 && (report.RolloutPreflightVerified == nil || *report.RolloutPreflightVerified)
	return report
}

func releasePlanSnapshotTimeIssue(asOf, started, until time.Time) string {
	observed := time.Now().UTC()
	switch {
	case !asOf.Before(until) || !observed.Before(until):
		return "release_plan_window_closed"
	case asOf.Before(started.Add(-releasePlanMaxClockSkew)) || asOf.After(observed.Add(releasePlanMaxClockSkew)):
		return "rollout_snapshot_outside_read_window"
	default:
		return ""
	}
}

func recheckReleasePlanSnapshot(first, latest *operations.ProjectRolloutSnapshot, started, until time.Time,
	revision *releaseRevisionTransport, inventory *releasePreflightInventoryReads,
) string {
	if latest == nil {
		if revision.hasRejected() {
			return "api_revision_unverified"
		}
		return "rollout_snapshot_unverified"
	}
	if issue := releasePlanSnapshotTimeIssue(latest.AsOf, started, until); issue != "" {
		return issue
	}
	if !sameReleaseRollout(first, latest) {
		return "rollout_snapshot_changed"
	}
	issue := inventory.recheck(latest)
	if revision.hasRejected() {
		return "api_revision_unverified"
	}
	if !time.Now().Before(until) {
		return "release_plan_window_closed"
	}
	return issue
}
