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
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
)

const maxLifecycleProgressInput = 16 << 10

type lifecycleProgressStep struct {
	Case      string `json:"case"`
	Operation string `json:"operation_id"`
}

type lifecycleProgressInput struct {
	Version      int                     `json:"version"`
	PolicySHA256 string                  `json:"policy_sha256"`
	Steps        []lifecycleProgressStep `json:"steps"`
}

type lifecycleProgressReport struct {
	Version      int                     `json:"version"`
	Tenant       string                  `json:"tenant"`
	Project      string                  `json:"project"`
	Lifecycle    string                  `json:"lifecycle"`
	PolicySHA256 string                  `json:"policy_sha256"`
	State        string                  `json:"state"`
	AsOf         *time.Time              `json:"as_of,omitempty"`
	InstanceID   string                  `json:"instance_id,omitempty"`
	DataVolumeID string                  `json:"data_volume_id"`
	Completed    []lifecycleProgressStep `json:"completed"`
	Current      *lifecycleCurrentStep   `json:"current,omitempty"`
	Next         *lifecycleNextStep      `json:"next,omitempty"`
	Issue        string                  `json:"issue,omitempty"`
}

type lifecycleCurrentStep struct {
	lifecycleProgressStep
	Status string `json:"status"`
}

type lifecycleNextStep struct {
	Case                       string `json:"case"`
	Provider                   string `json:"provider"`
	ProviderAPIVersion         string `json:"provider_api_version"`
	Account                    string `json:"account"`
	Region                     string `json:"region"`
	Action                     string `json:"action"`
	Command                    string `json:"command"`
	PreviewCommand             string `json:"preview_command,omitempty"`
	InstanceID                 string `json:"instance_id,omitempty"`
	VolumeID                   string `json:"volume_id,omitempty"`
	IdempotencyKey             string `json:"idempotency_key"`
	RequireGuestUnmount        bool   `json:"require_guest_unmount,omitempty"`
	RequireReceiptLossReadback bool   `json:"require_receipt_loss_readback,omitempty"`
	RequireReceiptLossWitness  bool   `json:"require_receipt_loss_witness,omitempty"`
}

func runInstanceLifecycleProgress(ctx context.Context, base *url.URL, args []string, token string,
	input io.Reader, output io.Writer, transport http.RoundTripper,
) error {
	usage := errors.New(operationsUsage)
	if len(args) < 2 || !models.ValidRequestSegment(args[0]) || !models.ValidRequestSegment(args[1]) {
		return usage
	}
	flags := flag.NewFlagSet("operations instance-lifecycle-progress", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	policyPath := flags.String("policy", "", "")
	name := flags.String("lifecycle", "", "")
	if flags.Parse(args[2:]) != nil || flags.NArg() != 0 || *policyPath == "" || !releaseIdentifier(*name) {
		return usage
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
	index := slices.IndexFunc(policy.InstanceLifecycles, func(plan releaseInstanceLifecyclePolicy) bool { return plan.Name == *name })
	if index < 0 {
		return errors.New("instance lifecycle is not approved")
	}
	plan := policy.InstanceLifecycles[index]
	digest := releaseSHA256(raw)
	steps, err := readLifecycleProgress(input, plan, digest)
	if err != nil {
		return err
	}
	report := checkInstanceLifecycleProgress(ctx, base, policy, plan, digest, steps, token, transport)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return err
	}
	if report.Issue != "" {
		return errors.New("instance lifecycle progress is blocked")
	}
	return nil
}

func readLifecycleProgress(input io.Reader, plan releaseInstanceLifecyclePolicy, digest string) ([]lifecycleProgressStep, error) {
	invalid := errors.New("invalid instance lifecycle progress or policy binding")
	if input == nil {
		return nil, invalid
	}
	var progress lifecycleProgressInput
	raw, err := io.ReadAll(io.LimitReader(input, maxLifecycleProgressInput+1))
	if err != nil || len(raw) > maxLifecycleProgressInput || !models.DecodeUniqueJSONObject(raw, &progress, true) ||
		progress.Version != 1 || progress.Steps == nil || len(progress.Steps) > len(plan.Cases) ||
		(progress.PolicySHA256 != digest && (progress.PolicySHA256 != "" || len(progress.Steps) != 0)) {
		return nil, invalid
	}
	seen := make(map[string]bool, len(progress.Steps))
	for i, step := range progress.Steps {
		if step.Case != plan.Cases[i] || !releaseIdentifier(step.Operation) || seen[step.Operation] {
			return nil, invalid
		}
		seen[step.Operation] = true
	}
	return progress.Steps, nil
}
