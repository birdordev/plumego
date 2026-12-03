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
	"with-cloud-manager/internal/kvm"
)

type sharedStorageReleaseReport struct {
	Version        int                       `json:"version"`
	Tenant         string                    `json:"tenant"`
	Project        string                    `json:"project"`
	Site           string                    `json:"site"`
	Trial          string                    `json:"trial_id"`
	APIRevision    string                    `json:"api_revision"`
	EvidenceSHA256 string                    `json:"evidence_sha256"`
	DataSHA256     string                    `json:"data_sha256"`
	Pool           kvm.SharedStorage         `json:"pool"`
	Hosts          []sharedStorageHostResult `json:"hosts"`
}

func runSharedStorageReleaseCheck(parent context.Context, base *url.URL, args []string, token string,
	input io.Reader, output io.Writer, transport http.RoundTripper) (retErr error) {
	usage := errors.New(operationsUsage)
	if len(args) < 2 || !models.ValidRequestSegment(args[0]) || !models.ValidRequestSegment(args[1]) {
		return usage
	}
	flags := flag.NewFlagSet("operations verify-shared-storage-release", flag.ContinueOnError)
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
	policy, key, err := readSharedStorageReleasePolicy(rawPolicy, base, args[0], args[1])
	if err != nil {
		return err
	}
	signature, err := readReleaseFile(*signaturePath, ed25519.SignatureSize)
	if err != nil {
		return err
	}
	if input == nil {
		return errors.New("signed KVM shared storage evidence is required on standard input")
	}
	payload, err := io.ReadAll(io.LimitReader(input, maxReleaseEvidence+1))
	if err != nil || len(payload) == 0 || len(payload) > maxReleaseEvidence {
		return errors.New("cannot read bounded KVM shared storage evidence")
	}
	if !ed25519.Verify(key, payload, signature) {
		return errors.New("KVM shared storage evidence signature is invalid")
	}
	var signed signedSharedStorageRelease
	if !models.DecodeUniqueJSONObject(payload, &signed, true) || signed.Version != 1 || signed.PolicySHA256 != releaseSHA256(rawPolicy) {
		return errors.New("KVM shared storage evidence does not match the approved policy")
	}
	root, err := os.OpenRoot(*archivePath)
	if err != nil {
		return errors.New("cannot open KVM shared storage evidence directory")
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	archive := releaseArchive{root: root, digests: make(map[string]string)}
	measurements, err := verifySharedStorageTrace(archive, policy, signed)
	if err != nil {
		return err
	}
	if transport == nil {
		transport = http.DefaultTransport
	}
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	check := &releaseRevisionTransport{next: transport, expected: policy.APIRevision}
	pool, err := verifySharedStorageLive(ctx, base, token, check, policy, measurements)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(sharedStorageReleaseReport{Version: 1, Tenant: policy.Tenant,
		Project: policy.Project, Site: policy.Site, Trial: policy.Trial, APIRevision: policy.APIRevision,
		EvidenceSHA256: releaseSHA256(payload), DataSHA256: policy.DataSHA256, Pool: pool, Hosts: measurements})
}
