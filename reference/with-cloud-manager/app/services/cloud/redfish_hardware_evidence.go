package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

type RedfishHardwareEvidence struct {
	Version            int                         `json:"version"`
	Tenant             string                      `json:"tenant"`
	Project            string                      `json:"project"`
	Provider           string                      `json:"provider"`
	Account            string                      `json:"account"`
	Site               string                      `json:"site"`
	CredentialRevision int64                       `json:"credential_revision,string"`
	OwnershipRevision  int64                       `json:"ownership_revision,string"`
	BuildRevision      string                      `json:"build_revision"`
	StartedAt          time.Time                   `json:"started_at"`
	CheckedAt          time.Time                   `json:"checked_at"`
	Observation        redfish.HardwareObservation `json:"observation"`
}

func RunRedfishHardwareEvidence(parent context.Context, store inventory.Store, args []string, token, profilePath string, output io.Writer) error {
	if !ValidRedfishHardwareEvidenceArgs(args) {
		return errors.New("usage: cloud-manager verify-redfish-hardware TENANT PROJECT ACCOUNT SITE SYSTEM_UUID")
	}
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	project := identity.Scope{Tenant: args[0], Project: args[1]}
	account, site, system := args[2], args[3], args[4]
	read := func() (inventory.BareMetalEvidenceTarget, error) {
		budget, done := context.WithTimeout(ctx, 3*time.Second)
		defer done()
		return store.ReadBareMetalEvidenceTarget(budget, project, token, account, site, system)
	}
	before, err := read()
	if err != nil {
		return errors.New("redfish evidence target is invalid, stale, or unauthorized")
	}
	var profile RedfishProfile
	if err := LoadPrivateProfile(profilePath, &profile); err != nil {
		return errors.New("redfish evidence reader profile is unavailable")
	}
	if !profile.matches(before.Binding, false) || profile.Site != site || profile.AllowPower || profile.AllowPXE {
		return errors.New("redfish evidence reader does not match the target")
	}
	started := time.Now().UTC()
	client, err := redfish.ConnectWithReadBudget(ctx, profile.Config, nil, func(ctx context.Context, identityCheck bool) error {
		return waitRedfishEvidenceRead(ctx, store, before, token, identityCheck)
	})
	if err != nil {
		return errors.New("redfish evidence reader could not verify the service")
	}
	defer client.Close()

	scope := provider.Scope{Provider: provider.Redfish, RemoteIdentity: before.Binding.RemoteIdentity, Region: site, Kind: provider.BareMetal}
	result, err := client.ReadHardwareObservation(ctx, scope, system)
	if err != nil {
		return errors.New("redfish hardware observation was not verified")
	}
	checked := time.Now().UTC()
	after, err := read()
	if err != nil || before != after || checked.Before(started) {
		return errors.New("redfish evidence target or authorization changed during verification")
	}
	return json.NewEncoder(output).Encode(RedfishHardwareEvidence{
		Version: 1, Tenant: project.Tenant, Project: project.Project, Provider: provider.Redfish, Account: account, Site: site,
		CredentialRevision: before.Asset.CredentialRevision, OwnershipRevision: before.Asset.OwnershipRevision,
		BuildRevision: models.CurrentBuildRevision(), StartedAt: started, CheckedAt: checked, Observation: result,
	})
}

func waitRedfishEvidenceRead(ctx context.Context, store inventory.Store, target inventory.BareMetalEvidenceTarget, token string, identityCheck bool) error {
	for {
		wait, err := store.ReserveBareMetalEvidenceRead(ctx, target, token, identityCheck)
		if err != nil {
			return err
		}
		if wait == 0 {
			return ctx.Err()
		}
		deadline, bounded := ctx.Deadline()
		if !bounded || time.Until(deadline) <= wait {
			return &provider.Failure{Kind: provider.Throttled, RetryAfter: wait}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

func ValidRedfishHardwareEvidenceArgs(args []string) bool {
	if len(args) != 5 {
		return false
	}
	for _, arg := range args {
		if !models.ValidRequestSegment(arg) {
			return false
		}
	}
	return redfish.SupportsInventory(args[3], provider.BareMetal) && redfish.ValidUUID(args[4])
}
