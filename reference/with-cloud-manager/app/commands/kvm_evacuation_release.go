package commands

import (
	"context"
	"crypto/ed25519"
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
)

func runEvacuationReleaseCheck(parent context.Context, base *url.URL, args []string, token string,
	input io.Reader, output io.Writer, transport http.RoundTripper) (retErr error) {
	usage := errors.New(operationsUsage)
	if len(args) < 2 || !models.ValidRequestSegment(args[0]) || !models.ValidRequestSegment(args[1]) {
		return usage
	}
	flags := flag.NewFlagSet("operations verify-evacuation-release", flag.ContinueOnError)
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
	policy, key, err := readEvacuationPolicy(rawPolicy, base, args[0], args[1])
	if err != nil {
		return err
	}
	signature, err := readReleaseFile(*signaturePath, ed25519.SignatureSize)
	if err != nil {
		return err
	}
	if input == nil {
		return errors.New("signed KVM evacuation evidence is required on standard input")
	}
	payload, err := io.ReadAll(io.LimitReader(input, maxReleaseEvidence+1))
	if err != nil || len(payload) == 0 || len(payload) > maxReleaseEvidence {
		return errors.New("cannot read bounded KVM evacuation evidence")
	}
	if !ed25519.Verify(key, payload, signature) {
		return errors.New("KVM evacuation evidence signature is invalid")
	}
	policyHash := releaseSHA256(rawPolicy)
	var signed signedEvacuationEvidence
	if !models.DecodeUniqueJSONObject(payload, &signed, true) || !signed.matches(policy, policyHash) {
		return errors.New("KVM evacuation evidence does not match the approved policy")
	}
	root, err := os.OpenRoot(*archivePath)
	if err != nil {
		return errors.New("cannot open KVM evacuation evidence directory")
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	archive := releaseArchive{root: root, digests: make(map[string]string)}
	proofs, err := readEvacuationProofs(archive, policy, signed)
	if err != nil {
		return err
	}
	if transport == nil {
		transport = http.DefaultTransport
	}
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	check := &releaseRevisionTransport{next: transport, expected: policy.APIRevision}
	records, err := readEvacuationRecords(ctx, base, token, check, policy, signed)
	if err != nil {
		return err
	}
	measurements, err := verifyEvacuationRelease(archive, policy, signed, records, proofs)
	if err != nil {
		return err
	}
	report := struct {
		Version        int                      `json:"version"`
		Tenant         string                   `json:"tenant"`
		Project        string                   `json:"project"`
		Site           string                   `json:"site"`
		APIRevision    string                   `json:"api_revision"`
		EvidenceSHA256 string                   `json:"evidence_sha256"`
		Files          signedEvacuationEvidence `json:"signed_evidence"`
		Records        evacuationRecords        `json:"records"`
		Measurements   evacuationMeasurements   `json:"measurements"`
	}{1, policy.Tenant, policy.Project, policy.Site, policy.APIRevision, releaseSHA256(payload), signed, records, measurements}
	return json.NewEncoder(output).Encode(report)
}
