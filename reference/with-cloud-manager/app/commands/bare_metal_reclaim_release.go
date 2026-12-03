package commands

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"os"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

type reclaimReleaseReport struct {
	Version        int                         `json:"version"`
	Tenant         string                      `json:"tenant"`
	Project        string                      `json:"project"`
	APIRevision    string                      `json:"api_revision"`
	PolicySHA256   string                      `json:"policy_sha256"`
	EvidenceSHA256 string                      `json:"evidence_sha256"`
	Receipt        operations.BareMetalReclaim `json:"receipt"`
	Files          signedReclaimFiles          `json:"files"`
	Measurements   reclaimReleaseMeasurements  `json:"measurements"`
}

func runReclaimReleaseCheck(ctx context.Context, base *url.URL, args []string, token string,
	input io.Reader, output io.Writer, transport http.RoundTripper) (retErr error) {
	usage := errors.New(operationsUsage)
	if len(args) < 2 || !models.ValidRequestSegment(args[0]) || !models.ValidRequestSegment(args[1]) {
		return usage
	}
	flags := flag.NewFlagSet("operations verify-reclaim-release", flag.ContinueOnError)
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
	policy, key, err := readReclaimReleasePolicy(rawPolicy, base, args[0], args[1])
	if err != nil {
		return err
	}
	signature, err := readReleaseFile(*signaturePath, ed25519.SignatureSize)
	if err != nil {
		return err
	}
	if input == nil {
		return errors.New("signed bare-metal reclaim evidence is required on standard input")
	}
	payload, err := io.ReadAll(io.LimitReader(input, maxReleaseEvidence+1))
	if err != nil || len(payload) == 0 || len(payload) > maxReleaseEvidence {
		return errors.New("cannot read bounded bare-metal reclaim evidence")
	}
	policyHash := releaseSHA256(rawPolicy)
	files, err := readSignedReclaimFiles(payload, signature, key, policyHash)
	if err != nil {
		return err
	}
	receipt, err := readReclaimReleaseReceipt(ctx, base, policy, token, transport)
	if err != nil {
		return err
	}
	deadline, verified := reclaimMaterialDeadline(policy, receipt, files)
	if !verified {
		return errors.New("live reclaim receipt does not match the approved device, workflow, or time window")
	}
	root, err := os.OpenRoot(*archivePath)
	if err != nil {
		return errors.New("cannot open bare-metal reclaim evidence directory")
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	archive := releaseArchive{root: root, digests: make(map[string]string)}
	summary, err := verifyReclaimReleaseMaterials(archive, policy, files, *receipt.ClaimedAt, deadline)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(reclaimReleaseReport{Version: 1, Tenant: policy.Tenant, Project: policy.Project,
		APIRevision: policy.APIRevision, PolicySHA256: policyHash, EvidenceSHA256: releaseSHA256(payload),
		Receipt: receipt, Files: files, Measurements: summary})
}

func readSignedReclaimFiles(payload, signature []byte, key ed25519.PublicKey, policyHash string) (signedReclaimFiles, error) {
	var files signedReclaimFiles
	if !ed25519.Verify(key, payload, signature) {
		return files, errors.New("bare-metal reclaim evidence signature is invalid")
	}
	if !models.DecodeUniqueJSONObject(payload, &files, true) || files.Version != 1 || files.PolicySHA256 != policyHash {
		return files, errors.New("bare-metal reclaim evidence does not match the approved policy")
	}
	return files, nil
}

func readReclaimReleaseReceipt(ctx context.Context, base *url.URL, policy reclaimReleasePolicy,
	token string, transport http.RoundTripper) (operations.BareMetalReclaim, error) {
	var receipt operations.BareMetalReclaim
	plan, err := PlanOperationRequest(base, []string{"get-reclaim", policy.Tenant, policy.Project, policy.Reclaim})
	if err != nil {
		return receipt, err
	}
	if transport == nil {
		transport = http.DefaultTransport
	}
	check := &releaseRevisionTransport{next: transport, expected: policy.APIRevision}
	var payload bytes.Buffer
	if err := projecthttp.Run(ctx, plan, token, nil, &payload, check); err != nil {
		if check.hasRejected() {
			return receipt, errors.New("bare-metal reclaim API build revision was not verified")
		}
		return receipt, err
	}
	if !models.DecodeUniqueJSONObject(payload.Bytes(), &receipt, true) {
		return receipt, errors.New("invalid bare-metal reclaim receipt")
	}
	return receipt, nil
}
