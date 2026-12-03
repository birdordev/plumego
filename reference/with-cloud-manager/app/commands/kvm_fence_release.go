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
	kvmapp "with-cloud-manager/app/kvm"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/kvm"
)

type hostFenceReleaseReport struct {
	Version        int                   `json:"version"`
	PolicySHA256   string                `json:"policy_sha256"`
	EvidenceSHA256 string                `json:"evidence_sha256"`
	Events         fenceEvidenceReport   `json:"events"`
	Host           kvm.Host              `json:"host"`
	Files          signedHostFenceFiles  `json:"files"`
	Measurements   hostFenceMeasurements `json:"measurements"`
}

func runHostFenceReleaseCheck(parent context.Context, base *url.URL, args []string, token string,
	input io.Reader, output io.Writer, transport http.RoundTripper) (retErr error) {
	usage := errors.New(operationsUsage)
	if len(args) < 2 || !models.ValidRequestSegment(args[0]) || !models.ValidRequestSegment(args[1]) {
		return usage
	}
	flags := flag.NewFlagSet("operations verify-host-fence-release", flag.ContinueOnError)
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
	policy, key, err := readHostFenceReleasePolicy(rawPolicy, base, args[0], args[1])
	if err != nil {
		return err
	}
	signature, err := readReleaseFile(*signaturePath, ed25519.SignatureSize)
	if err != nil {
		return err
	}
	if input == nil {
		return errors.New("signed KVM host fence evidence is required on standard input")
	}
	payload, err := io.ReadAll(io.LimitReader(input, maxReleaseEvidence+1))
	if err != nil || len(payload) == 0 || len(payload) > maxReleaseEvidence {
		return errors.New("cannot read bounded KVM host fence evidence")
	}
	if !ed25519.Verify(key, payload, signature) {
		return errors.New("KVM host fence evidence signature is invalid")
	}
	policyHash := releaseSHA256(rawPolicy)
	var files signedHostFenceFiles
	if !models.DecodeUniqueJSONObject(payload, &files, true) || !files.matches(policyHash) {
		return errors.New("KVM host fence evidence does not match the approved policy")
	}
	if transport == nil {
		transport = http.DefaultTransport
	}
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	check := &releaseRevisionTransport{next: transport, expected: policy.APIRevision}
	events, err := readHostFenceReleaseEvents(ctx, base, policy, files, token, check)
	if err != nil {
		return err
	}
	host, err := readKVMVerificationRecord[kvm.Host](ctx, base, token, check,
		[]string{"get-host", policy.Tenant, policy.Project, policy.Site, policy.Host})
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(*archivePath)
	if err != nil {
		return errors.New("cannot open KVM host fence evidence directory")
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	archive := releaseArchive{root: root, digests: make(map[string]string)}
	measurements, err := verifyHostFenceMaterials(archive, policy, files, events, host)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(hostFenceReleaseReport{Version: 1, PolicySHA256: policyHash, EvidenceSHA256: releaseSHA256(payload),
		Events: events, Host: host, Files: files, Measurements: measurements})
}

func readHostFenceReleaseEvents(ctx context.Context, base *url.URL, policy hostFenceReleasePolicy, files signedHostFenceFiles,
	token string, check *releaseRevisionTransport) (fenceEvidenceReport, error) {
	var events fenceEvidenceReport
	plan, err := kvmapp.PlanKVMRequest(base, []string{"get-host-fence", policy.Tenant, policy.Project, policy.Site, policy.Host})
	if err != nil {
		return events, err
	}
	events = fenceEvidenceReport{Version: 1, Tenant: policy.Tenant, Project: policy.Project, Site: policy.Site, Host: policy.Host,
		HostUUID: policy.HostUUID, APIRevision: policy.APIRevision, Isolation: files.Isolation, Rejoin: files.Rejoin}
	if err := events.readEvents(ctx, plan, token, check, files.FenceRevision, files.RejoinRevision); err != nil {
		if check.hasRejected() {
			return events, errors.New("host fence API build revision was not verified")
		}
		return events, err
	}
	if !policy.matchesLifecycle(events, files) {
		return events, errors.New("live KVM fence history does not match the approved host, generation, or window")
	}
	return events, nil
}
