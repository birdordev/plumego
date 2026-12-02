package commands

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/awsec2"
	"with-cloud-manager/internal/provider/openstack"
)

func TestCloudPreflightHybridScopes(t *testing.T) {
	paths := preflightHybridProfiles(t)
	cases := preflightHybridCases()
	getenv := func(name string) string {
		switch name {
		case "CLOUD_MANAGER_AWS_PROFILE":
			return paths[cases[0].CredentialRef]
		case "CLOUD_MANAGER_OPENSTACK_PROFILE":
			return paths[cases[1].CredentialRef]
		}
		return ""
	}
	unbound := append([]cloudPreflightCase(nil), cases...)
	for i := range unbound {
		unbound[i].CredentialRef = ""
	}
	check := func(version int, cases []cloudPreflightCase, getenv func(string) string) {
		t.Helper()
		var requests atomic.Int32
		report, err := runCloudPreflightFixture(t, version, cases, getenv, preflightHybridTransport(t, "", &requests))
		if err != nil || !report.Passed || len(report.Cases) != 2 || requests.Load() != 7 {
			t.Fatalf("report = %+v, requests = %d, error = %v", report, requests.Load(), err)
		}
		for i, row := range report.Cases {
			if !row.Passed || !row.Completed || row.Objects != 2 || row.Pages != 2 || row.Requests != cases[i].MaxRequests {
				t.Errorf("incomplete inventory result = %+v", row)
			}
		}
	}
	check(1, unbound, getenv)
	for i := 0; i < 2; i++ {
		check(2, cases, preflightControllerProfiles(t, paths))
	}
}

func TestCloudPreflightHybridFailuresAreBounded(t *testing.T) {
	paths := preflightHybridProfiles(t)
	getenv := preflightControllerProfiles(t, paths)
	for _, tc := range []struct {
		name, failure, issue     string
		vendor, budget, requests int
		configure                func(*cloudPreflightCase)
	}{
		{name: "unapproved AWS region", vendor: 0, issue: "profile_scope_mismatch", configure: func(c *cloudPreflightCase) { c.Region = "us-west-2" }},
		{name: "unapproved AWS account", vendor: 0, issue: "profile_scope_mismatch", configure: func(c *cloudPreflightCase) { c.ExpectedIdentity = "aws:999999999999" }},
		{name: "different STS account", vendor: 0, failure: "wrong identity", issue: "unauthorized", requests: 2},
		{name: "AWS identity budget", vendor: 0, budget: 2, issue: "request_budget_exhausted", requests: 2},
		{name: "AWS retry budget", vendor: 0, budget: 4, failure: "throttle", issue: "request_budget_exhausted", requests: 4},
		{name: "AWS retry counted", vendor: 0, budget: 5, failure: "throttle", issue: "throttled", requests: 5},
		{name: "wrong OpenStack profile reference", vendor: 1, issue: "profile_reference_mismatch", configure: func(c *cloudPreflightCase) { c.CredentialRef = "private-alias" }},
		{name: "unapproved OpenStack project", vendor: 1, issue: "profile_scope_mismatch", configure: func(c *cloudPreflightCase) { c.ExpectedIdentity = "lab-site:other-project" }},
		{name: "different Keystone project", vendor: 1, failure: "wrong identity", issue: "unauthorized", requests: 1},
		{name: "uncatalogued region", vendor: 1, issue: "unsupported", requests: 1, configure: func(c *cloudPreflightCase) { c.Region = "OtherRegion" }},
		{name: "unapproved catalog endpoint", vendor: 1, failure: "wrong origin", issue: "unsupported", requests: 1},
		{name: "unapproved pagination endpoint", vendor: 1, failure: "wrong page", issue: "invalid_response", requests: 2},
		{name: "OpenStack page budget", vendor: 1, budget: 2, issue: "request_budget_exhausted", requests: 2},
		{name: "OpenStack page throttled", vendor: 1, failure: "throttle", issue: "throttled", requests: 3},
		{name: "OpenStack access revoked between pages", vendor: 1, failure: "revoked", issue: "unauthorized", requests: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entry := preflightHybridCases()[tc.vendor]
			if tc.budget > 0 {
				entry.MaxRequests = tc.budget
			}
			if tc.configure != nil {
				tc.configure(&entry)
			}
			var requests atomic.Int32
			report, err := runCloudPreflightFixture(t, 2, []cloudPreflightCase{entry}, getenv, preflightHybridTransport(t, tc.failure, &requests))
			if err == nil || report.Passed || len(report.Cases) != 1 {
				t.Fatalf("report = %+v, error = %v", report, err)
			}
			got := report.Cases[0]
			if got.Passed || got.Completed || got.Issue != tc.issue || got.Requests != tc.requests || int(requests.Load()) != tc.requests {
				t.Fatalf("result = %+v, actual calls = %d, want %s after %d", got, requests.Load(), tc.issue, tc.requests)
			}
		})
	}
}

