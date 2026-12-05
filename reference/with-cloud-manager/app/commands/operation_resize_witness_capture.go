package commands

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"slices"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func RunResizeWitnessWorker(ctx context.Context, db *sql.DB, cfg cloud.WorkerConfig, args []string, address, token string, output io.Writer) error {
	usage := errors.New("usage: cloud-manager worker resize-witness TENANT PROJECT OPERATION --policy FILE --case NAME")
	if len(args) < 3 || !releaseIdentifier(args[0]) || !releaseIdentifier(args[1]) || !releaseIdentifier(args[2]) {
		return usage
	}
	flags := flag.NewFlagSet("worker resize-witness", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	policyPath := flags.String("policy", "", "")
	name := flags.String("case", "", "")
	if flags.Parse(args[3:]) != nil || flags.NArg() != 0 || *policyPath == "" || !releaseIdentifier(*name) {
		return usage
	}
	if cfg.Tenant != args[0] || (cfg.Mode != "" && cfg.Mode != "dispatch") || cfg.Pool == "short" {
		return errors.New("resize witness requires a dispatch worker for the approved tenant and the long or shared pool")
	}
	base, err := projecthttp.BaseURL(address)
	if err != nil {
		return err
	}
	if !projecthttp.ValidToken(token) {
		return errors.New("a valid CLOUD_MANAGER_API_TOKEN is required")
	}
	raw, err := readReleaseFile(*policyPath, maxReleasePolicy)
	if err != nil {
		return err
	}
	policy, _, err := readOperationReleasePolicy(raw, base, args[0], args[1])
	if err != nil {
		return err
	}
	index := slices.IndexFunc(policy.Cases, func(c operationReleaseCase) bool { return c.Name == *name })
	if index < 0 || policy.Cases[index].InstanceResize == nil || policy.Revision != models.CurrentBuildRevision() {
		return errors.New("resize witness case or worker build is not approved")
	}
	c := policy.Cases[index]
	resize := c.InstanceResize
	capture, err := cloud.NewResizeReceiptCapture(cloud.ResizeReceiptCaptureTarget{
		Tenant: policy.Tenant, Project: policy.Project, Operation: args[2], Case: c.Name, PolicySHA256: releaseSHA256(raw),
		Provider: c.Provider, Account: c.Account, Region: c.Region, ProviderVersion: c.ProviderAPIVersion, ReceiptSource: resize.ReceiptSource,
		From: policy.From, Until: policy.Until, Change: provider.InstanceResize{ID: c.Target.AssetID, CurrentType: resize.CurrentType,
			TargetType: resize.TargetType, AcceptAutoStart: c.Provider == provider.TencentCVM},
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithDeadline(ctx, policy.Until)
	defer cancel()
	store := operations.NewStore(db)
	scope := identity.Scope{Tenant: policy.Tenant, Project: policy.Project}
	read := func(ctx context.Context) (operations.Operation, error) { return store.Get(ctx, token, scope, args[2]) }
	project := operationReleaseProject(base, policy)
	revision := &releaseRevisionTransport{next: http.DefaultTransport, expected: policy.Revision}
	preflight, stop := context.WithTimeout(ctx, 20*time.Second)
	err = verifyResizeWitnessAdmission(preflight, project, policy, c, args[2], token, revision, capture, read)
	stop()
	if err != nil {
		return err
	}
	cfg.ResizeWitness = capture
	return capture.Run(ctx, read, func(ctx context.Context) error { return cloud.RunWorker(ctx, db, cfg) }, output)
}

func verifyResizeWitnessAdmission(ctx context.Context, project *url.URL, policy operationReleasePolicy, c operationReleaseCase,
	id, token string, revision *releaseRevisionTransport, capture *cloud.ResizeReceiptCapture,
	read func(context.Context) (operations.Operation, error)) error {
	var candidate operations.Operation
	if !readReleaseAPI(ctx, project.JoinPath("operations", url.PathEscape(id)), token, revision, &candidate) ||
		!revision.verified() || !capture.MatchesQueued(candidate) {
		return errors.New("approved queued resize could not be verified on the candidate API")
	}
	local, err := read(ctx)
	if err != nil || !capture.MatchesQueued(local) || !local.CreatedAt.Equal(candidate.CreatedAt) ||
		*local.InstanceResizeIntent != *candidate.InstanceResizeIntent || !sameResizeRolloutBinding(local.RolloutBinding, candidate.RolloutBinding) {
		return errors.New("witness database did not match the candidate resize operation")
	}
	if !policy.RequireRolloutCoverage {
		return nil
	}
	snapshot, issue := readLifecycleProgressSnapshot(ctx, project, policy, token, revision)
	if issue != "" {
		return errors.New("resize witness rollout preflight failed: " + issue)
	}
	account := lifecycleProgressAccount(snapshot, c)
	if account == nil || local.RolloutBinding == nil || local.RolloutBinding.Destination != account.Version() ||
		!slices.Contains(account.Rules, operations.RolloutRule{Action: c.Action, Region: c.Region}) {
		return errors.New("resize witness rollout scope or current revisions were not verified")
	}
	return nil
}

func sameResizeRolloutBinding(a, b *operations.OperationRolloutBinding) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
