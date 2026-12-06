package cloud

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

func RunLoadBalancerTLSEvidence(parent context.Context, store operations.Store, project identity.Scope, token, profilesPath, operation string,
	output io.Writer, transport http.RoundTripper,
) error {
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	read := func(ctx context.Context) (operations.LoadBalancerTLSEvidenceTarget, error) {
		budget, end := context.WithTimeout(ctx, 3*time.Second)
		defer end()
		return store.ReadLoadBalancerTLSEvidenceTarget(budget, token, project, operation)
	}
	target, err := read(ctx)
	if err != nil {
		return errors.New("load balancer TLS evidence target is invalid, stale, or unauthorized")
	}
	var profiles map[string]string
	var profile PublicCloudProfile
	if LoadPrivateProfile(profilesPath, &profiles) != nil || LoadPrivateProfile(profiles[target.Binding.CredentialRef], &profile) != nil ||
		!profile.MatchesCredential(target.Binding.CredentialRef, target.Binding.Revision) || profile.CredentialRevision != target.Binding.Revision ||
		profile.RemoteIdentity(target.Binding.Provider) != target.Binding.RemoteIdentity {
		return errors.New("load balancer TLS evidence reader does not match the target binding")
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
		return errors.New("load balancer TLS evidence clock precedes the terminal event")
	}
	profile.AllowLoadBalancerTLSPolicy = false
	client, err := publiccloud.ConnectWithReadBudget(ctx, target.Binding.Provider, profile.Config, transport, guard)
	if err != nil || client.Identity() != target.Binding.RemoteIdentity {
		return errors.New("load balancer TLS evidence reader identity was not verified")
	}
	defer client.CloseIdleConnections()
	status, readErr := client.ObserveLoadBalancerTLSPolicy(ctx, provider.Scope{Provider: target.Binding.Provider, RemoteIdentity: target.Binding.RemoteIdentity,
		Region: target.Region, Kind: provider.LoadBalancer}, target.Change, target.Receipt)
	checked := time.Now().UTC()
	if err := guard(ctx, false); err != nil {
		return errors.New("load balancer TLS evidence target or authorization changed during verification")
	}
	report := operations.LoadBalancerTLSEvidenceReport{Version: operations.LoadBalancerTLSEvidenceVersion, Tenant: project.Tenant, Project: project.Project,
		Operation: operation, Provider: target.Binding.Provider, ProviderAPIVersion: target.Change.APIVersion(), Account: target.Account,
		Region: target.Region, AssetID: target.Change.ID, Intent: target.Intent(), Lifecycle: target.Lifecycle,
		BuildRevision: models.CurrentBuildRevision(), StartedAt: started, CheckedAt: checked}
	if target.Receipt != "" {
		digest := sha256.Sum256([]byte(target.Receipt))
		report.ReceiptSHA256 = hex.EncodeToString(digest[:])
	}
	if readErr == nil && status == provider.ActionSucceeded {
		report.ObservedPolicy, report.Passed = &target.Change.Policy, true
	} else {
		var failure *provider.Failure
		switch {
		case errors.As(readErr, &failure):
			report.Failure = failure.Kind
		case readErr != nil:
			report.Failure = provider.Transient
		default:
			report.Failure = provider.PreconditionFailed
		}
	}
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return err
	}
	if !report.Passed {
		return errors.New("load balancer TLS evidence was not verified")
	}
	return nil
}
