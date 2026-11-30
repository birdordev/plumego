package commands

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/provider"
)

const (
	preflightFixtureDomain  = "0123456789abcdef0123456789abcdef"
	preflightFixtureProject = "abcdef0123456789abcdef0123456789"
)

func TestCloudPreflightTraversesApprovedPriorityCloudScopes(t *testing.T) {
	minimum := 1
	cases := []cloudPreflightCase{
		{Name: "tencent", Provider: provider.TencentCVM, ExpectedIdentity: "100000000001", Region: "ap-guangzhou", Kind: provider.Instance, MinimumObjects: &minimum, MaxRequests: 2},
		{Name: "alibaba", Provider: provider.AlibabaECS, ExpectedIdentity: "100000000002", Region: "cn-hangzhou", Kind: provider.Instance, MinimumObjects: &minimum, MaxRequests: 3},
		{Name: "huawei", Provider: provider.HuaweiECS, ExpectedIdentity: preflightFixtureDomain + ":" + preflightFixtureProject, Region: "cn-north-4", Kind: provider.Instance, MinimumObjects: &minimum, MaxRequests: 2},
	}
	getenv := preflightFixtureProfiles(t)
	report, err := runCloudPreflightFixture(t, 1, cases, getenv, preflightFixtureTransport(t, "", nil))
	if err != nil || !report.Passed || len(report.Cases) != 3 {
		t.Fatalf("report = %+v, error = %v", report, err)
	}
	for i, result := range report.Cases {
		if !result.Passed || !result.Completed || result.Name != cases[i].Name || result.Requests != cases[i].MaxRequests ||
			result.Pages != result.Requests-1 || result.Objects != result.Pages || result.Issue != "" {
			t.Errorf("failed read-only verification: %+v", result)
		}
	}
}

func TestCloudPreflightRejectsIncompleteOrWrongScope(t *testing.T) {
	getenv := preflightFixtureProfiles(t)
	for _, tc := range []struct {
		name, expected, issue  string
		budget, minimum, calls int
		complete               bool
	}{
		{name: "unapproved identity", expected: "900000000009", budget: 3, issue: "profile_scope_mismatch"},
		{name: "different remote identity", budget: 3, calls: 1, issue: "unauthorized"},
		{name: "truncated by request budget", budget: 2, calls: 2, issue: "request_budget_exhausted"},
		{name: "stalled continuation token", budget: 3, calls: 3, issue: "cursor_not_advanced"},
		{name: "access denied on the second page", budget: 3, calls: 3, issue: "unauthorized"},
		{name: "below declared minimum", budget: 3, calls: 3, minimum: 3, complete: true, issue: "minimum_objects_not_met"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expected := tc.expected
			if expected == "" {
				expected = "100000000002"
			}
			cases := []cloudPreflightCase{{Name: "alibaba", Provider: provider.AlibabaECS, ExpectedIdentity: expected,
				Region: "cn-hangzhou", Kind: provider.Instance, MinimumObjects: &tc.minimum, MaxRequests: tc.budget}}
			attempts := 0
			report, err := runCloudPreflightFixture(t, 1, cases, getenv, preflightFixtureTransport(t, tc.name, &attempts))
			if err == nil || report.Passed || len(report.Cases) != 1 {
				t.Fatalf("rejected scope report = %+v, error = %v", report, err)
			}
			got := report.Cases[0]
			if got.Passed || got.Completed != tc.complete || got.Issue != tc.issue || got.Requests != tc.calls || attempts != tc.calls {
				t.Fatalf("case = %+v, actual calls = %d", got, attempts)
			}
		})
	}
}

