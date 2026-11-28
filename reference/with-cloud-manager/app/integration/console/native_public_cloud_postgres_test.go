package consoletest

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	consolehttp "with-cloud-manager/app/handlers/console"
	"with-cloud-manager/internal/provider"
)

const huaweiConsoleProject = "abcdef1234567890abcdef1234567890"

func TestAcceptancePriorityCloudNativeConsole(t *testing.T) {
	targets := []nativeConsoleTarget{
		{provider: provider.TencentCVM, region: "ap-guangzhou", asset: "ins-console", identity: "100000000001"},
		{provider: provider.AlibabaECS, region: "cn-hangzhou", asset: "i-console", identity: "1000000000000002"},
		{provider: provider.HuaweiECS, region: "cn-north-4", asset: consoleFixtureAsset,
			identity: "1234567890abcdef1234567890abcdef:" + huaweiConsoleProject},
	}
	for _, target := range targets {
		t.Run(target.provider, func(t *testing.T) {
			t.Parallel()
			target.configure = func(t *testing.T, cfg *consolehttp.ConsoleConfig) nativeConsoleFixture {
				return configurePublicConsoleFixture(t, cfg, target)
			}
			exerciseNativeConsole(t, target)
		})
	}
}

func configurePublicConsoleFixture(t *testing.T, cfg *consolehttp.ConsoleConfig, target nativeConsoleTarget) nativeConsoleFixture {
	t.Helper()
	cloud := &publicConsoleFixture{target: target, ended: make(chan struct{}, 1)}
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cloud.serve(t, w, r)
	}))
	t.Cleanup(upstream.Close)
	origin, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	cloud.origin = origin
	account, project, _ := strings.Cut(target.identity, ":")
	profile := map[string]any{"credential_ref": "fixture/private", "regions": []string{target.region}, "account_id": account}
	if project != "" {
		profile["project_id"], profile["iam_token"] = project, "fixture-private-iam"
	} else {
		profile["access_key_id"], profile["access_key_secret"] = "fixture-key", "fixture-private-signing-key"
	}
	dir := t.TempDir()
	profilePath := filepath.Join(dir, "console-profile.json")
	rotatedPath := filepath.Join(dir, "console-rotated.json")
	setProxyEnabled := func(enabled bool) {
		if enabled {
			profile["console_proxy_urls"] = map[string]string{target.region: upstream.URL + "/websockify"}
		} else {
			delete(profile, "console_proxy_urls")
		}
		writePrivateConsoleFixture(t, profilePath, profile)
		rotated := maps.Clone(profile)
		rotated["credential_ref"] = "fixture/rotated"
		writePrivateConsoleFixture(t, rotatedPath, rotated)
	}
	setProxyEnabled(true)
	manifest := filepath.Join(dir, "console-manifest.json")
	writePrivateConsoleFixture(t, manifest, map[string]string{"fixture/private": profilePath, "fixture/rotated": rotatedPath})
	cfg.NativeTransport = publicConsoleFixtureTransport{origin, upstream.Client().Transport}
	if err := consolehttp.ConfigureNativeConsole(cfg, manifest, nil); err != nil {
		t.Fatal(err)
	}
	return nativeConsoleFixture{mints: &cloud.mint, ended: cloud.ended, switchCloudAccount: func() { cloud.wrongAccount.Store(true) },
		setProxyEnabled: setProxyEnabled, providerRequests: &cloud.providerRequests}
}

