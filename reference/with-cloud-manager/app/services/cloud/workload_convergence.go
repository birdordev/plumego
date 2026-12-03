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
	"with-cloud-manager/internal/provider/kubernetes"
)

func RunWorkloadConvergence(parent context.Context, store operations.Store, project identity.Scope, token, profilesPath, operation string,
	output io.Writer,
) error {
	ctx, cancel := context.WithTimeout(parent, 60*time.Second)
	defer cancel()
	read := func() (operations.WorkloadConvergenceTarget, error) {
		budget, end := context.WithTimeout(ctx, 3*time.Second)
		defer end()
		return store.ReadWorkloadConvergenceTarget(budget, token, project, operation)
	}
	before, err := read()
	if err != nil {
		return errors.New("workload convergence target is invalid, stale, or unauthorized")
	}
	var profiles map[string]string
	if err := LoadPrivateProfile(profilesPath, &profiles); err != nil {
		return errors.New("workload convergence worker profile map is unavailable")
	}
	_, reader, err := loadWorkloadReaderProfile(ctx, before.Binding, profiles[before.Binding.CredentialRef], before.Region, before.Cluster)
	if err != nil {
		return errors.New("workload convergence read-only credentials do not match the target")
	}
	client, err := kubernetes.NewClient(reader.Config)
	if err != nil {
		return errors.New("workload convergence read-only Kubernetes configuration is invalid")
	}
	defer client.CloseIdleConnections()
	client.SetReadBudget(store.WorkloadConvergenceReadGuard(project, token, operation, before))
	started := time.Now().UTC()
	if started.Before(before.CompletedAt) {
		return errors.New("workload convergence clock precedes operation completion")
	}
	var observation provider.WorkloadConvergence
	var readErr error
	var gitVersion string
	if before.Binding.Provider == provider.KubernetesSite {
		observation, readErr = client.ReadWorkloadConvergenceAtVersion(ctx, before.Change.WorkloadScaleTarget, before.Admission.KubernetesVersion)
		if readErr == nil {
			gitVersion = before.Admission.KubernetesVersion
		}
	} else {
		observation, readErr = client.ReadWorkloadConvergence(ctx, before.Change.WorkloadScaleTarget)
	}
	checked := time.Now().UTC()
	after, err := read()
	if err != nil || before != after {
		return errors.New("workload convergence target or authorization changed during verification")
	}
	report := operations.WorkloadConvergenceReport{Version: operations.WorkloadConvergenceReportVersion, Tenant: project.Tenant, Project: project.Project, Operation: operation,
		Provider: before.Binding.Provider, Account: before.Account, Region: before.Region, Cluster: before.Cluster,
		Admission: before.Admission, ClusterVersion: before.ClusterVersion, KubernetesGitVersion: gitVersion, BuildRevision: models.CurrentBuildRevision(),
		Change: operations.WorkloadScalePreflightChange{WorkloadScaleTarget: before.Change.WorkloadScaleTarget, Current: &before.Change.Current,
			Desired: &before.Change.Desired}, StartedAt: started, CheckedAt: checked}
	if readErr == nil {
		report.Observation, report.Passed = &observation, observation.Matches(before.Change.Kind, before.Change.Desired)
	} else {
		var failure *provider.Failure
		report.Failure = provider.Transient
		if errors.As(readErr, &failure) {
			report.Failure = failure.Kind
		}
	}
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return err
	}
	if !report.Passed {
		return errors.New("workload convergence was not verified")
	}
	return nil
}