func TestCloudPreflightUsesControllerCredentialsForMultipleAccounts(t *testing.T) {
	const firstRef, secondRef = "private-tc", "private-tc/team-b/reader/v2"
	const secondIdentity = "100000000003"
	minimum := 1
	cases := []cloudPreflightCase{
		{Name: "tencent-a", Provider: provider.TencentCVM, CredentialRef: firstRef, ExpectedIdentity: "100000000001",
			Region: "ap-guangzhou", Kind: provider.Instance, MinimumObjects: &minimum, MaxRequests: 2},
		{Name: "tencent-b", Provider: provider.TencentCVM, CredentialRef: secondRef, ExpectedIdentity: secondIdentity,
			Region: "ap-guangzhou", Kind: provider.Instance, MinimumObjects: &minimum, MaxRequests: 2},
		{Name: "alibaba", Provider: provider.AlibabaECS, CredentialRef: "private-ali", ExpectedIdentity: "100000000002",
			Region: "cn-hangzhou", Kind: provider.Instance, MinimumObjects: &minimum, MaxRequests: 3},
		{Name: "huawei", Provider: provider.HuaweiECS, CredentialRef: "private-hw", ExpectedIdentity: preflightFixtureDomain + ":" + preflightFixtureProject,
			Region: "cn-north-4", Kind: provider.Instance, MinimumObjects: &minimum, MaxRequests: 2},
	}
	legacyProfiles := preflightFixtureProfiles(t)
	secondPath := filepath.Join(t.TempDir(), "tencent-b.json")
	secondProfile := fmt.Sprintf(`{"credential_ref":%q,"account_id":%q,"regions":["ap-guangzhou"],
		"access_key_id":"tencent-fixture-b","access_key_secret":"private-fixture-key-b"}`, secondRef, secondIdentity)
	if err := os.WriteFile(secondPath, []byte(secondProfile), 0o600); err != nil {
		t.Fatal(err)
	}
	getenv := preflightControllerProfiles(t, map[string]string{
		firstRef: legacyProfiles("CLOUD_MANAGER_TENCENT_PROFILE"), secondRef: secondPath,
		"private-ali": legacyProfiles("CLOUD_MANAGER_ALIBABA_PROFILE"), "private-hw": legacyProfiles("CLOUD_MANAGER_HUAWEI_PROFILE"),
	})
	defaultTransport := preflightFixtureTransport(t, "", nil)
	secondCalls := 0
	transport := preflightRoundTrip(func(r *http.Request) (*http.Response, error) {
		switch r.Header.Get("X-TC-Action") {
		case "GetCallerIdentity":
			if strings.Contains(r.Header.Get("Authorization"), "Credential=tencent-fixture-b/") {
				secondCalls++
				body := fmt.Sprintf(`{"Response":{"AccountId":%q,"PrincipalId":"456"}}`, secondIdentity)
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
			}
			// 本次运行使用启动时已读取的配置，后续文件更换不影响已批准的读取。
			if err := os.Remove(secondPath); err != nil {
				t.Fatal(err)
			}
		case "DescribeInstances":
			if strings.Contains(r.Header.Get("Authorization"), "Credential=tencent-fixture-b/") {
				secondCalls++
			}
		}
		return defaultTransport.RoundTrip(r)
	})
	report, err := runCloudPreflightFixture(t, 2, cases, getenv, transport)
	if err != nil || !report.Passed || len(report.Cases) != len(cases) || secondCalls != 2 {
		t.Fatalf("multi-account report = %+v, second account calls = %d, error = %v", report, secondCalls, err)
	}
	for i, got := range report.Cases {
		if !got.Passed || got.Name != cases[i].Name || got.Requests != cases[i].MaxRequests {
			t.Errorf("case %d has incorrect identity or request totals: %+v", i, got)
		}
	}
}

func TestCloudPreflightRejectsMissingAndMisboundControllerProfiles(t *testing.T) {
	minimum := 0
	base := cloudPreflightCase{Provider: provider.TencentCVM, ExpectedIdentity: "100000000001",
		Region: "ap-guangzhou", Kind: provider.Instance, MinimumObjects: &minimum, MaxRequests: 2}
	missing, misbound, wrongAccount := base, base, base
	missing.Name, missing.CredentialRef = "missing", "private-missing"
	misbound.Name, misbound.CredentialRef = "misbound", "private-misbound"
	wrongAccount.Name, wrongAccount.CredentialRef, wrongAccount.ExpectedIdentity = "wrong-account", "private-tc", "900000000009"
	path := preflightFixtureProfiles(t)("CLOUD_MANAGER_TENCENT_PROFILE")
	getenv := preflightControllerProfiles(t, map[string]string{"private-misbound": path, "private-tc": path})
	transport := preflightRoundTrip(func(*http.Request) (*http.Response, error) {
		t.Fatal("an unbound profile reached the provider")
		return nil, nil
	})
	report, err := runCloudPreflightFixture(t, 2, []cloudPreflightCase{missing, misbound, wrongAccount}, getenv, transport)
	if err == nil || report.Passed || len(report.Cases) != 3 {
		t.Fatalf("report = %+v, error = %v", report, err)
	}
	for i, want := range []string{"profile_unavailable", "profile_reference_mismatch", "profile_scope_mismatch"} {
		if got := report.Cases[i]; got.Issue != want || got.Requests != 0 || got.Passed {
			t.Errorf("issue = %+v, want %s with no calls", got, want)
		}
	}
}

