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

func RunNodeDrainEvidence(parent context.Context, store operations.Store, project identity.Scope, token, profilesPath, operation string, output io.Writer) error {
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	read := func() (operations.NodeDrainEvidenceTarget, error) {
		budget, end := context.WithTimeout(ctx, 3*time.Second)
		defer end()
		return store.ReadNodeDrainEvidenceTarget(budget, token, project, operation)
	}
	before, err := read()
	if err != nil {
		return errors.New("node drain evidence target is invalid, stale, or unauthorized")
	}
	var profiles map[string]string
	if err := LoadPrivateProfile(profilesPath, &profiles); err != nil {
		return errors.New("node drain evidence profile map is unavailable")
	}
	client, err := connectNodeDrainSite(before.Binding, profiles[before.Binding.CredentialRef], before.Region, before.Cluster)
	if err != nil {
		return errors.New("node drain evidence reader does not match the target")
	}
	defer client.CloseIdleConnections()
	client.SetReadBudget(store.NodeDrainEvidenceReadGuard(project, token, operation, before))
	approved := make([]provider.PodEvictionTarget, len(before.Steps))
	for i, step := range before.Steps {
		approved[i] = provider.PodEvictionTarget{Node: before.Plan.NodeDrainTarget,
			Namespace: step.Namespace, Name: step.Name, UID: step.UID}
	}
	started := time.Now().UTC()
	if started.Before(before.Lifecycle.Complete.RecordedAt) || started.Before(before.InventoryVersion.ObservedAt) {
		return errors.New("node drain evidence clock precedes authoritative observations")
	}
	observation, version, readErr := client.ReadNodeDrainEvidence(ctx, before.Plan.NodeDrainTarget, approved)
	checked := time.Now().UTC()
	after, err := read()
	if err != nil || !before.Matches(after) {
		return errors.New("node drain evidence target or authorization changed during verification")
	}
	report := operations.NodeDrainEvidenceReport{
		Version: operations.NodeDrainEvidenceVersion, Tenant: project.Tenant, Project: project.Project, Operation: operation,
		Provider: before.Binding.Provider, Account: before.Account, Region: before.Region, Cluster: before.Cluster,
		Plan: before.Plan, Steps: before.Steps, Lifecycle: before.Lifecycle, InventoryVersion: before.InventoryVersion,
		KubernetesGitVersion: version, BuildRevision: models.CurrentBuildRevision(), StartedAt: started, CheckedAt: checked,
	}
	if readErr == nil {
		report.Observation = &observation
		report.Passed = version == before.Plan.KubernetesVersion && observation.Matches(before.Plan.NodeDrainTarget)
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
		return errors.New("node drain evidence was not verified")
	}
	return nil
}
