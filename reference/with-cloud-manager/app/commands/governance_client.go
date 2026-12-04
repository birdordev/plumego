package commands

import (
	"context"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/handlers/governance"
	operationhttp "with-cloud-manager/app/handlers/operations"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const governanceUsage = `usage: cloud-manager governance COMMAND TENANT PROJECT
       cloud-manager governance verify-project-isolation < isolation.json
  policy-get [REVISION]
  policy-create < policy.json
  policy-update REVISION < policy.json
  ticket-policy-get [REVISION]
  ticket-policy-create < policy.json
  ticket-policy-update REVISION < policy.json
  ticket-get OPERATION
  ticket-record OPERATION < evidence.json
  members [--after PRINCIPAL] [--limit COUNT]
  member-get PRINCIPAL
  member-set PRINCIPAL REVISION < member.json
  service-accounts [--after PRINCIPAL] [--limit COUNT]
  service-account-create < account.json
  service-credentials PRINCIPAL [--after CREDENTIAL] [--limit COUNT]
  service-credential-issue PRINCIPAL < credential-digest.json
  service-credential-revoke PRINCIPAL CREDENTIAL
  compliance KIND [--state STATE] [--account ACCOUNT] [--region REGION] [--cursor CURSOR] [--limit LIMIT]
  idle [--state STATE] [--account ACCOUNT] [--region REGION] [--cursor CURSOR] [--limit LIMIT]
  idle-resources [--kind volume|elastic-ip] [--account ACCOUNT] [--region REGION] [--cursor CURSOR] [--limit LIMIT]
  inventory-freshness [--scope site] [--provider PROVIDER] [--account ACCOUNT] [--state STATE] [--dispatch-state STATE] [--order next_at] [--window-seconds SECONDS] [--after CURSOR] [--limit LIMIT]
  {database-protection,cache-protection} [--provider PROVIDER] [--account ACCOUNT] [--region REGION] [--finding FINDING] [--window-seconds SECONDS] [--max-age-seconds SECONDS] [--after CURSOR] [--limit COUNT]
  bucket-protection [--provider PROVIDER] [--account ACCOUNT] [--location REGION] [--finding FINDING] [--window-seconds SECONDS] [--after CURSOR] [--limit LIMIT]
  inventory-sample {--expected-scopes COUNT|--scope-manifest < scopes.json} [--provider PROVIDER] [--account ACCOUNT] [--samples COUNT] [--interval DURATION] [--repeat-since TIME]
  verify-cluster-workloads < workload-scope.json
  verify-cluster-watch-isolation --dispatch-log PATH < watch-isolation.json
  verify-cluster-node-pools < node-pool-scope.json
  asset-capacity < workload.json
` + dispatchStatsUsage

func RunGovernanceClient(ctx context.Context, args []string, address, token string, input io.Reader, output io.Writer, transport http.RoundTripper) error {
	if len(args) > 0 && args[0] == "inventory-dispatch-stats" {
		return RunDispatchStats(ctx, args[1:], input, output)
	}
	if len(args) > 0 && args[0] == "asset-capacity" {
		return RunAssetCapacityClient(ctx, args[1:], address, token, "", input, output, transport)
	}
	usage := errors.New(governanceUsage)
	if len(args) < 3 || !models.ValidRequestSegment(args[1]) || !models.ValidRequestSegment(args[2]) {
		return usage
	}
	base, err := projecthttp.BaseURL(address)
	if err != nil {
		return err
	}
	project := base.JoinPath("v1", "tenants", url.PathEscape(args[1]), "projects", url.PathEscape(args[2]))
	target := project.JoinPath("governance")
	plan := projecthttp.Request{Target: target.JoinPath("tag-policy"), Method: http.MethodGet, Status: http.StatusOK}
	switch args[0] {
	case "service-accounts", "service-account-create", "service-credentials", "service-credential-issue", "service-credential-revoke":
		plan, err = projectServiceAccountRequest(project, args[0], args[3:], usage)
		if err != nil {
			return err
		}
	case "members", "member-get", "member-set":
		plan, err = projectMemberRequest(project, args[0], args[3:], usage)
		if err != nil {
			return err
		}
	case "policy-get", "ticket-policy-get":
		if args[0] == "ticket-policy-get" {
			plan.Target = target.JoinPath("ticket-policy")
		}
		if len(args) == 4 && validTagRevision(args[3]) {
			plan.Target.RawQuery = url.Values{"revision": {args[3]}}.Encode()
		} else if len(args) != 3 {
			return usage
		}
	case "policy-create", "ticket-policy-create":
		if len(args) != 3 {
			return usage
		}
		plan.Method, plan.Status, plan.InputLimit = http.MethodPost, http.StatusCreated, governance.TagPolicyInputLimit
		if args[0] == "ticket-policy-create" {
			plan.Target, plan.InputLimit = target.JoinPath("ticket-policy"), operationhttp.TicketPolicyInputLimit
		}
	case "policy-update", "ticket-policy-update":
		if len(args) != 4 || !validTagRevision(args[3]) {
			return usage
		}
		plan.Method, plan.Match, plan.InputLimit = http.MethodPut, strconv.Quote(args[3]), governance.TagPolicyInputLimit
		if args[0] == "ticket-policy-update" {
			plan.Target, plan.InputLimit = target.JoinPath("ticket-policy"), operationhttp.TicketPolicyInputLimit
		}
	case "ticket-get", "ticket-record":
		if len(args) != 4 || !models.ValidRequestSegment(args[3]) {
			return usage
		}
		plan.Target = target.JoinPath("change-tickets", url.PathEscape(args[3]))
		if args[0] == "ticket-record" {
			plan.Method, plan.InputLimit = http.MethodPost, operationhttp.TicketEvidenceInputLimit
		}
	case "compliance":
		if len(args) < 4 || !provider.Kind(args[3]).Valid() {
			return usage
		}
		query, ok := governanceReportOptions(args[4:], false, "compliant", "noncompliant", "unknown")
		if !ok {
			return usage
		}
		query.Set("kind", args[3])
		plan.Target = target.JoinPath("tag-compliance")
		plan.Target.RawQuery = query.Encode()
	case "idle":
		query, ok := governanceReportOptions(args[3:], false, "candidate", "active", "insufficient", "not_running")
		if !ok {
			return usage
		}
		plan.Target = target.JoinPath("idle-instances")
		plan.Target.RawQuery = query.Encode()
	case "idle-resources":
		query, ok := governanceReportOptions(args[3:], true)
		if !ok {
			return usage
		}
		plan.Target = target.JoinPath("idle-resources")
		plan.Target.RawQuery = query.Encode()
	case "inventory-freshness":
		query, ok := inventoryFreshnessOptions(args[3:])
		if !ok {
			return usage
		}
		plan.Target = target.JoinPath("inventory-freshness")
		plan.Target.RawQuery = query.Encode()
	case "bucket-protection":
		query, ok := bucketProtectionOptions(args[3:])
		if !ok {
			return usage
		}
		plan.Target = target.JoinPath("bucket-protection")
		plan.Target.RawQuery = query.Encode()
	case "database-protection", "cache-protection":
		query, ok := governance.ProtectionOptions(args[0], args[3:])
		if !ok {
			return usage
		}
		plan.Target = target.JoinPath(args[0])
		plan.Target.RawQuery = query.Encode()
	case "inventory-sample":
		options, ok := InventorySampleOptions(args[3:])
		if !ok {
			return usage
		}
		scope := inventorySampleScope{
			Tenant: args[1], Project: args[2], Provider: options.query.Get("provider"), Account: options.query.Get("account"),
		}
		if options.manifest {
			if err := options.readManifest(input, scope); err != nil {
				return err
			}
		}
		plan.Target = target.JoinPath("inventory-freshness")
		plan.Target.RawQuery = options.query.Encode()
		return runInventorySamples(ctx, plan, token, output, transport, options, scope)
	case "verify-cluster-workloads":
		if len(args) != 3 {
			return usage
		}
		return runClusterWorkloadVerification(ctx, base, project, args[1], args[2], token, input, output, transport)
	case "verify-cluster-node-pools":
		if len(args) != 3 {
			return usage
		}
		return runClusterNodePoolVerification(ctx, base, project, args[1], args[2], token, input, output, transport)
	case "verify-cluster-watch-isolation":
		return runClusterWatchIsolation(ctx, base, project, args[1], args[2], token, args[3:], input, output, transport)
	default:
		return usage
	}
	return projecthttp.Run(ctx, plan, token, input, output, transport)
}

func bucketProtectionOptions(args []string) (url.Values, bool) {
	flags := flag.NewFlagSet("bucket-protection", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	cloud := flags.String("provider", "", "")
	account := flags.String("account", "", "")
	location := flags.String("location", "", "")
	finding := flags.String("finding", "", "")
	window := flags.Int("window-seconds", inventory.DefaultBucketProtectionWindow, "")
	after := flags.String("after", "", "")
	limit := flags.Int("limit", inventory.DefaultBucketProtectionLimit, "")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *limit < 1 || *limit > 100 || *window < 60 || *window > 604800 {
		return nil, false
	}
	query := url.Values{"limit": {strconv.Itoa(*limit)}, "window_seconds": {strconv.Itoa(*window)}}
	for key, value := range map[string]string{
		"provider": *cloud, "account": *account, "location": *location, "finding": *finding, "after": *after,
	} {
		if value != "" {
			query.Set(key, value)
		}
	}
	return query, true
}

func inventoryFreshnessOptions(args []string) (url.Values, bool) {
	flags := flag.NewFlagSet("inventory-freshness", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	cloud := flags.String("provider", "", "")
	account := flags.String("account", "", "")
	state := flags.String("state", "", "")
	dispatch := flags.String("dispatch-state", "", "")
	scope := flags.String("scope", "", "")
	order := flags.String("order", "", "")
	window := flags.Int("window-seconds", inventory.DefaultFreshnessWindow, "")
	after := flags.String("after", "", "")
	limit := flags.Int("limit", inventory.DefaultFreshnessLimit, "")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *limit < 1 || *limit > 100 || *window < 60 || *window > 604800 ||
		(*scope != "" && *scope != inventory.SiteFreshnessScope) {
		return nil, false
	}
	query := url.Values{"limit": {strconv.Itoa(*limit)}, "window_seconds": {strconv.Itoa(*window)}}
	for key, value := range map[string]string{
		"provider": *cloud, "account": *account, "scope": *scope, "state": *state, "dispatch_state": *dispatch, "order": *order, "after": *after,
	} {
		if value != "" {
			query.Set(key, value)
		}
	}
	return query, true
}

func validTagRevision(value string) bool {
	revision, err := strconv.ParseInt(value, 10, 64)
	return err == nil && revision > 0 && strconv.FormatInt(revision, 10) == value
}

func governanceReportOptions(args []string, allowKind bool, states ...string) (url.Values, bool) {
	flags := flag.NewFlagSet("governance-report", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	state := flags.String("state", "", "")
	account := flags.String("account", "", "")
	region := flags.String("region", "", "")
	cursor := flags.String("cursor", "", "")
	limit := flags.Int("limit", 50, "")
	var kind string
	if allowKind {
		flags.StringVar(&kind, "kind", "", "")
	}
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || *limit < 1 || *limit > 200 ||
		(*state != "" && !slices.Contains(states, *state)) ||
		(kind != "" && provider.Kind(kind) != provider.Volume && provider.Kind(kind) != provider.ElasticIP) {
		return nil, false
	}
	query := url.Values{"limit": {strconv.Itoa(*limit)}}
	for key, value := range map[string]string{"state": *state, "account": *account, "region": *region, "cursor": *cursor, "kind": kind} {
		if value != "" {
			query.Set(key, value)
		}
	}
	return query, true
}
