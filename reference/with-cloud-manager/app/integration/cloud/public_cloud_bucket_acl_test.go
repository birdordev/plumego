package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func testPublicCloudBucketACL(t *testing.T, db *sql.DB, app http.Handler, f *bucketFixture, actor, id, profile string, transport http.RoundTripper) string {
	t.Helper()
	args := []string{"refresh-" + f.command + "-bucket-acl", "tenant", f.vendor, id}
	if name, _ := cloud.PublicCloudCommand(args[0]); !cloudmanager.ValidCommand(args) || name != f.vendor {
		t.Fatal("bucket ACL refresh command is not wired")
	}
	path := "/v1/tenants/tenant/projects/project/assets/object-buckets/" + url.PathEscape(id) + "/acl?account=" + url.QueryEscape(f.vendor)
	read := func() inventory.BucketACLSnapshot {
		t.Helper()
		response := scheduleResponse(t, app, http.MethodGet, path, actor, "", "", http.StatusOK)
		if strings.Contains(response.Body.String(), f.account) || strings.Contains(response.Body.String(), "Grantee") {
			t.Fatal("ACL response exposed account identifiers or native grants")
		}
		var snapshot inventory.BucketACLSnapshot
		testsupport.DecodeProjectData(t, response, &snapshot)
		return snapshot
	}
	type responseFixture struct {
		body     string
		status   int
		recreate bool
	}
	var next atomic.Pointer[responseFixture]
	f.settingFault = func(w http.ResponseWriter, r *http.Request, _ string) bool {
		if r.URL.RawQuery != "acl" {
			return false
		}
		response := next.Load()
		if response.recreate {
			f.recreated.Store(true)
		}
		w.WriteHeader(response.status)
		if _, err := fmt.Fprint(w, response.body); err != nil {
			t.Error(err)
		}
		return true
	}
	setResponse := func(acl string, status int, recreate bool) {
		next.Store(&responseFixture{acl, status, recreate})
	}
	refresh := func() error { return cloud.RunPublicCloud(t.Context(), db, args, f.vendor, profile, transport) }
	scheduleResponse(t, app, http.MethodGet, path, actor, "", "", http.StatusNotFound)
	setResponse(f.fixtureACL("public", true), http.StatusOK, false)
	if err := refresh(); err != nil {
		t.Fatal(err)
	}
	first := read()
	wantState := map[string]provider.BucketACL{provider.TencentCVM: provider.BucketACLAdmin,
		provider.AlibabaECS: provider.BucketACLWrite, provider.HuaweiECS: provider.BucketACLRead}[f.vendor]
	if first.State != wantState || first.ObservedAt.IsZero() {
		t.Fatalf("public bucket ACL was missed: %+v", first)
	}
	for _, failure := range []struct {
		body      string
		status    int
		recreated bool
		want      provider.FailureKind
	}{
		{f.fixtureACL("private", false), 200, false, provider.Unauthorized},
		{f.fixtureACL("malformed", true), 200, false, provider.InvalidResponse},
		{"", 403, false, provider.Unauthorized},
		{"", 429, false, provider.Throttled},
		{f.fixtureACL("private", true), 200, true, provider.OutcomeUnknown},
	} {
		setResponse(failure.body, failure.status, failure.recreated)
		err := refresh()
		f.recreated.Store(false)
		if !provider.IsFailure(err, failure.want) || read() != first {
			t.Fatalf("failed ACL read changed snapshot: wanted %v, got %v", failure.want, err)
		}
	}
	setResponse(f.fixtureACL("private", true), http.StatusOK, false)
	if err := refresh(); err != nil {
		t.Fatal(err)
	}
	latest := read()
	if latest.State != provider.BucketACLRestricted || !latest.ObservedAt.After(first.ObservedAt) {
		t.Fatalf("failed to observe removal of ACL grants: %+v", latest)
	}
	scheduleResponse(t, app, http.MethodGet, strings.Replace(path, "/project/", "/other/", 1), actor, "", "", http.StatusNotFound)
	checkBucketACLCLI(t, app, actor, id, f.vendor, latest)
	return path
}

func checkBucketACLCLI(t *testing.T, app http.Handler, actor, id, account string, want inventory.BucketACLSnapshot) {
	t.Helper()
	server := httptest.NewTLSServer(app)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	if err := commands.RunAssetsClient(t.Context(), []string{"bucket-acl", "tenant", "project", id, "--account", account},
		server.URL, actor, &output, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	var snapshot inventory.BucketACLSnapshot
	if err := json.Unmarshal(output.Bytes(), &snapshot); err != nil || snapshot != want {
		t.Fatalf("project ACL CLI returned %+v, %v", snapshot, err)
	}
}

func (f *bucketFixture) fixtureACL(mode string, correctOwner bool) string {
	owner := f.account
	if f.vendor == provider.TencentCVM {
		owner = "qcs::cam::uin/" + owner + ":uin/" + owner
	}
	if !correctOwner {
		owner = "wrong-owner"
	}
	var grants string
	switch f.vendor {
	case provider.AlibabaECS:
		grants = "<Grant>private</Grant>"
		if mode == "public" {
			grants = "<Grant>public-read-write</Grant>"
		}
	case provider.TencentCVM:
		grants = `<Grant><Grantee xsi:type="CanonicalUser"><ID>` + owner +
			`</ID><DisplayName>fixture-grantee</DisplayName></Grantee><Permission>FULL_CONTROL</Permission></Grant>`
		if mode == "public" {
			grants += `<Grant><Grantee xsi:type="Group"><URI>http://cam.qcloud.com/groups/global/AuthenticatedUsers</URI></Grantee><Permission>WRITE_ACP</Permission></Grant>`
		}
	case provider.HuaweiECS:
		grants = "<Grant><Grantee><ID>" + owner + "</ID></Grantee><Permission>FULL_CONTROL</Permission></Grant>"
		if mode == "public" {
			grants += "<Grant><Grantee><Canned>Everyone</Canned></Grantee><Permission>READ</Permission><Delivered>false</Delivered></Grant>"
		}
	}
	if mode == "malformed" {
		grants += "<Unknown/>"
	}
	return `<AccessControlPolicy xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"><Owner><ID>` + owner +
		"</ID></Owner><AccessControlList>" + grants + "</AccessControlList></AccessControlPolicy>"
}
