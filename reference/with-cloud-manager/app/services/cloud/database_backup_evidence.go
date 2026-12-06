package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func RunDatabaseBackupEvidence(parent context.Context, store operations.Store, project identity.Scope, token, operation, profilesPath string,
	transport http.RoundTripper, output io.Writer,
) error {
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	read := func(ctx context.Context) (operations.DatabaseBackupEvidenceTarget, error) {
		budget, end := context.WithTimeout(ctx, 3*time.Second)
		defer end()
		return store.ReadDatabaseBackupEvidenceTarget(budget, token, project, operation)
	}
	target, err := read(ctx)
	if err != nil {
		return errors.New("database backup evidence target is invalid, stale, or unauthorized")
	}
	profile, ok := readOperationEvidenceProfile(profilesPath, target.Binding)
	if !ok {
		return errors.New("database backup evidence reader does not match the target binding")
	}
	guard := func(ctx context.Context, _ bool) error {
		current, err := read(ctx)
		if err != nil || !target.Matches(current) {
			return identity.ErrAccountStale
		}
		return nil
	}
	started := time.Now().UTC()
	if started.Before(target.Lifecycle.Complete.RecordedAt) {
		return errors.New("database backup evidence clock precedes the terminal event")
	}
	profile.AllowDatabaseBackup = false
	client, err := publiccloud.ConnectWithReadBudget(ctx, target.Binding.Provider, profile.Config, transport, guard)
	if err != nil || client.Identity() != target.Binding.RemoteIdentity {
		return errors.New("database backup evidence reader identity was not verified")
	}
	defer client.CloseIdleConnections()
	scope := provider.Scope{Provider: target.Binding.Provider, RemoteIdentity: target.Binding.RemoteIdentity, Region: target.Region, Kind: provider.DatabaseInstance}
	status, backupID, readErr := client.ObserveDatabaseBackup(ctx, scope, target.Change, target.Lifecycle.Dispatch.RecordedAt, target.Receipt)
	intent := target.Intent.DatabaseBackupEvidenceIntent
	report := operations.ManagedBackupEvidenceReport{Version: operations.ManagedBackupEvidenceVersion, Tenant: project.Tenant, Project: project.Project,
		Operation: operation, Provider: scope.Provider, ProviderAPIVersion: intent.APIVersion(scope.Provider, target.AssetID),
		Account: target.Account, Region: target.Region, AssetID: target.AssetID, DatabaseBackup: &intent, Lifecycle: target.Lifecycle,
		BuildRevision: models.CurrentBuildRevision(), StartedAt: started, CheckedAt: time.Now().UTC()}
	var failure *provider.Failure
	switch {
	case errors.As(readErr, &failure):
		report.Failure = failure.Kind
	case readErr != nil:
		report.Failure = provider.Transient
	case status != provider.ActionSucceeded || backupID != target.Intent.BackupID:
		report.Failure = provider.PreconditionFailed
	default:
		report.BackupFingerprint, report.Passed = target.Intent.EvidenceFingerprint(target.Receipt.RequestID), true
	}
	if err := guard(ctx, false); err != nil {
		return errors.New("database backup evidence target or authorization changed during verification")
	}
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return err
	}
	if !report.Passed {
		return errors.New("database backup evidence was not verified")
	}
	return nil
}
