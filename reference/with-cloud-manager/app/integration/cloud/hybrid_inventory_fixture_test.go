package cloudtest

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type hybridInventoryVendor struct {
	name, region, identity, profile string
	identityCalls                   int32
}

func hybridInventoryVendors() []hybridInventoryVendor {
	return []hybridInventoryVendor{
		{"aws-ec2", "us-east-1", "aws:123456789012", `{"credential_ref":"fixture/hybrid","region":"us-east-1",
			"role_arn":"arn:aws:iam::123456789012:role/inventory","external_id":"fixture-external"}`, 2},
		{"openstack", "RegionOne", "site:project", `{"credential_ref":"fixture/hybrid","site":"site","project":"project",
			"identity_url":"https://keystone.example.invalid/v3","endpoint_origins":["https://nova.example.invalid"],
			"application_id":"fixture-application","secret":"fixture-secret"}`, 1},
	}
}

func (v hybridInventoryVendor) writeProfile(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if v.name == "aws-ec2" {
		setHybridAWSWorkloadCredentials(t, dir)
	}
	path := filepath.Join(dir, "inventory.json")
	if err := os.WriteFile(path, []byte(v.profile), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func setHybridAWSWorkloadCredentials(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "no-config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "no-credentials"))
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_DEFAULT_PROFILE", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "FIXTUREWORKLOADKEY")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-workload-secret")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
}

type hybridInventoryFixture struct {
	t          *testing.T
	pageStatus atomic.Int32
	firstPages atomic.Int32
}

func (f *hybridInventoryFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	switch r.URL.Host {
	case "sts.us-east-1.amazonaws.com", "ec2.us-east-1.amazonaws.com":
		return f.aws(r), nil
	case "keystone.example.invalid", "nova.example.invalid":
		return f.openstack(r), nil
	default:
		f.t.Error("unexpected inventory origin")
		return hybridInventoryResponse(http.StatusBadRequest, ""), nil
	}
}

func (f *hybridInventoryFixture) aws(r *http.Request) *http.Response {
	if r.Method != http.MethodPost || r.ParseForm() != nil || r.Header.Get("Authorization") == "" {
		f.t.Error("expected signed AWS form")
		return hybridInventoryResponse(http.StatusBadRequest, "")
	}
	action := r.Form.Get("Action")
	var body string
	switch action {
	case "AssumeRole":
		if r.URL.Host != "sts.us-east-1.amazonaws.com" || r.Form.Get("ExternalId") != "fixture-external" ||
			r.Form.Get("RoleArn") != "arn:aws:iam::123456789012:role/inventory" {
			f.t.Error("unexpected AWS role")
		}
		body = fmt.Sprintf(`<AssumeRoleResult><Credentials><AccessKeyId>FIXTUREROLEKEY</AccessKeyId>
			<SecretAccessKey>fixture-role-secret</SecretAccessKey><SessionToken>fixture-session</SessionToken>
			<Expiration>%s</Expiration></Credentials></AssumeRoleResult>`, time.Now().UTC().Add(time.Hour).Format(time.RFC3339))
	case "GetCallerIdentity":
		if r.URL.Host != "sts.us-east-1.amazonaws.com" || r.Header.Get("X-Amz-Security-Token") != "fixture-session" {
			f.t.Error("unexpected STS role credentials")
		}
		body = `<GetCallerIdentityResult><Account>123456789012</Account>
			<Arn>arn:aws:sts::123456789012:assumed-role/inventory/cloud-manager-inventory</Arn></GetCallerIdentityResult>`
	case "DescribeInstances":
		if r.URL.Host != "ec2.us-east-1.amazonaws.com" || r.Header.Get("X-Amz-Security-Token") != "fixture-session" {
			f.t.Error("unexpected EC2 role credentials or region")
		}
		switch r.Form.Get("NextToken") {
		case "":
			f.firstPages.Add(1)
			body = hybridAWSInstance("first-asset") + "<nextToken>next-asset</nextToken>"
		case "next-asset":
			status := int(f.pageStatus.Load())
			if status != http.StatusOK {
				return hybridAWSPageFailure(status)
			}
			body = hybridAWSInstance("next-asset")
		default:
			f.t.Error("unexpected AWS continuation token")
			return hybridInventoryResponse(http.StatusBadRequest, "")
		}
	default:
		f.t.Error("unexpected AWS action")
		return hybridInventoryResponse(http.StatusBadRequest, "")
	}
	return hybridInventoryResponse(http.StatusOK, "<"+action+"Response>"+body+"</"+action+"Response>")
}

func hybridAWSInstance(id string) string {
	return "<reservationSet><item><ownerId>123456789012</ownerId><instancesSet><item><instanceId>" + id +
		"</instanceId><instanceState><name>running</name></instanceState></item></instancesSet></item></reservationSet>"
}

func hybridAWSPageFailure(status int) *http.Response {
	var code string
	switch status {
	case http.StatusTooManyRequests:
		code = "RequestLimitExceeded"
	case http.StatusForbidden:
		code = "UnauthorizedOperation"
	default:
		code = "ServiceUnavailable"
	}
	return hybridInventoryResponse(status, "<Response><Errors><Error><Code>"+code+"</Code></Error></Errors></Response>")
}

func (f *hybridInventoryFixture) openstack(r *http.Request) *http.Response {
	switch {
	case r.URL.Host == "keystone.example.invalid" && r.Method == http.MethodPost && r.URL.Path == "/v3/auth/tokens":
		res := hybridInventoryResponse(http.StatusCreated, `{"token":{"project":{"id":"project"},"catalog":[
			{"type":"compute","endpoints":[{"region_id":"RegionOne","interface":"public","url":"https://nova.example.invalid/v2.1"}]}
		]}}`)
		res.Header.Set("X-Subject-Token", "fixture-token")
		return res
	case r.URL.Host == "nova.example.invalid" && r.Method == http.MethodGet && r.URL.Path == "/v2.1/servers/detail":
		if r.Header.Get("X-Auth-Token") != "fixture-token" {
			f.t.Error("inventory request omitted the Keystone token")
		}
		switch r.URL.Query().Get("marker") {
		case "":
			f.firstPages.Add(1)
			return hybridInventoryResponse(http.StatusOK, `{"servers":[{"id":"first-asset","status":"ACTIVE"}],
				"servers_links":[{"rel":"next","href":"?marker=next-asset&limit=200"}]}`)
		case "next-asset":
			if status := int(f.pageStatus.Load()); status != http.StatusOK {
				return hybridInventoryResponse(status, "{}")
			}
			return hybridInventoryResponse(http.StatusOK, `{"servers":[{"id":"next-asset","status":"ACTIVE"}]}`)
		}
	}
	f.t.Error("unexpected OpenStack request")
	return hybridInventoryResponse(http.StatusBadRequest, "")
}

func hybridInventoryResponse(status int, body string) *http.Response {
	res := &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
	if status == http.StatusTooManyRequests {
		res.Header.Set("Retry-After", "120")
	}
	return res
}
