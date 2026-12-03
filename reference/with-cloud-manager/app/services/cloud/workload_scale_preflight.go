package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

type workloadScalePreflightInput struct {
	operations.WorkloadScaleInput
	OwnershipRevision int64 `json:"ownership_revision"`
}

// RunWorkloadScalePreflight 复用 Worker 的私有配置及现场检查，直接返回预检报告。
func RunWorkloadScalePreflight(parent context.Context, store operations.Store, project identity.Scope, token, profilesPath string,
	input io.Reader, output io.Writer) error {
	const maxInput = 8 << 10
	var request workloadScalePreflightInput
	body, err := io.ReadAll(io.LimitReader(input, maxInput+1))
	if err != nil || len(body) > maxInput || !models.DecodeUniqueJSONObject(body, &request, true) {
		return errors.New("invalid workload scale preflight request")
	}
	ctx, cancel := context.WithTimeout(parent, 60*time.Second)
	defer cancel()
	read := func() (operations.WorkloadScalePreview, error) {
		budget, end := context.WithTimeout(ctx, 3*time.Second)
		defer end()
		return store.ReadWorkloadScalePreview(budget, token, project, request.OwnershipRevision, request.WorkloadScaleInput)
	}
	before, err := read()
	if err != nil {
		return errors.New("workload scale preflight target is invalid, stale, or unauthorized")
	}
	var profiles map[string]string
	if err := LoadPrivateProfile(profilesPath, &profiles); err != nil {
		return errors.New("workload scale preflight worker profile map is unavailable")
	}
	client, err := connectWorkloadScaler(ctx, before.Binding, profiles[before.Binding.CredentialRef], request.Region, request.AssetID, true)
	if err != nil {
		return errors.New("workload scale preflight worker credentials do not match the target")
	}
	defer client.CloseIdleConnections()
	client.SetReadBudget(store.WorkloadScalePreviewReadGuard(project, token, request.OwnershipRevision, request.WorkloadScaleInput, before))
	var expectedGitVersion string
	if before.Binding.Provider == provider.KubernetesSite {
		expectedGitVersion = before.ClusterVersion.Version
	}
	check, gitVersion, checkErr := client.CheckWorkloadScaleAccess(ctx, before.Change, expectedGitVersion)
	after, err := read()
	if err != nil || before != after {
		return errors.New("workload scale preflight target or authorization changed during verification")
	}
	report := operations.WorkloadScalePreflightReport{Version: 1, Tenant: project.Tenant, Project: project.Project, Provider: before.Binding.Provider,
		Account: request.Account, Region: request.Region, Cluster: request.AssetID, Snapshot: request.Snapshot,
		CredentialRevision: before.Binding.Revision, OwnershipRevision: request.OwnershipRevision,
		Change:        operations.WorkloadScalePreflightChange{WorkloadScaleTarget: before.Change.WorkloadScaleTarget, Current: &before.Change.Current, Desired: &before.Change.Desired},
		BuildRevision: models.CurrentBuildRevision(), CheckedAt: time.Now().UTC(), Passed: checkErr == nil, Check: check, KubernetesGitVersion: gitVersion}
	if before.ClusterVersion.Version != "" {
		report.ClusterVersion = &before.ClusterVersion
	}
	if checkErr != nil {
		var failure *provider.Failure
		report.Failure = provider.Transient
		if errors.As(checkErr, &failure) {
			report.Failure = failure.Kind
		}
	}
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return err
	}
	if checkErr != nil {
		return errors.New("workload scale preflight failed")
	}
	return nil
}
