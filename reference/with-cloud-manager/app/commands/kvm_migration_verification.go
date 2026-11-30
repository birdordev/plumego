package commands

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	kvmapp "with-cloud-manager/app/kvm"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/kvm"
)

type migrationVerificationReport struct {
	Version        int                   `json:"version"`
	Tenant         string                `json:"tenant"`
	Project        string                `json:"project"`
	Site           string                `json:"site"`
	TargetUUID     string                `json:"target_uuid"`
	APIRevision    string                `json:"api_revision"`
	PolicySHA256   string                `json:"policy_sha256"`
	EvidenceSHA256 string                `json:"evidence_sha256"`
	Receipt        kvm.LiveMigration     `json:"receipt"`
	Measurements   migrationTraceSummary `json:"measurements"`
	Trace          releaseArtifact       `json:"trace"`
	Before         releaseArtifact       `json:"integrity_before"`
	BeforeAt       time.Time             `json:"integrity_before_at"`
	After          releaseArtifact       `json:"integrity_after"`
	AfterAt        time.Time             `json:"integrity_after_at"`
	Rollback       releaseArtifact       `json:"rollback"`
}

func runLiveMigrationVerification(ctx context.Context, base *url.URL, args []string, token string,
	input io.Reader, output io.Writer, transport http.RoundTripper) (retErr error) {
	usage := errors.New(operationsUsage)
	if len(args) < 2 || !models.ValidRequestSegment(args[0]) || !models.ValidRequestSegment(args[1]) {
		return usage
	}
	flags := flag.NewFlagSet("operations verify-live-migration", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	policyPath := flags.String("policy", "", "")
	archivePath := flags.String("artifacts", "", "")
	signaturePath := flags.String("signature", "", "")
	if flags.Parse(args[2:]) != nil || flags.NArg() != 0 || *policyPath == "" || *archivePath == "" || *signaturePath == "" {
		return usage
	}
	if !projecthttp.ValidToken(token) {
		return errors.New("a valid CLOUD_MANAGER_API_TOKEN is required")
	}
	rawPolicy, err := readReleaseFile(*policyPath, maxReleasePolicy)
	if err != nil {
		return err
	}
	policy, key, err := readMigrationVerificationPolicy(rawPolicy, base, args[0], args[1])
	if err != nil {
		return err
	}
	signature, err := readReleaseFile(*signaturePath, ed25519.SignatureSize)
	if err != nil {
		return err
	}
	if input == nil {
		return errors.New("live migration evidence is required on standard input")
	}
	payload, err := io.ReadAll(io.LimitReader(input, maxReleaseEvidence+1))
	if err != nil || len(payload) == 0 || len(payload) > maxReleaseEvidence {
		return errors.New("cannot read bounded live migration evidence")
	}
	// The signature binds the input's raw bytes, including leading and trailing whitespace.
	if !ed25519.Verify(key, payload, signature) {
		return errors.New("live migration evidence signature is invalid")
	}
	digest := releaseSHA256(rawPolicy)
	var evidence signedMigrationMeasurements
	if !models.DecodeUniqueJSONObject(payload, &evidence, true) || !evidence.valid(digest, policy.IntegritySHA256) {
		return errors.New("live migration evidence does not match the approved policy")
	}
	root, err := os.OpenRoot(*archivePath)
	if err != nil {
		return errors.New("cannot open live migration evidence directory")
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	archive := releaseArchive{root: root, digests: make(map[string]string)}
	trace, verified := archive.readVerified(evidence.Trace)
	if !verified || !archive.verify(evidence.Before) || !archive.verify(evidence.After) || !archive.verify(evidence.Rollback) {
		return errors.New("live migration artifact does not match the signed evidence")
	}

	receipt, err := verifyMigrationReceipt(ctx, base, policy, evidence.Revision, token, transport)
	if err != nil {
		return err
	}
	if evidence.BeforeAt.Before(policy.From) || evidence.BeforeAt.After(*receipt.DispatchedAt) ||
		evidence.AfterAt.Before(*receipt.CompletedAt) || evidence.AfterAt.After(policy.Until) {
		return errors.New("guest data observations do not bracket the migration handoff")
	}
	measurements, err := summarizeMigrationTrace(trace, policy, *receipt.DispatchedAt, *receipt.CompletedAt)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(migrationVerificationReport{
		Version: 1, Tenant: policy.Tenant, Project: policy.Project, Site: policy.Site, TargetUUID: policy.TargetUUID,
		APIRevision: policy.APIRevision, PolicySHA256: digest, EvidenceSHA256: releaseSHA256(payload),
		Receipt: receipt, Measurements: measurements, Trace: evidence.Trace, Before: evidence.Before, BeforeAt: evidence.BeforeAt,
		After: evidence.After, AfterAt: evidence.AfterAt, Rollback: evidence.Rollback,
	})
}

func verifyMigrationReceipt(ctx context.Context, base *url.URL, policy migrationVerificationPolicy, revision int64,
	token string, transport http.RoundTripper) (kvm.LiveMigration, error) {
	if transport == nil {
		transport = http.DefaultTransport
	}
	checked := &releaseRevisionTransport{next: transport, expected: policy.APIRevision}
	receipt, err := readKVMVerificationRecord[kvm.LiveMigration](ctx, base, token, checked,
		[]string{"get-live-migration", policy.Tenant, policy.Project, policy.Site, policy.VM, policy.Migration})
	if err != nil {
		return receipt, err
	}
	if receipt.ID != policy.Migration || receipt.VM != policy.VM || receipt.Source != policy.SourceHost ||
		receipt.Target != policy.TargetHost || receipt.PreparedSourceUUID != policy.SourceUUID ||
		receipt.VerifiedSourceUUID != policy.SourceUUID || receipt.Revision != revision ||
		receipt.Status != "completed" || receipt.Requester == "" || receipt.Reviewer == "" || receipt.Requester == receipt.Reviewer ||
		receipt.Placement == "" || receipt.SourceGeneration < 1 || receipt.TargetGeneration < 1 ||
		!validReleaseHex(receipt.NetworkSHA256, sha256.Size) || !migrationTimelineValid(receipt, policy.From, policy.Until) {
		return receipt, errors.New("live migration receipt does not match the approved completed handoff")
	}
	target, err := readKVMVerificationRecord[kvm.Host](ctx, base, token, checked,
		[]string{"get-host", policy.Tenant, policy.Project, policy.Site, policy.TargetHost})
	if err != nil {
		return receipt, err
	}
	if target.ID != policy.TargetHost || target.Site != policy.Site || target.UUID != policy.TargetUUID ||
		target.Generation < receipt.TargetGeneration {
		return receipt, errors.New("live migration target host does not match the approved identity")
	}
	return receipt, nil
}

func readKVMVerificationRecord[T any](ctx context.Context, base *url.URL, token string, transport *releaseRevisionTransport,
	args []string) (T, error) {
	var result T
	plan, err := kvmapp.PlanKVMRequest(base, args)
	if err != nil {
		return result, errors.New("invalid live migration verification target")
	}
	var response bytes.Buffer
	if err := projecthttp.Run(ctx, plan, token, nil, &response, transport); err != nil {
		if transport.hasRejected() {
			return result, errors.New("live migration API build revision was not verified")
		}
		return result, err
	}
	if json.Unmarshal(response.Bytes(), &result) != nil {
		return result, errors.New("invalid live migration verification response")
	}
	return result, nil
}

func migrationTimelineValid(r kvm.LiveMigration, from, until time.Time) bool {
	if r.RequestedAt.Before(from) {
		return false
	}
	last := r.RequestedAt
	for _, phase := range []*time.Time{r.ReviewedAt, r.PreparedAt, r.DispatchedAt, r.DepartedAt, r.CompletedAt} {
		if phase == nil || phase.Before(last) || phase.After(until) {
			return false
		}
		last = *phase
	}
	return true
}