func TestCloudPreflightValidatesEntireManifestBeforeAccess(t *testing.T) {
	const valid = `{"version":1,"cases":[{"name":"scope","provider":"tencent-cvm","expected_identity":"100000000001",
		"region":"ap-guangzhou","kind":"instance","minimum_objects":0,"max_requests":2}]}`
	withRef := strings.Replace(valid, `"name":"scope"`, `"name":"scope","credential_ref":"private-tc"`, 1)
	v2 := strings.Replace(withRef, `"version":1`, `"version":2`, 1)
	for _, broken := range []string{
		strings.Replace(valid, `"version":1`, `"version":1,"Version":1`, 1),
		strings.Replace(valid, `"minimum_objects":0,`, "", 1),
		strings.Replace(valid, `"instance"`, `"region"`, 1),
		strings.Replace(valid, `"max_requests":2`, `"max_requests":257`, 1),
		valid + `{}`,
		withRef,
		strings.Replace(v2, `"private-tc"`, `null`, 1),
		strings.Replace(v2, `"private-tc"`, `"../invalid"`, 1),
	} {
		var out bytes.Buffer
		getenv := func(string) string {
			t.Fatal("an invalid manifest attempted to access credentials")
			return ""
		}
		if err := RunCloudPreflight(t.Context(), getenv, strings.NewReader(broken), &out, nil); err == nil || out.Len() != 0 {
			t.Fatalf("invalid manifest returned %v and %d report bytes", err, out.Len())
		}
	}
}

func TestCloudPreflightRejectsDuplicateScopesAndAmbiguousCredentialRefs(t *testing.T) {
	minimum := 0
	approved := cloudPreflightCase{Name: "approved", Provider: provider.TencentCVM, CredentialRef: "private-tc",
		ExpectedIdentity: "100000000001", Region: "ap-guangzhou", Kind: provider.Instance, MinimumObjects: &minimum, MaxRequests: 2}
	duplicate, wrongAccount, wrongProvider := approved, approved, approved
	duplicate.Name = "duplicate"
	wrongAccount.Name, wrongAccount.Region, wrongAccount.ExpectedIdentity = "wrong-account", "ap-shanghai", "900000000009"
	wrongProvider.Name, wrongProvider.Region, wrongProvider.Provider = "wrong-provider", "cn-hangzhou", provider.AlibabaECS
	for _, entry := range []cloudPreflightCase{duplicate, wrongAccount, wrongProvider} {
		t.Run(entry.Name, func(t *testing.T) {
			body, err := json.Marshal(cloudPreflightManifest{Version: 2, Cases: []cloudPreflightCase{approved, entry}})
			if err != nil {
				t.Fatal(err)
			}
			var output bytes.Buffer
			getenv := func(string) string {
				t.Fatal("an ambiguous manifest attempted to access credentials")
				return ""
			}
			if err := RunCloudPreflight(t.Context(), getenv, bytes.NewReader(body), &output, nil); err == nil || output.Len() != 0 {
				t.Fatalf("ambiguous manifest returned %v and %d report bytes", err, output.Len())
			}
		})
	}
}

func preflightControllerProfiles(t *testing.T, paths map[string]string) func(string) string {
	t.Helper()
	payload, err := json.Marshal(paths)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "controller-profiles.json")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	return func(env string) string {
		if env != cloud.ControllerProfilesEnv {
			t.Fatalf("unexpected lookup in controller profile mode: %q", env)
		}
		return path
	}
}

func preflightFixtureProfiles(t *testing.T) func(string) string {
	t.Helper()
	dir := t.TempDir()
	profiles := map[string]string{
		"CLOUD_MANAGER_TENCENT_PROFILE": `{"credential_ref":"private-tc","account_id":"100000000001","regions":["ap-guangzhou"],"access_key_id":"tencent-fixture","access_key_secret":"private-fixture-key"}`,
		"CLOUD_MANAGER_ALIBABA_PROFILE": `{"credential_ref":"private-ali","account_id":"100000000002","regions":["cn-hangzhou"],"access_key_id":"alibaba-fixture","access_key_secret":"private-fixture-key"}`,
		"CLOUD_MANAGER_HUAWEI_PROFILE":  fmt.Sprintf(`{"credential_ref":"private-hw","account_id":%q,"project_id":%q,"regions":["cn-north-4"],"iam_token":"private-huawei-iam-token"}`, preflightFixtureDomain, preflightFixtureProject),
	}
	for name, payload := range profiles {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
			t.Fatal(err)
		}
		profiles[name] = path
	}
	return func(name string) string { return profiles[name] }
}

