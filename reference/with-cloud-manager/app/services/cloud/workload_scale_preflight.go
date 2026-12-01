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

type workloadScalePreflightReport struct {
	Version            int                          `json:"version"`
	Tenant             string                       `json:"tenant"`
	Project            string                       `json:"project"`
	Provider           string                       `json:"provider"`
	Account            string                       `json:"account"`
	Region             string                       `json:"region"`
	Cluster            string                       `json:"cluster_id"`
	Snapshot           string                       `json:"snapshot"`
	CredentialRevision int64                        `json:"credential_revision"`
	OwnershipRevision  int64                        `json:"ownership_revision"`
	Change             provider.WorkloadScaleChange `json:"workload_scale"`
	BuildRevision      string                       `json:"build_revision,omitempty"`
	CheckedAt          time.Time                    `json:"checked_at"`
	Passed             bool                         `json:"passed"`
	Check              string                       `json:"check"`
	Failure            provider.FailureKind         `json:"failure,omitempty"`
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
	client, err := connectWorkloadScaler(ctx, before.Binding, profiles[before.Binding.CredentialRef], request.Region, request.AssetID)
	if err != nil {
		return errors.New("workload scale preflight worker credentials do not match the target")
	}
	defer client.CloseIdleConnections()
	check, checkErr := client.CheckWorkloadScaleAccess(ctx, before.Change)
	after, err := read()
	if err != nil || before != after {
		return errors.New("workload scale preflight target or authorization changed during verification")
	}
	report := workloadScalePreflightReport{Version: 1, Tenant: project.Tenant, Project: project.Project, Provider: before.Binding.Provider,
		Account: request.Account, Region: request.Region, Cluster: request.AssetID, Snapshot: request.Snapshot,
		CredentialRevision: before.Binding.Revision, OwnershipRevision: request.OwnershipRevision, Change: before.Change,
		BuildRevision: models.CurrentBuildRevision(), CheckedAt: time.Now().UTC(), Passed: checkErr == nil, Check: check}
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
