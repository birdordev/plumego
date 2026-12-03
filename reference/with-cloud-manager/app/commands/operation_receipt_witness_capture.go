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

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func RunReceiptWitnessWorker(ctx context.Context, db *sql.DB, cfg cloud.WorkerConfig, args []string, address, token string, output io.Writer) error {
	usage := errors.New("usage: cloud-manager worker receipt-witness TENANT PROJECT OPERATION --policy FILE --case NAME [--lifecycle-progress FILE]")
	if len(args) < 3 || !releaseIdentifier(args[0]) || !releaseIdentifier(args[1]) || !releaseIdentifier(args[2]) {
		return usage
	}
	flags := flag.NewFlagSet("worker receipt-witness", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	policyPath := flags.String("policy", "", "")
	name := flags.String("case", "", "")
	progressPath := flags.String("lifecycle-progress", "", "")
	if flags.Parse(args[3:]) != nil || flags.NArg() != 0 || *policyPath == "" || !releaseIdentifier(*name) {
		return usage
	}
	if cfg.Tenant != args[0] || (cfg.Mode != "" && cfg.Mode != "dispatch") {
		return errors.New("receipt capture requires a dispatch worker for the approved tenant")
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
	if index < 0 || policy.Cases[index].ReceiptLossWitnessKey == "" || policy.Revision != models.CurrentBuildRevision() {
		return errors.New("receipt capture case or worker build is not approved")
	}
	c := policy.Cases[index]
	ctx, cancel := context.WithDeadline(ctx, policy.Until)
	defer cancel()
	digest := releaseSHA256(raw)
	project := operationReleaseProject(base, policy)
	revision := &releaseRevisionTransport{next: http.DefaultTransport, expected: policy.Revision}
	target, err := resolveReceiptWitnessTarget(ctx, project, policy, c, digest, *progressPath, token, revision)
	if err != nil {
		return err
	}
	if !verifyQueuedReceiptWitness(ctx, project, policy, c, args[2], target, token, revision) {
		return errors.New("approved queued operation was not verified")
	}
	capture, err := cloud.NewPowerReceiptCapture(cloud.PowerReceiptCaptureTarget{
		Tenant: policy.Tenant, Project: policy.Project, Operation: args[2], Case: c.Name, PolicySHA256: digest,
		Provider: c.Provider, Account: c.Account, Region: c.Region, Action: c.Action, AssetID: target.assetID,
		ProviderVersion: c.ProviderAPIVersion, From: policy.From, Until: policy.Until,
	})
	if err != nil {
		return err
	}
	cfg.PowerWitness = capture
	if err := cloud.RunWorker(ctx, db, cfg); err != nil {
		return err
	}
	return capture.WriteTrace(output)
}

func verifyQueuedReceiptWitness(ctx context.Context, project *url.URL, policy operationReleasePolicy, c operationReleaseCase,
	operation string, target receiptWitnessTarget, token string, revision *releaseRevisionTransport,
) bool {
	endpoint := project.JoinPath("operations", url.PathEscape(operation))
	var op operations.Operation
	return readReleaseAPI(ctx, endpoint, token, revision, &op) && revision.verified() && op.ID == operation && op.Status == "queued" &&
		op.Account == c.Account && op.Region == c.Region && op.Action == c.Action && op.ResourceKind == provider.Instance &&
		op.AssetID == target.assetID && op.VolumeID == "" && !op.CreatedAt.Before(policy.From) && op.CreatedAt.Before(policy.Until) &&
		!op.CreatedAt.Before(target.last.RecordedAt)
}