func TestCloudPreflightHybridManifestRejectsUnsupportedProbes(t *testing.T) {
	for _, c := range preflightHybridCases() {
		t.Run(c.Provider, func(t *testing.T) {
			checkRejected := func(cases []cloudPreflightCase) {
				t.Helper()
				payload, err := json.Marshal(cloudPreflightManifest{Version: 3, Tenant: "lab", Project: "compute", Cases: cases})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := readCloudPreflightManifest(payload); err == nil {
					t.Fatal("accepted unsupported preflight manifest")
				}
			}
			c.Account = "first"
			unsupported := c
			unsupported.Kind = provider.DatabaseInstance
			checkRejected([]cloudPreflightCase{unsupported})
			counterpart := c
			counterpart.Name, counterpart.Account, counterpart.CredentialRef, counterpart.ExpectedIdentity = "alternate", "second", "private-other", "other:identity"
			c.MismatchedCredentialCase = counterpart.Name
			checkRejected([]cloudPreflightCase{c, counterpart})
		})
	}
}

func preflightHybridCases() []cloudPreflightCase {
	return []cloudPreflightCase{
		{Name: "aws", Provider: awsec2.Name, CredentialRef: "private-aws", ExpectedIdentity: "aws:123456789012",
			Region: "us-east-1", Kind: provider.Instance, MinimumObjects: new(2), MaxRequests: 4},
		{Name: "openstack", Provider: openstack.Name, CredentialRef: "private-openstack", ExpectedIdentity: "lab-site:lab-project",
			Region: "RegionOne", Kind: provider.Instance, MinimumObjects: new(2), MaxRequests: 3},
	}
}

func preflightHybridProfiles(t *testing.T) map[string]string {
	t.Helper()
	dir := t.TempDir()
	// 保证测试只使用本地签名夹具。
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "unused-aws-config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "unused-aws-credentials"))
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_DEFAULT_PROFILE", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_ACCESS_KEY_ID", "FIXTUREWORKLOADKEY")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "private-aws-test-key")
	t.Setenv("AWS_SESSION_TOKEN", "")
	paths := make(map[string]string)
	for ref, config := range map[string]string{
		"private-aws":       `{"credential_ref":"private-aws","region":"us-east-1","role_arn":"arn:aws:iam::123456789012:role/path/inventory","external_id":"private-external-id"}`,
		"private-openstack": `{"credential_ref":"private-openstack","site":"lab-site","project":"lab-project","identity_url":"https://keystone.example.invalid/v3","application_id":"private-app","secret":"private-secret","endpoint_origins":["https://nova.example.invalid"]}`,
	} {
		paths[ref] = filepath.Join(dir, ref+".json")
		if err := os.WriteFile(paths[ref], []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	paths["private-alias"] = paths["private-openstack"]
	return paths
}

func preflightHybridTransport(t *testing.T, failure string, requests *atomic.Int32) http.RoundTripper {
	t.Helper()
	return preflightRoundTrip(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		switch r.URL.Host {
		case "sts.us-east-1.amazonaws.com", "ec2.us-east-1.amazonaws.com":
			return preflightAWSResponse(t, r, failure), nil
		case "keystone.example.invalid", "nova.example.invalid":
			return preflightOpenStackResponse(t, r, failure), nil
		default:
			t.Error("preflight attempted to contact an unexpected origin")
			return preflightHybridResponse(http.StatusBadRequest, ""), nil
		}
	})
}