func runCloudPreflightFixture(t *testing.T, version int, cases []cloudPreflightCase, getenv func(string) string, transport http.RoundTripper) (cloudPreflightReport, error) {
	t.Helper()
	payload, err := json.Marshal(cloudPreflightManifest{Version: version, Cases: cases})
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	runErr := RunCloudPreflight(t.Context(), getenv, bytes.NewReader(payload), &output, transport)
	var report cloudPreflightReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatalf("preflight did not produce a report, run error = %v, decode error = %v", runErr, err)
	}
	if report.ManifestSHA256 != releaseSHA256(payload) || report.FinishedAt.Before(report.StartedAt) {
		t.Fatal("report lacks manifest or observation window binding")
	}
	outputText := output.String()
	for _, entry := range cases {
		if strings.Contains(outputText, entry.ExpectedIdentity) || (entry.CredentialRef != "" && strings.Contains(outputText, entry.CredentialRef)) {
			t.Fatal("report contains raw account or credential reference")
		}
	}
	for _, confidential := range []string{"private-", "opaque-next", "i-fixture", "ins-fixture"} {
		if strings.Contains(outputText, confidential) {
			t.Fatal("report contains raw account, resource, cursor or credential data")
		}
	}
	return report, runErr
}

type preflightRoundTrip func(*http.Request) (*http.Response, error)

func (f preflightRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func preflightFixtureTransport(t *testing.T, failure string, attempts *int) http.RoundTripper {
	return preflightRoundTrip(func(r *http.Request) (*http.Response, error) {
		if attempts != nil {
			(*attempts)++
		}
		var body string
		switch {
		case r.URL.Host == "sts.tencentcloudapi.com" && r.Header.Get("X-TC-Action") == "GetCallerIdentity":
			body = `{"Response":{"AccountId":"100000000001","PrincipalId":"123"}}`
		case r.URL.Host == "cvm.tencentcloudapi.com" && r.Header.Get("X-TC-Action") == "DescribeInstances":
			body = `{"Response":{"TotalCount":1,"InstanceSet":[{"InstanceId":"ins-fixture","InstanceName":"test","InstanceState":"RUNNING"}]}}`
		case r.URL.Host == "sts.aliyuncs.com" && r.Header.Get("X-ACS-Action") == "GetCallerIdentity":
			body = `{"AccountId":"100000000002"}`
			if failure == "different remote identity" {
				body = `{"AccountId":"900000000009"}`
			}
		case r.URL.Host == "ecs.cn-hangzhou.aliyuncs.com" && r.Header.Get("X-ACS-Action") == "DescribeInstances":
			if r.URL.Query().Get("NextToken") == "" {
				body = `{"NextToken":"opaque-next","Instances":{"Instance":[{"InstanceId":"i-fixture-a","RegionId":"cn-hangzhou","Status":"Running"}]}}`
			} else if r.URL.Query().Get("NextToken") == "opaque-next" {
				if failure == "access denied on the second page" {
					return &http.Response{StatusCode: http.StatusForbidden, Header: make(http.Header),
						Body: io.NopCloser(strings.NewReader(`{"Code":"Forbidden.RAM"}`))}, nil
				}
				next := ""
				if failure == "stalled continuation token" {
					next = "opaque-next"
				}
				body = fmt.Sprintf(`{"NextToken":%q,"Instances":{"Instance":[{"InstanceId":"i-fixture-b","RegionId":"cn-hangzhou","Status":"Running"}]}}`, next)
			}
		case r.Method == http.MethodGet && r.URL.Host == "iam.myhuaweicloud.com" && r.URL.Path == "/v3/auth/tokens":
			body = fmt.Sprintf(`{"token":{"expires_at":%q,"project":{"id":%q,"domain":{"id":%q}}}}`,
				time.Now().UTC().Add(time.Hour).Format(time.RFC3339), preflightFixtureProject, preflightFixtureDomain)
		case r.Method == http.MethodGet && r.URL.Host == "ecs.cn-north-4.myhuaweicloud.com" &&
			r.URL.Path == "/v1.1/"+preflightFixtureProject+"/cloudservers/detail":
			body = fmt.Sprintf(`{"servers":[{"id":"11111111-1111-4111-8111-111111111111","tenant_id":%q,"name":"test","status":"ACTIVE"}]}`, preflightFixtureProject)
		}
		if body == "" {
			t.Errorf("preflight issued an unexpected %s request to %s", r.Method, r.URL.Host)
			return &http.Response{StatusCode: http.StatusBadRequest, Header: make(http.Header), Body: http.NoBody}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
}
