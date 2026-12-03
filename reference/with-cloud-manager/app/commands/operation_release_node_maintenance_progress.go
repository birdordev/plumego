package commands

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

type nodeMaintenanceProgressStep struct {
	lifecycleProgressStep
	Evidence *releaseArtifact `json:"evidence,omitempty"`
}

type nodeMaintenanceProgressInput struct {
	Version      int                           `json:"version"`
	PolicySHA256 string                        `json:"policy_sha256"`
	Steps        []nodeMaintenanceProgressStep `json:"steps"`
}

type nodeMaintenanceProgressReport struct {
	Version      int                     `json:"version"`
	Tenant       string                  `json:"tenant"`
	Project      string                  `json:"project"`
	Maintenance  string                  `json:"maintenance"`
	PolicySHA256 string                  `json:"policy_sha256"`
	AsOf         *time.Time              `json:"as_of,omitempty"`
	State        string                  `json:"state"`
	Completed    []lifecycleProgressStep `json:"completed"`
	Current      *lifecycleCurrentStep   `json:"current,omitempty"`
	Next         *nodeMaintenanceNext    `json:"next,omitempty"`
	Issue        string                  `json:"issue,omitempty"`
}

type nodeMaintenanceNext struct {
	Case              string                           `json:"case"`
	Command           string                           `json:"command"`
	PreviewCommand    string                           `json:"preview_command,omitempty"`
	IdempotencyKey    string                           `json:"idempotency_key"`
	Account           string                           `json:"account"`
	Region            string                           `json:"region"`
	ClusterID         string                           `json:"cluster_id"`
	UID               string                           `json:"uid"`
	Name              string                           `json:"name"`
	Unschedulable     *bool                            `json:"unschedulable,omitempty"`
	PlanFingerprint   string                           `json:"plan_fingerprint,omitempty"`
	KubernetesVersion string                           `json:"kubernetes_version"`
	RecoveryWorkloads operations.NodeRecoveryWorkloads `json:"recovery_workloads,omitempty"`
}

func runNodeMaintenanceProgress(ctx context.Context, base *url.URL, args []string, token string,
	input io.Reader, output io.Writer, transport http.RoundTripper,
) (retErr error) {
	usage := errors.New(operationsUsage)
	if len(args) < 2 || !models.ValidRequestSegment(args[0]) || !models.ValidRequestSegment(args[1]) {
		return usage
	}
	flags := flag.NewFlagSet("operations node-maintenance-progress", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	policyPath := flags.String("policy", "", "")
	name := flags.String("maintenance", "", "")
	archivePath := flags.String("artifacts", "", "")
	if flags.Parse(args[2:]) != nil || flags.NArg() != 0 || *policyPath == "" || *archivePath == "" || !releaseIdentifier(*name) {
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
	index := slices.IndexFunc(policy.NodeMaintenance, func(plan releaseNodeMaintenancePolicy) bool { return plan.Name == *name })
	if index < 0 {
		return errors.New("node maintenance is not approved")
	}
	plan, digest := policy.NodeMaintenance[index], releaseSHA256(raw)
	steps, err := readNodeMaintenanceProgress(input, plan, digest)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(*archivePath)
	if err != nil {
		return errors.New("cannot open node maintenance archive")
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	report := checkNodeMaintenanceProgress(ctx, base, policy, plan, digest, steps, releaseArchive{root: root}, token, transport)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return err
	}
	if report.Issue != "" {
		return errors.New("node maintenance progress is blocked")
	}
	return nil
}

func readNodeMaintenanceProgress(input io.Reader, plan releaseNodeMaintenancePolicy, digest string) ([]nodeMaintenanceProgressStep, error) {
	invalid := errors.New("invalid node maintenance progress or policy binding")
	if input == nil {
		return nil, invalid
	}
	var progress nodeMaintenanceProgressInput
	names := plan.cases()
	raw, err := io.ReadAll(io.LimitReader(input, maxLifecycleProgressInput+1))
	if err != nil || len(raw) > maxLifecycleProgressInput || !models.DecodeUniqueJSONObject(raw, &progress, true) ||
		progress.Version != 1 || progress.Steps == nil || len(progress.Steps) > len(names) ||
		(progress.PolicySHA256 != digest && (progress.PolicySHA256 != "" || len(progress.Steps) != 0)) {
		return nil, invalid
	}
	seen := make(map[string]bool, len(progress.Steps))
	var proofs releaseProofRefs
	for i, step := range progress.Steps {
		if step.Case != names[i] || !releaseIdentifier(step.Operation) || seen[step.Operation] ||
			(step.Evidence != nil && !proofs.add(*step.Evidence)) {
			return nil, invalid
		}
		seen[step.Operation] = true
	}
	return progress.Steps, nil
}
