package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"os"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/internal/operations"
)

type reclaimEvidenceReport struct {
	Version   int                         `json:"version"`
	Tenant    string                      `json:"tenant"`
	Project   string                      `json:"project"`
	Reclaim   operations.BareMetalReclaim `json:"reclaim"`
	Evidence  releaseArtifact             `json:"evidence"`
	Isolation *releaseArtifact            `json:"isolation,omitempty"`
}

func runReclaimEvidenceCheck(ctx context.Context, base *url.URL, args []string, token string, output io.Writer, transport http.RoundTripper) (retErr error) {
	if len(args) < 3 {
		return errors.New(operationsUsage)
	}
	plan, err := PlanOperationRequest(base, []string{"get-reclaim", args[0], args[1], args[2]})
	if err != nil {
		return err
	}
	flags := flag.NewFlagSet("operations verify-reclaim-evidence", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	system := flags.String("system-id", "", "")
	directory := flags.String("artifacts", "", "")
	evidence := flags.String("evidence", "", "")
	isolation := flags.String("isolation", "", "")
	if flags.Parse(args[3:]) != nil || flags.NArg() != 0 || *system == "" || *directory == "" || *evidence == "" {
		return errors.New(operationsUsage)
	}

	var payload bytes.Buffer
	if err := projecthttp.Run(ctx, plan, token, nil, &payload, transport); err != nil {
		return err
	}
	var reclaim operations.BareMetalReclaim
	if json.Unmarshal(payload.Bytes(), &reclaim) != nil || reclaim.ID != args[2] || reclaim.SystemID != *system ||
		reclaim.CredentialStale || reclaim.EvidenceStale ||
		(reclaim.State != "verified" && reclaim.State != "consumed") || reclaim.VerifiedAt == nil || reclaim.VerifiedAt.IsZero() {
		return errors.New("reclaim receipt does not confirm the requested device")
	}
	report := reclaimEvidenceReport{
		Version: 1, Tenant: args[0], Project: args[1], Reclaim: reclaim,
		Evidence: releaseArtifact{Path: *evidence, SHA256: reclaim.EvidenceSHA256},
	}
	if recovery := reclaim.Recovery; recovery != nil && recovery.State == "verified" {
		if recovery.EvidenceSHA256 != reclaim.EvidenceSHA256 {
			return errors.New("recovery evidence does not match the reclaim receipt")
		}
		report.Isolation = &releaseArtifact{Path: *isolation, SHA256: recovery.IsolationSHA256}
	} else if *isolation != "" {
		return errors.New("reclaim has no verified isolation receipt")
	}
	if !report.Evidence.valid() || report.Isolation != nil && !report.Isolation.valid() {
		return errors.New("missing or invalid reclaim evidence reference")
	}
	root, err := os.OpenRoot(*directory)
	if err != nil {
		return errors.New("cannot open reclaim evidence directory")
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	archive := releaseArchive{root: root, digests: make(map[string]string)}
	if !archive.verify(report.Evidence) {
		return errors.New("sanitization file does not match the reclaim receipt")
	}
	if report.Isolation != nil && !archive.verify(*report.Isolation) {
		return errors.New("isolation file does not match the recovery receipt")
	}
	return json.NewEncoder(output).Encode(report)
}
