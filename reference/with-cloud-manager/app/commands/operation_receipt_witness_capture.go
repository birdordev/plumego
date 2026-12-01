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
)

func RunReceiptWitnessWorker(ctx context.Context, db *sql.DB, cfg cloud.WorkerConfig, args []string, address, token string, output io.Writer) error {
	usage := errors.New("usage: cloud-manager worker receipt-witness TENANT PROJECT OPERATION --policy FILE --case NAME")
	if len(args) < 3 || !releaseIdentifier(args[0]) || !releaseIdentifier(args[1]) || !releaseIdentifier(args[2]) {
		return usage
	}
	flags := flag.NewFlagSet("worker receipt-witness", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	policyPath := flags.String("policy", "", "")
	name := flags.String("case", "", "")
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
	capture, err := cloud.NewPowerReceiptCapture(cloud.PowerReceiptCaptureTarget{
		Tenant: policy.Tenant, Project: policy.Project, Operation: args[2], Case: c.Name, PolicySHA256: releaseSHA256(raw),
		Provider: c.Provider, Account: c.Account, Region: c.Region, Action: c.Action, AssetID: c.Target.AssetID,
		ProviderVersion: c.ProviderAPIVersion, From: policy.From, Until: policy.Until,
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithDeadline(ctx, policy.Until)
	defer cancel()
	target := base.JoinPath("v1", "tenants", url.PathEscape(policy.Tenant), "projects", url.PathEscape(policy.Project), "operations", url.PathEscape(args[2]))
	revision := &releaseRevisionTransport{next: http.DefaultTransport, expected: policy.Revision}
	var op operations.Operation
	if !readReleaseAPI(ctx, target, token, revision, &op) || !revision.verified() || op.ID != args[2] || op.Status != "queued" ||
		op.Account != c.Account || op.Region != c.Region || op.Action != c.Action || op.ResourceKind != c.Target.ResourceKind ||
		op.AssetID != c.Target.AssetID || op.CreatedAt.Before(policy.From) {
		return errors.New("approved queued operation was not verified")
	}
	cfg.PowerWitness = capture
	if err := cloud.RunWorker(ctx, db, cfg); err != nil {
		return err
	}
	return capture.WriteTrace(output)
}
