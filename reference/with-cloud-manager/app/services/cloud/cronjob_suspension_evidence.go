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

func RunCronJobSuspensionEvidence(parent context.Context, store operations.Store, project identity.Scope, token, profilesPath, operation string,
	output io.Writer,
) error {
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	read := func() (operations.CronJobSuspensionEvidenceTarget, error) {
		budget, end := context.WithTimeout(ctx, 3*time.Second)
		defer end()
		return store.ReadCronJobSuspensionEvidenceTarget(budget, token, project, operation)
	}
	before, err := read()
	if err != nil {
		return errors.New("cronjob suspension evidence target is invalid, stale, or unauthorized")
	}
	var profiles map[string]string
	if err := LoadPrivateProfile(profilesPath, &profiles); err != nil {
		return errors.New("cronjob suspension evidence profile map is unavailable")
	}
	client, err := connectCronJobSuspender(ctx, before.Binding, profiles[before.Binding.CredentialRef], before.Region, before.Cluster, false)
	if err != nil {
		return errors.New("cronjob suspension evidence reader does not match the target")
	}
	defer client.CloseIdleConnections()
	client.SetReadBudget(store.CronJobSuspensionEvidenceReadGuard(project, token, operation, before))
	started := time.Now().UTC()
	if started.Before(before.Lifecycle.Complete.RecordedAt) || started.Before(before.InventoryVersion.ObservedAt) {
		return errors.New("cronjob suspension evidence clock precedes authoritative observations")
	}
	change := before.Intent.CronJobSuspensionChange
	observation, readErr := client.ReadCronJobSuspensionEvidence(ctx, change, operation, before.Intent.KubernetesVersion)
	checked := time.Now().UTC()
	after, err := read()
	if err != nil || !before.Matches(after) {
		return errors.New("cronjob suspension evidence target or authorization changed during verification")
	}
	report := operations.CronJobSuspensionEvidenceReport{
		Version: operations.CronJobSuspensionEvidenceVersion, Tenant: project.Tenant, Project: project.Project, Operation: operation,
		Provider: before.Binding.Provider, Account: before.Account, Region: before.Region, Cluster: before.Cluster,
		Intent: before.Intent, Lifecycle: before.Lifecycle, InventoryVersion: before.InventoryVersion,
		BuildRevision: models.CurrentBuildRevision(), StartedAt: started, CheckedAt: checked,
	}
	if readErr == nil {
		report.Observation = &observation
		report.KubernetesGitVersion = before.Intent.KubernetesVersion
		report.Passed = observation.Matches(change, operation)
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
		return errors.New("cronjob suspension evidence was not verified")
	}
	return nil
}
