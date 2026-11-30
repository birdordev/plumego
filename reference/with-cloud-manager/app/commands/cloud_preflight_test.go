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
	report, err := runCloudPreflightFixture(t, cases, getenv, preflightFixtureTransport(t, "", nil))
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
			report, err := runCloudPreflightFixture(t, cases, getenv, preflightFixtureTransport(t, tc.name, &attempts))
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

func TestCloudPreflightValidatesEntireManifestBeforeAccess(t *testing.T) {
	const valid = `{"version":1,"cases":[{"name":"scope","provider":"tencent-cvm","expected_identity":"100000000001",
		"region":"ap-guangzhou","kind":"instance","minimum_objects":0,"max_requests":2}]}`
	for _, broken := range []string{
		strings.Replace(valid, `"version":1`, `"version":1,"Version":1`, 1),
		strings.Replace(valid, `"minimum_objects":0,`, "", 1),
		strings.Replace(valid, `"instance"`, `"region"`, 1),
		strings.Replace(valid, `"max_requests":2`, `"max_requests":257`, 1),
		valid + `{}`,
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

func runCloudPreflightFixture(t *testing.T, cases []cloudPreflightCase, getenv func(string) string, transport http.RoundTripper) (cloudPreflightReport, error) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"version": 1, "cases": cases})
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
	for _, confidential := range []string{"100000000001", "100000000002", preflightFixtureDomain, preflightFixtureProject,
		"private-", "opaque-next", "i-fixture", "ins-fixture"} {
		if strings.Contains(output.String(), confidential) {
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
