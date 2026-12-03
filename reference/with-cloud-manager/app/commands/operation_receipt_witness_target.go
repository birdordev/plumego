package commands

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"slices"

	"with-cloud-manager/internal/operations"
)

type receiptWitnessTarget struct {
	assetID    string
	dataDiskID string
	last       operations.OperationEvent
}

func resolveReceiptWitnessTarget(ctx context.Context, project *url.URL, policy operationReleasePolicy, c operationReleaseCase,
	digest, progressPath, token string, revision *releaseRevisionTransport,
) (receiptWitnessTarget, error) {
	if c.Target != nil {
		if progressPath != "" {
			return receiptWitnessTarget{}, errors.New("lifecycle progress supplied for a fixed receipt witness target")
		}
		return receiptWitnessTarget{assetID: c.Target.AssetID}, nil
	}
	if progressPath == "" {
		return receiptWitnessTarget{}, errors.New("receipt witness requires --lifecycle-progress")
	}
	for _, plan := range policy.InstanceLifecycles {
		if index := slices.Index(plan.Cases, c.Name); index > 0 {
			return verifyReceiptWitnessPrefix(ctx, project, policy, plan, index, digest, progressPath, token, revision)
		}
	}
	return receiptWitnessTarget{}, errors.New("receipt witness lifecycle is not approved")
}

func verifyReceiptWitnessPrefix(ctx context.Context, project *url.URL, policy operationReleasePolicy, plan releaseInstanceLifecyclePolicy,
	index int, digest, progressPath, token string, revision *releaseRevisionTransport,
) (receiptWitnessTarget, error) {
	var target receiptWitnessTarget
	raw, err := readReleaseFile(progressPath, maxLifecycleProgressInput)
	if err != nil {
		return target, err
	}
	steps, err := readLifecycleProgress(bytes.NewReader(raw), plan, digest)
	if err != nil {
		return target, err
	}
	if len(steps) != index {
		return target, errors.New("receipt witness requires every preceding lifecycle step")
	}
	target.dataDiskID = plan.DataVolumeID
	cases := make(map[string]operationReleaseCase, len(policy.Cases))
	for _, c := range policy.Cases {
		cases[c.Name] = c
	}
	for i, step := range steps {
		c := cases[step.Case]
		endpoint := project.JoinPath("operations", url.PathEscape(step.Operation))
		var op operations.Operation
		if !readReleaseAPI(ctx, endpoint, token, revision, &op) {
			return receiptWitnessTarget{}, errors.New("receipt witness lifecycle operation was not verified")
		}
		if i == 0 {
			target.assetID = op.AssetID
		}
		entry := operationEvidenceRecord{Operation: step.Operation, AssetID: target.assetID, ProviderRequestID: op.ProviderRequestID}
		verified, issue := verifyReadReleaseOperation(ctx, endpoint, policy, c, entry, op, token, revision)
		if issue == "" {
			issue = instanceLifecycleStepIssue(verified, target.last, target.assetID, target.dataDiskID)
		}
		if issue != "" {
			return receiptWitnessTarget{}, errors.New("receipt witness lifecycle verification failed: " + issue)
		}
		target.last = verified.terminalEvent
	}
	return target, nil
}
