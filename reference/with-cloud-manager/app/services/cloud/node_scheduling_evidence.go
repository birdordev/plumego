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

func RunNodeSchedulingEvidence(parent context.Context, store operations.Store, project identity.Scope, token, profilesPath, operation string,
	workloads operations.NodeRecoveryWorkloads, output io.Writer,
) error {
	if !workloads.Valid() {
		return errors.New("invalid node recovery workloads")
	}
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	read := func() (operations.NodeSchedulingEvidenceTarget, error) {
		budget, end := context.WithTimeout(ctx, 3*time.Second)
		defer end()
		return store.ReadNodeSchedulingEvidenceTarget(budget, token, project, operation)
	}
	before, err := read()
	if err != nil {
		return errors.New("node scheduling evidence target is invalid, stale, or unauthorized")
	}
	if before.Intent.Unschedulable && len(workloads) != 0 {
		return errors.New("workload recovery evidence requires a successful uncordon operation")
	}
	var profiles map[string]string
	if err := LoadPrivateProfile(profilesPath, &profiles); err != nil {
		return errors.New("node scheduling evidence profile map is unavailable")
	}
	profile := profiles[before.Binding.CredentialRef]
	client, err := connectNodeScheduler(before.Binding, profile, before.Region, before.Cluster, false)
	if err != nil {
		return errors.New("node scheduling evidence reader does not match the target")
	}
	defer client.CloseIdleConnections()
	beforeRead := store.NodeSchedulingEvidenceReadGuard(project, token, operation, before)
	client.SetReadBudget(beforeRead)
	started := time.Now().UTC()
	if started.Before(before.Lifecycle.Complete.RecordedAt) || started.Before(before.InventoryVersion.ObservedAt) {
		return errors.New("node scheduling evidence clock precedes authoritative observations")
	}
	change := before.Intent.NodeSchedulingChange
	observation, version, recovery, readErr := readNodeSchedulingAndRecovery(ctx, client, before, profile, operation, workloads, beforeRead)
	checked := time.Now().UTC()
	after, err := read()
	if err != nil || !before.Matches(after) {
		return errors.New("node scheduling evidence target or authorization changed during verification")
	}
	report := operations.NodeSchedulingEvidenceReport{
		Version: operations.NodeSchedulingEvidenceVersion, Tenant: project.Tenant, Project: project.Project, Operation: operation,
		Provider: before.Binding.Provider, Account: before.Account, Region: before.Region, Cluster: before.Cluster,
		Intent: before.Intent, Lifecycle: before.Lifecycle, InventoryVersion: before.InventoryVersion,
		KubernetesGitVersion: version, BuildRevision: models.CurrentBuildRevision(), StartedAt: started, CheckedAt: checked,
	}
	if readErr == nil {
		report.Observation = &observation
		report.WorkloadRecovery = recovery
		report.Passed = version == before.Intent.KubernetesVersion && observation.Matches(change, operation) && workloads.Match(recovery)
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
		return errors.New("node scheduling evidence was not verified")
	}
	return nil
}