func preflightAWSResponse(t *testing.T, r *http.Request, failure string) *http.Response {
	t.Helper()
	if r.Method != http.MethodPost || r.ParseForm() != nil || r.Header.Get("Authorization") == "" {
		t.Error("AWS request lacked its form or signature")
		return preflightHybridResponse(http.StatusBadRequest, "")
	}
	action := r.Form.Get("Action")
	var payload string
	switch action {
	case "AssumeRole":
		if r.URL.Host != "sts.us-east-1.amazonaws.com" || r.Form.Get("ExternalId") != "private-external-id" ||
			r.Form.Get("RoleArn") != "arn:aws:iam::123456789012:role/path/inventory" {
			t.Error("preflight requested a different role")
		}
		payload = fmt.Sprintf(`<AssumeRoleResult><Credentials><AccessKeyId>FIXTUREROLEKEY</AccessKeyId>
			<SecretAccessKey>private-role-key</SecretAccessKey><SessionToken>private-role-token</SessionToken>
			<Expiration>%s</Expiration></Credentials></AssumeRoleResult>`, time.Now().UTC().Add(time.Hour).Format(time.RFC3339))
	case "GetCallerIdentity":
		if r.URL.Host != "sts.us-east-1.amazonaws.com" || r.Header.Get("X-Amz-Security-Token") != "private-role-token" {
			t.Error("preflight did not confirm the assumed role")
		}
		account := "123456789012"
		if failure == "wrong identity" {
			account = "999999999999"
		}
		payload = fmt.Sprintf(`<GetCallerIdentityResult><Account>%s</Account>
			<Arn>arn:aws:sts::%s:assumed-role/inventory/cloud-manager-inventory</Arn></GetCallerIdentityResult>`, account, account)
	case "DescribeInstances":
		if r.URL.Host != "ec2.us-east-1.amazonaws.com" || r.Header.Get("X-Amz-Security-Token") != "private-role-token" {
			t.Error("preflight enumerated with the wrong scope or credentials")
		}
		switch r.Form.Get("NextToken") {
		case "":
			payload = preflightAWSInstance("i-fixture-1") + "<nextToken>opaque-next</nextToken>"
		case "opaque-next":
			if failure == "throttle" {
				return preflightHybridResponse(http.StatusTooManyRequests, `<Response><Errors><Error><Code>RequestLimitExceeded</Code></Error></Errors></Response>`)
			}
			payload = preflightAWSInstance("i-fixture-2")
		default:
			t.Error("AWS continuation token changed")
		}
	default:
		t.Error("unexpected AWS action")
		return preflightHybridResponse(http.StatusBadRequest, "")
	}
	return preflightHybridResponse(http.StatusOK, "<"+action+"Response>"+payload+"</"+action+"Response>")
}

func preflightAWSInstance(id string) string {
	return "<reservationSet><item><ownerId>123456789012</ownerId><instancesSet><item><instanceId>" + id +
		"</instanceId><instanceState><name>running</name></instanceState></item></instancesSet></item></reservationSet>"
}

func preflightOpenStackResponse(t *testing.T, r *http.Request, failure string) *http.Response {
	t.Helper()
	switch {
	case r.URL.Host == "keystone.example.invalid" && r.Method == http.MethodPost && r.URL.Path == "/v3/auth/tokens":
		var form struct {
			Auth struct {
				Identity struct {
					Credential map[string]string `json:"application_credential"`
				} `json:"identity"`
			} `json:"auth"`
		}
		if json.NewDecoder(r.Body).Decode(&form) != nil || form.Auth.Identity.Credential["id"] != "private-app" ||
			form.Auth.Identity.Credential["secret"] != "private-secret" {
			t.Error("unexpected Keystone application credential")
		}
		project, origin := "lab-project", "https://nova.example.invalid"
		switch failure {
		case "wrong identity":
			project = "other-project"
		case "wrong origin":
			origin = "https://other.example.invalid"
		}
		body := fmt.Sprintf(`{"token":{"project":{"id":%q},"catalog":[{"type":"compute","endpoints":[{"region_id":"RegionOne","interface":"public","url":%q}]}]}}`, project, origin+"/v2.1")
		res := preflightHybridResponse(http.StatusCreated, body)
		res.Header.Set("X-Subject-Token", "private-keystone-token")
		return res
	case r.URL.Host == "nova.example.invalid" && r.Method == http.MethodGet && r.URL.Path == "/v2.1/servers/detail":
		if r.Header.Get("X-Auth-Token") != "private-keystone-token" || r.URL.Query().Get("limit") != "200" {
			t.Error("unexpected Nova credentials or page size")
		}
		switch r.URL.Query().Get("marker") {
		case "":
			href := "?marker=opaque-next&limit=200"
			if failure == "wrong page" {
				href = "https://other.example.invalid/v2.1/servers/detail" + href
			}
			return preflightHybridResponse(http.StatusOK, fmt.Sprintf(`{"servers":[{"id":"i-fixture-1","status":"ACTIVE"}],"servers_links":[{"rel":"next","href":%q}]}`, href))
		case "opaque-next":
			switch failure {
			case "throttle":
				return preflightHybridResponse(http.StatusTooManyRequests, "{}")
			case "revoked":
				return preflightHybridResponse(http.StatusForbidden, "{}")
			}
			return preflightHybridResponse(http.StatusOK, `{"servers":[{"id":"i-fixture-2","status":"ACTIVE"}]}`)
		}
	}
	t.Error("unexpected OpenStack request")
	return preflightHybridResponse(http.StatusBadRequest, "")
}

func preflightHybridResponse(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}
