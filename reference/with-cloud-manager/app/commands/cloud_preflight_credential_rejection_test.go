package commands

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestCloudPreflightCredentialRejectionRequiresAnAuthenticatedDifferentAccount(t *testing.T) {
	for _, vendor := range []struct {
		name, region, target, alternate, third, host string
	}{
		{provider.TencentCVM, "ap-guangzhou", "100000000001", "100000000003", "100000000004", "sts.tencentcloudapi.com"},
		{provider.AlibabaECS, "cn-hangzhou", "100000000002", "100000000003", "100000000004", "sts.aliyuncs.com"},
		{provider.HuaweiECS, "cn-north-4", preflightFixtureDomain + ":" + preflightFixtureProject,
			preflightFixtureDomain + ":" + strings.Repeat("a", 32), strings.Repeat("b", 32) + ":" + strings.Repeat("a", 32), "iam.myhuaweicloud.com"},
	} {
		t.Run(vendor.name, func(t *testing.T) {
			target := cloudPreflightCase{Provider: vendor.name, ExpectedIdentity: vendor.target}
			alternate := cloudPreflightCase{Name: "sandbox-alternate", ExpectedIdentity: vendor.alternate}
			const key, token = "fixture-alternate-key", "fixture-alternate-huawei-token"
			profile := publiccloud.Config{AccountID: alternate.ExpectedIdentity, Regions: []string{vendor.region},
				AccessKeyID: key, AccessKeySecret: "fixture-alternate-secret"}
			if vendor.name == provider.HuaweiECS {
				profile.AccountID, profile.ProjectID, _ = strings.Cut(alternate.ExpectedIdentity, ":")
				profile.AccessKeyID, profile.AccessKeySecret, profile.IAMToken = "", "", token
			}
			for _, scenario := range []struct {
				name, observed, issue string
				status                int
				expired               bool
			}{
				{"approved-alternate", vendor.alternate, "", http.StatusOK, false},
				{"unrelated-account", vendor.third, "identity_mismatch_unverified", http.StatusOK, false},
				{"accepted-target", vendor.target, "mismatched_identity_accepted", http.StatusOK, false},
				{"remote-denied", "", "identity_mismatch_unverified", http.StatusUnauthorized, false},
				{"missing-identity", "", "identity_mismatch_unverified", http.StatusOK, false},
				{"expired", vendor.alternate, "identity_mismatch_unverified", http.StatusOK, true},
			} {
				if scenario.expired && vendor.name != provider.HuaweiECS {
					continue
				}
				t.Run(scenario.name, func(t *testing.T) {
					calls := 0
					transport := preflightRoundTrip(func(r *http.Request) (*http.Response, error) {
						calls++
						if r.URL.Scheme != "https" || r.URL.Host != vendor.host {
							t.Fatalf("unexpected non-identity destination: %s", r.URL.Host)
						}
						if vendor.name == provider.HuaweiECS {
							if r.Method != http.MethodGet || r.URL.Path != "/v3/auth/tokens" ||
								r.Header.Get("X-Auth-Token") != token || r.Header.Get("X-Subject-Token") != token {
								t.Fatal("probe did not use the isolated alternate IAM credential")
							}
						} else {
							separator := "/"
							if vendor.name == provider.AlibabaECS {
								separator = ","
							}
							if !strings.Contains(r.Header.Get("Authorization"), "Credential="+key+separator) ||
								(r.Header.Get("X-TC-Action") != "GetCallerIdentity" && r.Header.Get("X-ACS-Action") != "GetCallerIdentity") {
								t.Fatal("probe did not use the isolated alternate STS credential")
							}
						}
						body := fixtureIdentityResponse(vendor.name, scenario.observed, scenario.expired)
						return &http.Response{StatusCode: scenario.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
					})
					result := checkCloudPreflightCredentialRejection(t.Context(), target, alternate, profile, transport)
					if result.CredentialCase != alternate.Name || result.Passed != (scenario.issue == "") ||
						result.Issue != scenario.issue || result.IdentityRequests != 1 || calls != 1 {
						t.Fatalf("credential probe = %+v, calls = %d", result, calls)
					}
				})
			}
		})
	}
}

func fixtureIdentityResponse(vendor, observed string, expired bool) string {
	switch vendor {
	case provider.TencentCVM:
		return fmt.Sprintf(`{"Response":{"AccountId":%q,"PrincipalId":"fixture"}}`, observed)
	case provider.AlibabaECS:
		return fmt.Sprintf(`{"AccountId":%q}`, observed)
	case provider.HuaweiECS:
		expires := time.Now().UTC().Add(time.Hour)
		if expired {
			expires = expires.Add(-2 * time.Hour)
		}
		domain, project, _ := strings.Cut(observed, ":")
		return fmt.Sprintf(`{"token":{"expires_at":%q,"project":{"id":%q,"domain":{"id":%q}}}}`,
			expires.Format(time.RFC3339), project, domain)
	default:
		return "{}"
	}
}

func TestCloudPreflightCredentialRejectionRequiresExplicitPair(t *testing.T) {
	minimum := 0
	base := cloudPreflightCase{Name: "primary", Account: "sandbox-a", Provider: provider.TencentCVM, CredentialRef: "safe-a",
		ExpectedIdentity: "100000000001", Region: "ap-guangzhou", Kind: provider.Instance, MinimumObjects: &minimum, MaxRequests: 2}
	for _, scenario := range []struct {
		name string
		edit func(*cloudPreflightManifest)
	}{
		{"paired", nil},
		{"unknown", func(m *cloudPreflightManifest) { m.Cases[0].MismatchedCredentialCase = "missing" }},
		{"same-case", func(m *cloudPreflightManifest) { m.Cases[0].MismatchedCredentialCase = "primary" }},
		{"same-identity", func(m *cloudPreflightManifest) { m.Cases[1].ExpectedIdentity = m.Cases[0].ExpectedIdentity }},
		{"cross-provider", func(m *cloudPreflightManifest) { m.Cases[1].Provider = provider.AlibabaECS }},
		{"not-area-bound", func(m *cloudPreflightManifest) {
			m.Version, m.Tenant, m.Project = 2, "", ""
			m.Cases[0].Account, m.Cases[1].Account = "", ""
		}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			main, peer := base, base
			main.MismatchedCredentialCase = "alternate"
			peer.Name, peer.Account, peer.CredentialRef, peer.ExpectedIdentity = "alternate", "sandbox-b", "safe-b", "100000000003"
			manifest := cloudPreflightManifest{Version: 3, Tenant: "lab", Project: "compute", Cases: []cloudPreflightCase{main, peer}}
			if scenario.edit != nil {
				scenario.edit(&manifest)
			}
			if _, err := readCloudPreflightManifest(marshalReleasePreflightFixture(t, manifest)); (err == nil) != (scenario.edit == nil) {
				t.Fatalf("unexpected manifest validity: %v", err)
			}
		})
	}
}
