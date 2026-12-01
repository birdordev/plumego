package commands

import (
	"context"
	"net/http"
	"strings"

	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

type cloudPreflightCredentialRejection struct {
	CredentialCase   string `json:"credential_case"`
	IdentityRequests int    `json:"identity_requests"`
	Passed           bool   `json:"passed"`
	Issue            string `json:"issue,omitempty"`
}

func verifyCloudPreflightCredentialRejections(ctx context.Context, manifest cloudPreflightManifest, profiles map[string]preflightProfile,
	results []cloudPreflightResult, transport http.RoundTripper) bool {
	cases := make(map[string]cloudPreflightCase, len(manifest.Cases))
	for _, entry := range manifest.Cases {
		cases[entry.Name] = entry
	}
	passed := true
	for i, entry := range manifest.Cases {
		if entry.MismatchedCredentialCase == "" {
			continue
		}
		alternate := cases[entry.MismatchedCredentialCase]
		result := checkCloudPreflightCredentialRejection(ctx, entry, alternate, profiles[alternate.profileKey()].config.Config, transport)
		results[i].CredentialRejection = &result
		results[i].Passed = result.Passed
		passed = passed && result.Passed
	}
	return passed
}

func checkCloudPreflightCredentialRejection(ctx context.Context, target, alternate cloudPreflightCase, profile publiccloud.Config,
	transport http.RoundTripper) cloudPreflightCredentialRejection {
	result := cloudPreflightCredentialRejection{CredentialCase: alternate.Name, Issue: "identity_mismatch_unverified"}
	profile.AccountID = target.ExpectedIdentity
	if target.Provider == provider.HuaweiECS {
		profile.AccountID, profile.ProjectID, _ = strings.Cut(target.ExpectedIdentity, ":")
	}
	_, err := publiccloud.ConnectWithReadBudget(ctx, target.Provider, profile, transport, func(callCtx context.Context, identityRequest bool) error {
		if err := callCtx.Err(); err != nil {
			return err
		}
		if !identityRequest || result.IdentityRequests != 0 {
			return errPreflightBudget
		}
		result.IdentityRequests++
		return nil
	})
	switch {
	case err == nil:
		result.Issue = "mismatched_identity_accepted"
	case result.IdentityRequests == 1 && publiccloud.IsObservedIdentityMismatch(err, alternate.ExpectedIdentity):
		result.Issue = ""
		result.Passed = true
	}
	return result
}
