package commands

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"slices"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
)

func runReceiptLossWitnessBuild(ctx context.Context, base *url.URL, args []string, token string,
	input io.Reader, output io.Writer, transport http.RoundTripper) error {
	usage := errors.New(operationsUsage)
	if len(args) < 2 || !models.ValidRequestSegment(args[0]) || !models.ValidRequestSegment(args[1]) {
		return usage
	}
	flags := flag.NewFlagSet("operations build-receipt-witness", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	policyPath := flags.String("policy", "", "")
	caseName := flags.String("case", "", "")
	progressPath := flags.String("lifecycle-progress", "", "")
	if flags.Parse(args[2:]) != nil || flags.NArg() != 0 || *policyPath == "" || !releaseIdentifier(*caseName) {
		return usage
	}
	if !projecthttp.ValidToken(token) {
		return errors.New("a valid CLOUD_MANAGER_API_TOKEN is required")
	}
	policyBytes, err := readReleaseFile(*policyPath, maxReleasePolicy)
	if err != nil {
		return err
	}
	policy, _, err := readOperationReleasePolicy(policyBytes, base, args[0], args[1])
	if err != nil {
		return err
	}
	index := slices.IndexFunc(policy.Cases, func(c operationReleaseCase) bool { return c.Name == *caseName })
	if index < 0 || policy.Cases[index].ReceiptLossWitnessKey == "" {
		return errors.New("release case has no approved receipt loss witness")
	}
	c := policy.Cases[index]
	if input == nil {
		return errors.New("receipt loss observer trace is required on standard input")
	}
	raw, err := io.ReadAll(io.LimitReader(input, maxReleaseReceiptLossTrace+1))
	if err != nil || len(raw) > maxReleaseReceiptLossTrace {
		return errors.New("cannot read bounded receipt loss observer trace")
	}
	digest := releaseSHA256(policyBytes)
	var trace releaseReceiptLossTrace
	if !models.DecodeUniqueJSONObject(raw, &trace, true) || !trace.matches(digest, policy, c) {
		return errors.New("invalid receipt loss observer trace or scope")
	}
	witness, reads, ok := trace.witness()
	if !ok {
		return errors.New("receipt loss observer trace has invalid or incomplete exchange events")
	}
	project := operationReleaseProject(base, policy)
	if transport == nil {
		transport = http.DefaultTransport
	}
	revision := &releaseRevisionTransport{next: transport, expected: policy.Revision}
	target, err := resolveReceiptWitnessTarget(ctx, project, policy, c, digest, *progressPath, token, revision)
	if err != nil {
		return err
	}
	if trace.AssetID != target.assetID {
		return errors.New("receipt loss observer trace does not match approved instance")
	}
	entry := operationEvidenceRecord{Operation: trace.Operation, AssetID: target.assetID}
	verified, issue := verifyReleaseOperation(ctx, project, policy, c, entry, token, revision)
	if !revision.verified() {
		return errors.New("receipt loss witness API revision was not verified")
	}
	if issue == "" && c.Target == nil {
		issue = instanceLifecycleStepIssue(verified, target.last, target.assetID, target.dataDiskID)
	}
	if issue != "" {
		return errors.New("receipt loss witness ledger verification failed: " + issue)
	}
	for _, read := range reads {
		witness.Readback = read
		if witness.matches(digest, policy, c, entry, verified) {
			return json.NewEncoder(output).Encode(witness)
		}
	}
	return errors.New("receipt loss observer trace does not match verified ledger timeline")
}
