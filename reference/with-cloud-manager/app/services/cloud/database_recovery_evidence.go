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

func RunDatabaseRecoveryEvidence(parent context.Context, store operations.Store, project identity.Scope, token, operation, profilesPath string,
	transport http.RoundTripper, output io.Writer,
) error {
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	read := func(ctx context.Context) (operations.DatabaseRecoveryEvidenceTarget, error) {
		budget, end := context.WithTimeout(ctx, 3*time.Second)
		defer end()
		return store.ReadDatabaseRecoveryEvidenceTarget(budget, token, project, operation)
	}
	target, err := read(ctx)
	if err != nil {
		return errors.New("database recovery evidence target is invalid, stale, or unauthorized")
	}
	profile, ok := readOperationEvidenceProfile(profilesPath, target.Binding)
	if !ok {
		return errors.New("database recovery evidence reader does not match the target binding")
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
		return errors.New("database recovery evidence clock precedes the terminal event")
	}
	client, err := publiccloud.ConnectWithReadBudget(ctx, target.Binding.Provider, profile.Config, transport, guard)
	if err != nil || client.Identity() != target.Binding.RemoteIdentity {
		return errors.New("database recovery evidence reader identity was not verified")
	}
	defer client.CloseIdleConnections()
	scope := provider.Scope{Provider: target.Binding.Provider, RemoteIdentity: target.Binding.RemoteIdentity, Region: target.Region, Kind: provider.DatabaseInstance}
	object, readErr := client.ObserveDatabaseRecovery(ctx, scope, target.Spec, operation, target.Receipt)
	report := operations.DatabaseRecoveryEvidenceReport{Version: operations.DatabaseRecoveryEvidenceVersion, Tenant: project.Tenant, Project: project.Project,
		Operation: operation, Provider: scope.Provider, ProviderAPIVersion: target.Intent.APIVersion(scope.Provider, target.AssetID),
		Account: target.Account, Region: target.Region, AssetID: target.AssetID, Intent: target.Intent, Lifecycle: target.Lifecycle,
		BuildRevision: models.CurrentBuildRevision(), StartedAt: started, CheckedAt: time.Now().UTC()}
	var failure *provider.Failure
	switch {
	case errors.As(readErr, &failure):
		report.Failure = failure.Kind
	case readErr != nil:
		report.Failure = provider.Transient
	case object.ID != target.Intent.TargetID || !object.ValidDatabase() || object.Database.Engine != target.Intent.Engine || object.Database.Product != target.Product:
		report.Failure = provider.PreconditionFailed
	default:
		report.ReadbackFingerprint, report.Passed = target.Intent.ReadbackFingerprint(target.Receipt.RequestID), true
	}
	if err := guard(ctx, false); err != nil {
		return errors.New("database recovery evidence target or authorization changed during verification")
	}
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return err
	}
	if !report.Passed {
		return errors.New("database recovery evidence was not verified")
	}
	return nil
}
