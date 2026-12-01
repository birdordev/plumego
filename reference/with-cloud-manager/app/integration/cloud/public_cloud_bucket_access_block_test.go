package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func testPublicCloudBucketPublicAccessBlock(t *testing.T, db *sql.DB, app http.Handler, f *bucketFixture, actor, id, profile string, transport http.RoundTripper) string {
	t.Helper()
	args := []string{"refresh-" + f.command + "-bucket-public-access-block", "tenant", f.vendor, id}
	route := "/v1/tenants/tenant/projects/project/assets/object-buckets/" + url.PathEscape(id) + "/public-access-block?account=" + f.vendor
	scheduleResponse(t, app, http.MethodGet, route, actor, "", "", http.StatusNotFound)
	name, _ := cloud.PublicCloudCommand(args[0])
	if f.vendor == provider.TencentCVM {
		if cloudmanager.ValidCommand(args) || name != "" {
			t.Fatal("COS unexpectedly exposes public access block collection")
		}
		return ""
	}
	if !cloudmanager.ValidCommand(args) || name != f.vendor {
		t.Fatal("bucket public access block refresh command is not wired")
	}
	type responseFixture struct {
		body   string
		status int
	}
	var next atomic.Pointer[responseFixture]
	f.settingFault = func(w http.ResponseWriter, r *http.Request, _ string) bool {
		if r.URL.RawQuery != "publicAccessBlock" {
			return false
		}
		fixture := next.Load()
		w.WriteHeader(fixture.status)
		if _, err := fmt.Fprint(w, fixture.body); err != nil {
			t.Error(err)
		}
		return true
	}
	read := func() inventory.BucketPublicAccessBlockSnapshot {
		t.Helper()
		var snapshot inventory.BucketPublicAccessBlockSnapshot
		testsupport.DecodeProjectData(t, scheduleResponse(t, app, http.MethodGet, route, actor, "", "", http.StatusOK), &snapshot)
		return snapshot
	}
	refresh := func(status int, body string) error {
		next.Store(&responseFixture{body: body, status: status})
		return cloud.RunPublicCloud(t.Context(), db, args, f.vendor, profile, transport)
	}
	if err := refresh(http.StatusOK, fixtureBucketBlockConfig(f.vendor, true)); err != nil {
		t.Fatal(err)
	}
	before := read()
	if before.State != provider.BucketPublicAccessBlockEnabled || before.ObservedAt.IsZero() {
		t.Fatalf("unexpected bucket public access block: %+v", before)
	}
	for _, failure := range []responseFixture{
		{"<PublicAccessBlockConfiguration/>", http.StatusOK},
		{"<PublicAccessBlockConfiguration><BlockPublicAccess>true<Unknown/></BlockPublicAccess></PublicAccessBlockConfiguration>", http.StatusOK},
		{"<PublicAccessBlockConfiguration><BlockPublicAccess>true</BlockPublicAccess><BlockPublicAccess>false</BlockPublicAccess></PublicAccessBlockConfiguration>", http.StatusOK},
		{"<Error><Code>AccessDenied</Code></Error>", http.StatusForbidden},
		{"<Error><Code>NoSuchBucket</Code></Error>", http.StatusNotFound},
		{"<Error><Code>MethodNotAllowed</Code></Error>", http.StatusMethodNotAllowed},
	} {
		if err := refresh(failure.status, failure.body); err == nil || read() != before {
			t.Fatalf("ambiguous response replaced verified bucket configuration: status=%d error=%v", failure.status, err)
		}
	}
	if err := refresh(http.StatusOK, fixtureBucketBlockConfig(f.vendor, false)); err != nil {
		t.Fatal(err)
	}
	after := read()
	want := provider.BucketPublicAccessBlockDisabled
	if f.vendor == provider.HuaweiECS {
		want = provider.BucketPublicAccessBlockPartial
	}
	if after.State != want || !after.ObservedAt.After(before.ObservedAt) {
		t.Fatalf("new bucket block snapshot: %+v", after)
	}
	server := httptest.NewTLSServer(app)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	if err := commands.RunAssetsClient(t.Context(), []string{"bucket-public-access-block", "tenant", "project", id, "--account", f.vendor},
		server.URL, actor, &output, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	var snapshot inventory.BucketPublicAccessBlockSnapshot
	if err := json.Unmarshal(output.Bytes(), &snapshot); err != nil || snapshot != after {
		t.Fatalf("project bucket block CLI returned %+v, %v", snapshot, err)
	}
	return route
}

func fixtureBucketBlockConfig(vendor string, enabled bool) string {
	const prefix = "<PublicAccessBlockConfiguration>"
	const suffix = "</PublicAccessBlockConfiguration>"
	if vendor == provider.AlibabaECS {
		return fmt.Sprintf(prefix+"<BlockPublicAccess>%t</BlockPublicAccess>"+suffix, enabled)
	}
	return fmt.Sprintf(prefix+
		"<BlockPublicAcls>true</BlockPublicAcls><IgnorePublicAcls>%t</IgnorePublicAcls>"+
		"<BlockPublicPolicy>true</BlockPublicPolicy><RestrictPublicBuckets>%t</RestrictPublicBuckets>"+suffix, enabled, enabled)
}
