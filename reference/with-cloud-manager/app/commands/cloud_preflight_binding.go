package commands

import (
	"context"
	"io"
	"maps"
	"net/http"
	"slices"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
)

type cloudPreflightBindingSource struct {
	scope identity.Scope
	read  func(context.Context, []string) (identity.CloudAccountBindingSnapshot, error)
}

type cloudPreflightProjectBinding struct {
	Tenant    string                           `json:"tenant"`
	Project   string                           `json:"project"`
	Revisions map[string]int64                 `json:"account_revisions"`
	Recovery  *dbschema.OperationRecoveryState `json:"recovery,omitempty"`
}

// RunProjectCloudPreflight 将厂商读取绑定到项目可见的云账号及当前代次。
func RunProjectCloudPreflight(ctx context.Context, admin identity.AccountAdmin, scope identity.Scope, token string,
	getenv func(string) string, input io.Reader, output io.Writer, transport http.RoundTripper) error {
	source := cloudPreflightBindingSource{scope: scope, read: func(ctx context.Context, accounts []string) (identity.CloudAccountBindingSnapshot, error) {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		return admin.ReadCloudAccountBindings(ctx, token, scope, accounts)
	}}
	return runCloudPreflight(ctx, getenv, input, output, transport, &source)
}

func (m cloudPreflightManifest) accounts() []string {
	accounts := make(map[string]struct{}, len(m.Cases))
	for _, entry := range m.Cases {
		accounts[entry.Account] = struct{}{}
	}
	return slices.Sorted(maps.Keys(accounts))
}

func (m cloudPreflightManifest) matchesAccountBindings(bindings map[string]identity.CloudAccountBinding) bool {
	for _, entry := range m.Cases {
		binding := bindings[entry.Account]
		if binding.Provider != entry.Provider || binding.RemoteIdentity != entry.ExpectedIdentity || binding.CredentialRef != entry.CredentialRef ||
			binding.Revision <= 0 || (binding.Mode != "read_only" && binding.Mode != "write_enabled") ||
			(entry.requiresAccountOwnership() && binding.OwnerProject != m.Project) {
			return false
		}
	}
	return true
}

func (c cloudPreflightCase) hasRedfishHardwareProbes() bool {
	return c.RedfishChassis != nil || c.RedfishTemperature != nil || c.RedfishMemory != nil ||
		c.RedfishProcessors != nil || c.RedfishStorage != nil || c.RedfishNetwork != nil || c.RedfishFirmware != nil
}

func (c cloudPreflightCase) requiresAccountOwnership() bool {
	return c.hasRedfishHardwareProbes() || c.hasSiteSnapshotProbes()
}

func (m cloudPreflightManifest) requiresAccountOwnership() bool {
	return slices.ContainsFunc(m.Cases, cloudPreflightCase.requiresAccountOwnership)
}

func makeCloudPreflightProjectBinding(scope identity.Scope, snapshot identity.CloudAccountBindingSnapshot) *cloudPreflightProjectBinding {
	binding := &cloudPreflightProjectBinding{Tenant: scope.Tenant, Project: scope.Project, Recovery: &snapshot.Recovery,
		Revisions: make(map[string]int64, len(snapshot.Accounts))}
	for id, account := range snapshot.Accounts {
		binding.Revisions[id] = account.Revision
	}
	return binding
}