func writePrivateConsoleFixture(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

type publicConsoleFixtureTransport struct {
	origin *url.URL
	base   http.RoundTripper
}

func (f publicConsoleFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	switch {
	case r.URL.Host == f.origin.Host, strings.HasSuffix(r.URL.Host, ".tencentcloudapi.com"),
		strings.HasSuffix(r.URL.Host, ".aliyuncs.com"), strings.HasSuffix(r.URL.Host, ".myhuaweicloud.com"):
		copy := r.Clone(r.Context())
		copy.Host, copy.URL.Host = r.URL.Host, f.origin.Host
		return f.base.RoundTrip(copy)
	default:
		return nil, errors.New("unexpected fixture host")
	}
}

type publicConsoleFixture struct {
	target           nativeConsoleTarget
	origin           *url.URL
	mint             atomic.Int32
	providerRequests atomic.Int32
	wrongAccount     atomic.Bool
	ended            chan struct{}
}

func (f *publicConsoleFixture) reportedAccount(account string) string {
	if f.wrongAccount.Load() {
		return "foreign-fixture-account"
	}
	return account
}

func (f *publicConsoleFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Host == f.origin.Host {
		query := r.URL.Query()
		if r.URL.Path != "/websockify" || len(query) != 1 ||
			(query.Get("s") != consoleFixtureToken && query.Get("token") != consoleFixtureToken) ||
			r.Header.Get("Origin") != f.origin.String() || r.Header.Get("Cookie") != "" ||
			r.Header.Get("Authorization") != "" || r.Header.Get("X-Auth-Token") != "" {
			t.Error("unexpected public console WebSocket relay request")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		serveNativeFixtureSocket(t, w, r, f.ended)
		return
	}
	wss := "wss://" + f.origin.Host + "/websockify?s=" + consoleFixtureToken
	f.providerRequests.Add(1)
	switch f.target.provider {
	case provider.TencentCVM:
		f.serveTencent(t, w, r, url.QueryEscape(wss+"&password=&isWindows=false&isUbuntu=false"))
	case provider.AlibabaECS:
		f.serveAlibaba(t, w, r, url.QueryEscape(wss))
	case provider.HuaweiECS:
		f.serveHuawei(t, w, r)
	}
}

func (f *publicConsoleFixture) serveTencent(t *testing.T, w http.ResponseWriter, r *http.Request, target string) {
	t.Helper()
	if r.Method != http.MethodPost || r.Header.Get("X-TC-Region") != f.target.region ||
		!strings.HasPrefix(r.Header.Get("Authorization"), "TC3-HMAC-SHA256 Credential=fixture-key/") {
		rejectConsoleFixtureRequest(t, w)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 512))
	if err != nil {
		t.Error(err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	switch r.Host + "/" + r.Header.Get("X-TC-Action") {
	case "sts.tencentcloudapi.com/GetCallerIdentity":
		writeNativeFixture(t, w, `{"Response":{"AccountId":%q}}`, f.reportedAccount(f.target.identity))
	case "cvm.tencentcloudapi.com/DescribeInstances":
		if string(body) != `{"InstanceIds":["`+f.target.asset+`"]}` {
			rejectConsoleFixtureRequest(t, w)
			return
		}
		writeNativeFixture(t, w, `{"Response":{"TotalCount":1,"InstanceSet":[{"InstanceId":%q,"InstanceName":"vm","InstanceState":"RUNNING"}]}}`, f.target.asset)
	case "cvm.tencentcloudapi.com/DescribeInstanceVncUrl":
		if string(body) != `{"InstanceId":"`+f.target.asset+`"}` || r.Header.Get("X-TC-Version") != "2017-03-12" {
			rejectConsoleFixtureRequest(t, w)
			return
		}
		f.mint.Add(1)
		writeNativeFixture(t, w, `{"Response":{"InstanceVncUrl":%q}}`, target)
	default:
		rejectConsoleFixtureRequest(t, w)
	}
}

func (f *publicConsoleFixture) serveAlibaba(t *testing.T, w http.ResponseWriter, r *http.Request, target string) {
	t.Helper()
	if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Authorization"), "ACS3-HMAC-SHA256 Credential=fixture-key,") {
		rejectConsoleFixtureRequest(t, w)
		return
	}
	action := r.Header.Get("X-Acs-Action")
	if r.Host == "sts.aliyuncs.com" && action == "GetCallerIdentity" {
		writeNativeFixture(t, w, `{"AccountId":%q}`, f.reportedAccount(f.target.identity))
		return
	}
	query := r.URL.Query()
	if r.Host != "ecs."+f.target.region+".aliyuncs.com" || query.Get("RegionId") != f.target.region ||
		r.Header.Get("X-Acs-Version") != "2014-05-26" {
		rejectConsoleFixtureRequest(t, w)
		return
	}
	switch {
	case action == "DescribeInstances" && query.Get("InstanceIds") == `["`+f.target.asset+`"]`:
		writeNativeFixture(t, w, `{"Instances":{"Instance":[{"InstanceId":%q,"InstanceName":"vm","RegionId":%q,"Status":"Running"}]}}`,
			f.target.asset, f.target.region)
	case action == "DescribeInstanceVncUrl" && query.Get("InstanceId") == f.target.asset:
		f.mint.Add(1)
		writeNativeFixture(t, w, `{"VncUrl":%q}`, target)
	default:
		rejectConsoleFixtureRequest(t, w)
	}
}

func (f *publicConsoleFixture) serveHuawei(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Header.Get("X-Auth-Token") != "fixture-private-iam" {
		rejectConsoleFixtureRequest(t, w)
		return
	}
	account, project, _ := strings.Cut(f.target.identity, ":")
	if r.Host == "iam.myhuaweicloud.com" && r.Method == http.MethodGet && r.URL.Path == "/v3/auth/tokens" {
		if r.Header.Get("X-Subject-Token") != "fixture-private-iam" {
			rejectConsoleFixtureRequest(t, w)
			return
		}
		writeNativeFixture(t, w, `{"token":{"expires_at":%q,"project":{"id":%q,"domain":{"id":%q}}}}`,
			time.Now().Add(time.Hour).UTC().Format(time.RFC3339), project, f.reportedAccount(account))
		return
	}
	instance := "/v1/" + project + "/cloudservers/" + f.target.asset
	if r.Host != "ecs."+f.target.region+".myhuaweicloud.com" {
		rejectConsoleFixtureRequest(t, w)
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == instance:
		writeNativeFixture(t, w, `{"server":{"id":%q,"tenant_id":%q,"name":"vm","status":"ACTIVE"}}`, f.target.asset, project)
	case r.Method == http.MethodPost && r.URL.Path == instance+"/remote_console":
		body, err := io.ReadAll(io.LimitReader(r.Body, 512))
		if err != nil || string(body) != `{"remote_console":{"type":"novnc","protocol":"vnc"}}` {
			rejectConsoleFixtureRequest(t, w)
			return
		}
		f.mint.Add(1)
		writeNativeFixture(t, w, `{"remote_console":{"type":"novnc","protocol":"vnc","url":%q}}`,
			f.origin.String()+"/vnc_auto.html?token="+consoleFixtureToken+"&lang=EN&tLength=70")
	default:
		rejectConsoleFixtureRequest(t, w)
	}
}

func rejectConsoleFixtureRequest(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	t.Error("unexpected public cloud console API request")
	w.WriteHeader(http.StatusBadRequest)
}
