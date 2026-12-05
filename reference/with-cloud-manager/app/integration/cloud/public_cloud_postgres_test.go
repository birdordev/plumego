package cloudtest

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

type cloudFixtureTransport struct {
	endpoint  *url.URL
	transport http.RoundTripper
}

func (f cloudFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	req := r.Clone(r.Context())
	req.Host = req.URL.Host
	req.URL.Host = f.endpoint.Host
	return f.transport.RoundTrip(req)
}

func TestAcceptancePublicCloudInventory(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	const bearer = "fixture-public-cloud-account-administrator"
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_tenants VALUES ('tenant');
		INSERT INTO cmp_projects VALUES ('tenant','project');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES ('tenant','admin','service','fixture','admin');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES ('tenant','project','admin','admin');`); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(bearer))
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'tenant','admin',now()+interval '10 minutes')`, digest[:]); err != nil {
		t.Fatal(err)
	}
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	const domain = "1234567890abcdef1234567890abcdef"
	const project = "abcdef1234567890abcdef1234567890"
	const firstHuawei = "00000000-0000-4000-8000-000000000001"
	const secondHuawei = "00000000-0000-4000-8000-000000000002"
	const sharedToken = "fixture-temporary-session-token"
	const key = "fixture-access-key"
	const secret = "fixture-access-secret"
	const huaweiToken = "fixture-huawei-iam-token"
	const nextAli = "fixture+/=cursor"
	for _, item := range []struct{ name, cli, account, region, cursor, identity, remoteProject string }{
		{provider.TencentCVM, "tencent", "100000000001", "ap-guangzhou", "1", "100000000001", "0"},
		{provider.AlibabaECS, "alibaba", "1000000000000002", "cn-hangzhou", nextAli, "1000000000000002", "rg-ecs1"},
		{provider.HuaweiECS, "huawei", domain, "cn-north-4", firstHuawei, domain + ":" + project, project},
	} {
		t.Run(item.cli, func(t *testing.T) {
			var identityWrong, redirect, scopeWrong, ruleThrottled, pageDenied, pageRepeats atomic.Bool
			var requests atomic.Int32
			var firstRulePage, resumedRulePage atomic.Int32
			cloudResources := publicCloudResourceFixture{
				provider: item.name, region: item.region, account: item.account, project: project,
				key: key, secret: secret, session: sharedToken, token: huaweiToken,
			}
			elasticIPs := &elasticIPFixture{publicCloudResourceFixture: cloudResources}
			snapshots := &cloudSnapshotFixture{publicCloudResourceFixture: cloudResources}
			var firstPage, secondPage atomic.Int32
			var pageThrottled, pageInterrupted atomic.Bool
			var volumeSize atomic.Int64
			volumeSize.Store(60)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if snapshots.serve(t, w, r) || elasticIPs.serve(t, w, r) || cloudResources.serveSecurityRules(t, w, r, scopeWrong.Load(), func(resumed bool) bool {
					if !resumed {
						firstRulePage.Add(1)
						return false
					}
					resumedRulePage.Add(1)
					return ruleThrottled.CompareAndSwap(false, true)
				}) || cloudResources.serve(t, w, r, scopeWrong.Load()) ||
					cloudResources.serveVolumes(t, w, r, volumeSize.Load()) || cloudResources.serveImages(t, w, r, scopeWrong.Load()) || cloudResources.serveZones(t, w, r) {
					return
				}
				write := func(body string) {
					if _, err := io.WriteString(w, body); err != nil {
						t.Error(err)
					}
				}
				account := item.account
				if identityWrong.Load() {
					account = "777777777777"
				}
				var resumed bool
				switch r.Host {
				case "sts.tencentcloudapi.com", "cvm.tencentcloudapi.com":
					body, err := io.ReadAll(r.Body)
					if err != nil || !validFixtureTencentSignature(r, body, key, secret) || r.Header.Get("X-TC-Region") != item.region || r.Header.Get("X-TC-Token") != sharedToken {
						t.Error("invalid Tencent request signature or scope")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					if r.Header.Get("X-TC-Action") == "GetCallerIdentity" {
						write(fmt.Sprintf(`{"Response":{"AccountId":%q,"PrincipalId":"123"}}`, account))
						return
					}
					var page struct{ Offset, Limit int }
					if json.Unmarshal(body, &page) != nil || page.Limit != 100 || (page.Offset != 0 && page.Offset != 1) || r.Header.Get("X-TC-Action") != "DescribeInstances" {
						t.Error("invalid Tencent page request")
					}
					resumed = page.Offset == 1
				case "sts.aliyuncs.com", "ecs.cn-hangzhou.aliyuncs.com":
					if !validFixtureAlibabaSignature(r, key, secret) || r.Header.Get("X-ACS-Security-Token") != sharedToken {
						t.Error("invalid Alibaba request signature")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					if r.Header.Get("X-ACS-Action") == "GetCallerIdentity" {
						write(fmt.Sprintf(`{"AccountId":%q}`, account))
						return
					}
					q := r.URL.Query()
					resumed = q.Get("NextToken") != ""
					if r.Header.Get("X-ACS-Action") != "DescribeInstances" || (resumed && q.Get("NextToken") != nextAli) || q.Get("RegionId") != item.region || q.Get("MaxResults") != "100" {
						t.Error("invalid Alibaba page request")
					}
				case "iam.myhuaweicloud.com", "ecs.cn-north-4.myhuaweicloud.com":
					if r.Method != http.MethodGet || r.Header.Get("X-Auth-Token") != huaweiToken {
						t.Error("missing Huawei project token")
					}
					if r.URL.Path == "/v3/auth/tokens" {
						if r.Header.Get("X-Subject-Token") != huaweiToken {
							t.Error("incorrect subject token")
						}
						write(fmt.Sprintf(`{"token":{"expires_at":%q,"project":{"id":%q,"domain":{"id":%q}}}}`, time.Now().UTC().Add(time.Hour).Format(time.RFC3339), project, account))
						return
					}
					q := r.URL.Query()
					resumed = q.Get("marker") != ""
					if r.URL.Path != "/v1.1/"+project+"/cloudservers/detail" || q.Get("limit") != "100" || (resumed && q.Get("marker") != firstHuawei) {
						t.Error("invalid Huawei project or marker")
					}
				default:
					t.Errorf("unexpected endpoint %s", r.Host)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if redirect.Load() {
					w.Header().Set("Location", "https://incorrect.example/forwarded")
					w.WriteHeader(http.StatusTemporaryRedirect)
					return
				}
				if resumed && (secondPage.Add(1) == 1 || pageThrottled.CompareAndSwap(true, false)) {
					w.Header().Set("Retry-After", "5")
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				if resumed && pageInterrupted.CompareAndSwap(true, false) {
					w.WriteHeader(http.StatusBadGateway)
					return
				}
				if resumed && pageDenied.CompareAndSwap(true, false) {
					switch item.name {
					case provider.TencentCVM:
						write(`{"Response":{"Error":{"Code":"AuthFailure.UnauthorizedOperation"}}}`)
					case provider.AlibabaECS:
						w.WriteHeader(http.StatusForbidden)
						write(`{"Code":"Forbidden.RAM"}`)
					case provider.HuaweiECS:
						w.WriteHeader(http.StatusForbidden)
						write(`{"error_code":"Ecs.0101","error_msg":"permission denied"}`)
					}
					return
				}
				position := 1
				repeats := resumed && pageRepeats.CompareAndSwap(true, false)
				if resumed {
					position = 2
				} else {
					firstPage.Add(1)
				}
				switch item.name {
				case provider.TencentCVM:
					write(fmt.Sprintf(`{"Response":{"TotalCount":2,"InstanceSet":[{"InstanceId":"ins-%d","InstanceName":"fixture-cvm","InstanceState":"RUNNING","ImageId":"img-1","Placement":{"Zone":"ap-guangzhou-1","ProjectId":0},"VirtualPrivateCloud":{"VpcId":"vpc-1","SubnetId":"subnet-1"},"SecurityGroupIds":["sg-1"],"SystemDisk":{"DiskId":"disk-1"}}]}}`, position))
				case provider.AlibabaECS:
					next := nextAli
					if resumed && !repeats {
						next = ""
					}
					write(fmt.Sprintf(`{"NextToken":%q,"Instances":{"Instance":[{"InstanceId":"i-%d","InstanceName":"fixture-ecs","Status":"Running","RegionId":%q,"ImageId":"m-1","ZoneId":"cn-hangzhou-a","ResourceGroupId":"rg-ecs1","VpcAttributes":{"VpcId":"vpc-1","VSwitchId":"vsw-1"},"SecurityGroupIds":{"SecurityGroupId":["sg-1"]}}]}}`, next, position, item.region))
				case provider.HuaweiECS:
					id, links := firstHuawei, ""
					if resumed && !repeats {
						id = secondHuawei
					} else {
						links = fmt.Sprintf(`,"servers_links":[{"rel":"next","href":%q}]`, "?limit=100&marker="+firstHuawei)
					}
					write(fmt.Sprintf(`{"servers":[{"id":%q,"tenant_id":%q,"name":"fixture-server","status":"ACTIVE","availability_zone":"cn-north-4a","image":{"id":%q},"addresses":{%q:[]},"security_groups":[{"id":%q}]}]%s}`, id, project, cloudResources.id(provider.Image), cloudResources.id(provider.Network), cloudResources.id(provider.SecurityGroup), links))
				}
			}))
			defer server.Close()
			endpoint, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			transport := cloudFixtureTransport{endpoint, server.Client().Transport}
			profile := publiccloud.Config{Regions: []string{item.region}, AccountID: item.account}
			if item.name == provider.HuaweiECS {
				profile.ProjectID, profile.IAMToken = project, huaweiToken
			} else {
				profile.AccessKeyID, profile.AccessKeySecret, profile.SecurityToken = key, secret, sharedToken
			}
			ref := "fixture/" + item.cli
			path := filepath.Join(t.TempDir(), "profile.json")
			encoded, err := json.Marshal(struct {
				Ref string `json:"credential_ref"`
				publiccloud.Config
			}{ref, profile})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, encoded, 0600); err != nil {
				t.Fatal(err)
			}
			const base = "/v1/tenants/tenant/projects/project"
			registered := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, base+"/cloud-accounts", strings.NewReader(fmt.Sprintf(`{"id":%q,"provider":%q,"credential_ref":%q}`, item.cli, item.name, ref)))
			request.Header.Set("Authorization", "Bearer "+bearer)
			request.Header.Set("Content-Type", "application/json")
			app.ServeHTTP(registered, request)
			if registered.Code != http.StatusCreated {
				t.Fatalf("account registration status %d: %s", registered.Code, registered.Body)
			}
			check := []string{"verify-" + item.cli, "tenant", item.cli}
			scan := []string{"scan-" + item.cli, "tenant", item.cli, item.region, "instance"}
			if !cloudmanager.ValidCommand(check) || !cloudmanager.ValidCommand(scan) {
				t.Fatal("commands are not registered")
			}
			pitrExec(t, db, `INSERT INTO cmp_cloud_read_budgets(provider,remote_identity,region,api_class,min_interval_ms,next_at)
				VALUES ($1,$2,$3,'identity',10,clock_timestamp()+interval '1 hour')`, item.name, item.identity, item.region)
			if err := cloud.RunPublicCloud(ctx, db, check, item.name, path, transport); !provider.IsFailure(err, provider.Throttled) || requests.Load() != 0 {
				t.Fatalf("pending account verification bypassed the remote identity budget: requests=%d error=%v", requests.Load(), err)
			}
			pitrExec(t, db, `DELETE FROM cmp_cloud_read_budgets WHERE provider=$1 AND remote_identity=$2`, item.name, item.identity)
			identityWrong.Store(true)
			if err := cloud.RunPublicCloud(ctx, db, check, item.name, path, transport); !provider.IsFailure(err, provider.Unauthorized) {
				t.Fatalf("foreign identity accepted: %v", err)
			}
			identityWrong.Store(false)
			if err := cloud.RunPublicCloud(ctx, db, check, item.name, path, transport); err != nil {
				t.Fatal(err)
			}
			var remote, mode string
			var accountRevision int64
			if err := db.QueryRowContext(ctx, "SELECT remote_identity,mode,credential_revision FROM cmp_cloud_accounts WHERE account_id=$1", item.cli).Scan(&remote, &mode, &accountRevision); err != nil || remote != item.identity || mode != "read_only" {
				t.Fatalf("incorrect account binding: %s %s %v", remote, mode, err)
			}
			scheduleResponse(t, app, http.MethodPut, base+"/cloud-accounts/"+item.cli+"/tag-assignment", bearer, `"0"`,
				fmt.Sprintf(`{"account_revision":"%d","rules":[],"remote_project_bindings":[{"remote_project":%q,"target_project":"project"}]}`, accountRevision, item.remoteProject), http.StatusOK)
			redirect.Store(true)
			if err := cloud.RunPublicCloud(ctx, db, scan, item.name, path, transport); !provider.IsFailure(err, provider.InvalidResponse) {
				t.Fatalf("redirect accepted: %v", err)
			}
			redirect.Store(false)
			var throttled *provider.Failure
			err = cloud.RunPublicCloud(ctx, db, scan, item.name, path, transport)
			if !errors.As(err, &throttled) || throttled.Kind != provider.Throttled || throttled.RetryAfter != 5*time.Second {
				t.Fatalf("throttle classification: %v", err)
			}
			var cursor string
			if err := db.QueryRowContext(ctx, "SELECT cursor FROM cmp_inventory_scopes WHERE account_id=$1 AND kind='instance'", item.cli).Scan(&cursor); err != nil || cursor != item.cursor {
				t.Fatalf("checkpoint mismatch: %q %v", cursor, err)
			}
			pitrExec(t, db, `INSERT INTO cmp_cloud_read_budgets(provider,remote_identity,region,api_class,min_interval_ms,next_at)
				VALUES ($1,$2,$3,'control-read',10,clock_timestamp()+interval '1 hour')`, item.name, item.identity, item.region)
			if err := cloud.RunPublicCloud(ctx, db, scan, item.name, path, transport); !provider.IsFailure(err, provider.Throttled) ||
				firstPage.Load() != 1 || secondPage.Load() != 1 {
				t.Fatalf("manual continuation bypassed the shared budget: first=%d second=%d error=%v", firstPage.Load(), secondPage.Load(), err)
			}
			var checkpointRetained bool
			if err := db.QueryRowContext(ctx, `SELECT running AND cursor=$2 AND lease_until<=clock_timestamp()
				FROM cmp_inventory_scopes WHERE account_id=$1 AND kind='instance'`, item.cli, item.cursor).Scan(&checkpointRetained); err != nil || !checkpointRetained {
				t.Fatalf("manual continuation lost the checkpoint or held the lease: retained=%t error=%v", checkpointRetained, err)
			}
			pitrExec(t, db, `DELETE FROM cmp_cloud_read_budgets WHERE provider=$1 AND remote_identity=$2`, item.name, item.identity)
			if err := cloud.RunPublicCloud(ctx, db, scan, item.name, path, transport); err != nil {
				t.Fatal(err)
			}
			if firstPage.Load() != 1 || secondPage.Load() != 2 {
				t.Fatalf("did not resume from committed checkpoint: %d %d", firstPage.Load(), secondPage.Load())
			}
			runProviderScheduleWithTransport(t, db, inventory.Key{Tenant: "tenant", Account: item.cli, Region: item.region, Kind: provider.Instance}, ref, path, transport)
			if firstPage.Load() != 2 || secondPage.Load() != 3 {
				t.Fatalf("scheduled instance scan did not read both pages: %d %d", firstPage.Load(), secondPage.Load())
			}
			verifyScheduledInventoryBudget(t, db, inventory.Key{Tenant: "tenant", Account: item.cli, Region: item.region, Kind: provider.Instance},
				item.name, item.cursor, ref, path, transport, &firstPage, &secondPage)
			w := httptest.NewRecorder()
			request = httptest.NewRequest(http.MethodGet, base+"/assets?kind=instance&account="+item.cli, nil)
			request.Header.Set("Authorization", "Bearer "+bearer)
			app.ServeHTTP(w, request)
			var assets struct{ Data inventory.Assets }
			if err := json.Unmarshal(w.Body.Bytes(), &assets); err != nil || w.Code != http.StatusOK || len(assets.Data.Items) != 2 || assets.Data.Items[0].Provider != item.name {
				t.Fatalf("asset API mismatch %d %s: %v", w.Code, w.Body, err)
			}
			for _, asset := range assets.Data.Items {
				if asset.OwnershipSource != "remote_project" {
					t.Fatalf("provider project evidence did not assign the asset: %+v", asset)
				}
			}
			verifyPreservation := captureInventoryPreservationFixture(t, db, bearer, assets.Data.Items)
			verifyPreservation("insufficient_complete_scans", "insufficient_complete_scans")
			pageThrottled.Store(true)
			if err := cloud.RunPublicCloud(ctx, db, scan, item.name, path, transport); !provider.IsFailure(err, provider.Throttled) {
				t.Fatalf("fixture did not throttle the sentinel scan: %v", err)
			}
			verifyPreservation("not_observed", "not_observed")
			if err := cloud.RunPublicCloud(ctx, db, scan, item.name, path, transport); err != nil {
				t.Fatalf("resume throttled sentinel scan: %v", err)
			}
			verifyInventoryAuthorizationRestart(t, db, item.cli, &pageDenied, &firstPage, &secondPage, func() error {
				return cloud.RunPublicCloud(ctx, db, scan, item.name, path, transport)
			})
			verifyInventoryPageCommitRecovery(t, db, item.cli, &firstPage, &secondPage, transport, func(db *sql.DB, transport http.RoundTripper) error {
				return cloud.RunPublicCloud(ctx, db, scan, item.name, path, transport)
			})
			verifyPreservation("preserved", "preserved")
			verifyScheduledInventoryScanLogs(t, db, inventory.Key{Tenant: "tenant", Account: item.cli, Region: item.region, Kind: provider.Instance},
				item.name, ref, path, transport, &pageInterrupted, &pageDenied, &pageThrottled,
				[]string{key, secret, sharedToken, huaweiToken, nextAli, firstHuawei})
			injectRestoredInventoryRemoval(t, db, assets.Data.Items[1])
			verifyPreservation("preserved", "removal_history_changed")
			replaceInventoryDiscovery(t, db, assets.Data.Items[0])
			verifyPreservation("scope_changed", "removal_history_changed")
			if item.name == provider.AlibabaECS || item.name == provider.HuaweiECS {
				beforeFirst, beforeSecond := firstPage.Load(), secondPage.Load()
				pageRepeats.Store(true)
				if err := cloud.RunPublicCloud(ctx, db, scan, item.name, path, transport); !errors.Is(err, provider.ErrInventoryCursorLoop) || !provider.IsFailure(err, provider.InvalidResponse) {
					t.Fatalf("expected cyclic pagination to fail: %v", err)
				}
				if err := cloud.RunPublicCloud(ctx, db, scan, item.name, path, transport); err != nil {
					t.Fatalf("restart scan: %v", err)
				}
				if firstPage.Load() != beforeFirst+2 || secondPage.Load() != beforeSecond+2 {
					t.Fatalf("cycle recovery did not start from the first page: %d %d", firstPage.Load(), secondPage.Load())
				}
			}
			for _, kind := range []provider.Kind{provider.Network, provider.Subnet, provider.SecurityGroup, provider.Volume, provider.Image, provider.Zone} {
				scan[4] = string(kind)
				if !cloudmanager.ValidCommand(scan) {
					t.Fatalf("invalid resource scan %s", kind)
				}
				if err := cloud.RunPublicCloud(ctx, db, scan, item.name, path, transport); err != nil {
					t.Fatalf("scan %s: %v", kind, err)
				}
			}
			cloudResources.checkVolumeInventory(t, app, base, item.cli, bearer, &volumeSize, func() error {
				return cloud.RunPublicCloud(ctx, db, []string{scan[0], scan[1], scan[2], scan[3], string(provider.Volume)}, item.name, path, transport)
			})
			scan[4] = string(provider.SecurityGroupRule)
			if !cloudmanager.ValidCommand(scan) {
				t.Fatal("security rule scan command is not registered")
			}
			err = cloud.RunPublicCloud(ctx, db, scan, item.name, path, transport)
			if !errors.As(err, &throttled) || throttled.Kind != provider.Throttled || throttled.RetryAfter != 3*time.Second {
				t.Fatalf("security rule scan throttle: %v", err)
			}
			var ruleCursor string
			if err := db.QueryRowContext(ctx, "SELECT cursor FROM cmp_inventory_scopes WHERE account_id=$1 AND kind='security-group-rule'",
				item.cli).Scan(&ruleCursor); err != nil || ruleCursor == "" {
				t.Fatalf("missing committed security rule cursor: %v", err)
			}
			if err := cloud.RunPublicCloud(ctx, db, scan, item.name, path, transport); err != nil {
				t.Fatalf("security rule scan continuation: %v", err)
			}
			if firstRulePage.Load() != 1 || resumedRulePage.Load() != 2 {
				t.Fatalf("incorrect rule continuation requests: first %d, resumed %d", firstRulePage.Load(), resumedRulePage.Load())
			}
			for _, kind := range []provider.Kind{provider.Network, provider.Subnet, provider.SecurityGroup, provider.SecurityGroupRule, provider.Volume, provider.Image, provider.Zone, provider.Instance} {
				w = httptest.NewRecorder()
				path := base + "/assets/topology?kind=" + string(kind) + "&account=" + item.cli
				request = httptest.NewRequest(http.MethodGet, path, nil)
				request.Header.Set("Authorization", "Bearer "+bearer)
				app.ServeHTTP(w, request)
				var topology struct{ Data inventory.Topology }
				if err := json.Unmarshal(w.Body.Bytes(), &topology); err != nil || w.Code != http.StatusOK || len(topology.Data.Nodes) == 0 {
					t.Fatalf("topology for %s: %d %s: %v", kind, w.Code, w.Body, err)
				}
				cloudResources.checkTopology(t, kind, topology.Data.Nodes)
				if item.name == provider.AlibabaECS && kind == provider.Network {
					if topology.Data.Next == "" {
						t.Fatal("missing cursor for remaining Alibaba VPC")
					}
					w = httptest.NewRecorder()
					request = httptest.NewRequest(http.MethodGet, path+"&cursor="+url.QueryEscape(topology.Data.Next), nil)
					request.Header.Set("Authorization", "Bearer "+bearer)
					app.ServeHTTP(w, request)
					var last struct{ Data inventory.Topology }
					if err := json.Unmarshal(w.Body.Bytes(), &last); err != nil || w.Code != http.StatusOK ||
						len(last.Data.Nodes) != 1 || last.Data.Next != "" {
						t.Fatalf("Alibaba VPC continuation: %d %s: %v", w.Code, w.Body, err)
					}
				}
			}
			elasticIPs.exercise(t, db, app, bearer, item.cli, ref, func(ctx context.Context) error {
				return cloud.RunPublicCloud(ctx, db, []string{scan[0], scan[1], scan[2], scan[3], string(provider.ElasticIP)}, item.name, path, transport)
			})
			snapshotCommand := []string{scan[0], scan[1], scan[2], scan[3], string(provider.Snapshot)}
			scanSnapshots := func(ctx context.Context) error {
				return cloud.RunPublicCloud(ctx, db, snapshotCommand, item.name, path, transport)
			}
			var scanV5 func(context.Context) error
			if item.name == provider.HuaweiECS {
				v5 := profile
				v5.HuaweiSnapshotAPI = "v5"
				v5Path := filepath.Join(filepath.Dir(path), "profile-v5.json")
				encodedV5, err := json.Marshal(cloud.PublicCloudProfile{Ref: ref, Config: v5})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(v5Path, encodedV5, 0600); err != nil {
					t.Fatal(err)
				}
				scanV5 = func(ctx context.Context) error {
					return cloud.RunPublicCloud(ctx, db, snapshotCommand, item.name, v5Path, transport)
				}
			}
			snapshots.exercise(t, db, app, bearer, item.cli, ref, scanSnapshots, scanV5)
			client, err := publiccloud.Connect(ctx, item.name, profile, transport)
			if err != nil {
				t.Fatal(err)
			}
			scopeWrong.Store(true)
			kind := provider.Network
			if item.name == provider.TencentCVM {
				kind = provider.SecurityGroup
			}
			scope := provider.Scope{Provider: item.name, RemoteIdentity: item.identity, Region: item.region, Kind: kind}
			if _, err := client.Discover(ctx, scope, ""); !provider.IsFailure(err, provider.Unauthorized) {
				t.Fatalf("foreign network scope accepted: %v", err)
			}
			scope.Kind = provider.Image
			if _, err := client.Discover(ctx, scope, ""); !provider.IsFailure(err, provider.Unauthorized) {
				t.Fatalf("foreign image accepted: %v", err)
			}
			scope.Kind = provider.SecurityGroupRule
			if _, err := client.Discover(ctx, scope, ""); !provider.IsFailure(err, provider.Unauthorized) {
				t.Fatalf("foreign rule scope accepted: %v", err)
			}
			scope.Kind = provider.Zone
			if _, err := client.Discover(ctx, scope, "unexpected"); !provider.IsFailure(err, provider.ExpiredCursor) {
				t.Fatalf("accepted an invalid cursor for a single-page collection: %v", err)
			}
			if item.name == provider.AlibabaECS {
				var found bool
				if err := db.QueryRowContext(ctx, `SELECT EXISTS (
					SELECT FROM cmp_inventory_objects AS o JOIN cmp_inventory_scopes AS s USING (scope_id)
					WHERE s.account_id=$1 AND s.kind='image' AND o.external_id='m-101' AND o.removed_at IS NULL
				)`, item.cli).Scan(&found); err != nil || !found {
					t.Fatalf("missing persisted image from second provider page: %v", err)
				}
			}
		})
	}
}

func verifyInventoryPageCommitRecovery(t *testing.T, db *sql.DB, account string, firstPage, secondPage *atomic.Int32,
	upstream http.RoundTripper, scan func(*sql.DB, http.RoundTripper) error) {
	t.Helper()
	pitrExec(t, db, `CREATE SEQUENCE fixture_inventory_commit_conflict;
		CREATE FUNCTION fixture_fail_inventory_page() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NOT (SELECT is_called FROM fixture_inventory_commit_conflict) THEN
				PERFORM nextval('fixture_inventory_commit_conflict');
				RAISE EXCEPTION 'fixture inventory page commit conflict' USING ERRCODE='40001';
			END IF;
			RETURN NEW;
		END $$;
		CREATE CONSTRAINT TRIGGER fixture_inventory_page AFTER UPDATE ON cmp_inventory_scopes
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.cursor<>'' AND NEW.cursor<>OLD.cursor)
			EXECUTE FUNCTION fixture_fail_inventory_page();`)
	defer pitrExec(t, db, `DROP TRIGGER fixture_inventory_page ON cmp_inventory_scopes;
		DROP FUNCTION fixture_fail_inventory_page();
		DROP SEQUENCE fixture_inventory_commit_conflict;`)
	workerDB, fault := workerDBWithLostCommitReply(t, db)
	beforeFirst, beforeSecond := firstPage.Load(), secondPage.Load()
	lostReplies := 0
	err := scan(workerDB, pitrPowerTransport(func(req *http.Request) (*http.Response, error) {
		pages := firstPage.Load() + secondPage.Load()
		response, err := upstream.RoundTrip(req)
		if err == nil && firstPage.Load()+secondPage.Load() != pages {
			if fault.replyLost.Swap(false) {
				lostReplies++
			}
			fault.armed.Store(true)
		}
		return response, err
	}))
	if fault.replyLost.Load() {
		lostReplies++
	}
	if err != nil || lostReplies != 2 || firstPage.Load() != beforeFirst+1 || secondPage.Load() != beforeSecond+1 {
		t.Fatalf("inventory page recovery: first=%d second=%d lost_commit_replies=%d error=%v",
			firstPage.Load()-beforeFirst, secondPage.Load()-beforeSecond, lostReplies, err)
	}
	var complete, conflicted bool
	err = db.QueryRowContext(t.Context(), `SELECT NOT running AND cursor='' AND completed_at IS NOT NULL
		AND completed_credential_revision=credential_revision, (SELECT is_called FROM fixture_inventory_commit_conflict)
		FROM cmp_inventory_scopes WHERE (tenant_id,account_id,kind)=('tenant',$1,'instance')`, account).Scan(&complete, &conflicted)
	if err != nil || !complete || !conflicted {
		t.Fatalf("inventory completion: complete=%t conflict=%t error=%v", complete, conflicted, err)
	}
}

func fixtureDigest(value []byte) string {
	checksum := sha256.Sum256(value)
	return hex.EncodeToString(checksum[:])
}
func fixtureHMAC(key []byte, value string) []byte {
	h := hmac.New(sha256.New, key)
	_, _ = io.WriteString(h, value)
	return h.Sum(nil)
}

func validFixtureTencentSignature(r *http.Request, body []byte, key, secret string) bool {
	if r.Method != http.MethodPost || r.URL.Path != "/" {
		return false
	}
	timestamp, err := strconv.ParseInt(r.Header.Get("X-TC-Timestamp"), 10, 64)
	if err != nil {
		return false
	}
	date := time.Unix(timestamp, 0).UTC().Format("2006-01-02")
	service, _, _ := strings.Cut(r.Host, ".")
	scope := fmt.Sprintf("%s/%s/tc3_request", date, service)
	headers := "content-type;host"
	canonicalHeaders := fmt.Sprintf("content-type:%s\nhost:%s\n", r.Header.Get("Content-Type"), r.Host)
	if marker := r.Header.Get("X-TC-RequestClient"); marker != "" {
		headers += ";x-tc-requestclient"
		canonicalHeaders += "x-tc-requestclient:" + marker + "\n"
	}
	canonical := "POST\n/\n\n" + canonicalHeaders + "\n" + headers + "\n" + fixtureDigest(body)
	message := strings.Join([]string{"TC3-HMAC-SHA256", r.Header.Get("X-TC-Timestamp"), scope, fixtureDigest([]byte(canonical))}, "\n")
	sig := fixtureHMAC(fixtureHMAC(fixtureHMAC(fixtureHMAC([]byte("TC3"+secret), date), service), "tc3_request"), message)
	return r.Header.Get("Authorization") == fmt.Sprintf("TC3-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%x", key, scope, headers, sig)
}

func validFixtureAlibabaSignature(r *http.Request, key, secret string) bool {
	if r.Method != http.MethodPost || r.URL.Path != "/" {
		return false
	}
	return validFixtureAlibabaRequestSignature(r, key, secret)
}

func validFixtureAlibabaRequestSignature(r *http.Request, key, secret string) bool {
	if r.Header.Get("X-ACS-Signature-Nonce") == "" {
		return false
	}
	signed := "host;x-acs-action;x-acs-content-sha256;x-acs-date;x-acs-security-token;x-acs-signature-nonce;x-acs-version"
	var payload []byte
	if r.Header.Get("Content-Type") == "application/x-www-form-urlencoded" {
		var err error
		payload, err = io.ReadAll(r.Body)
		if err != nil || len(payload) == 0 {
			return false
		}
		r.Body = io.NopCloser(bytes.NewReader(payload))
		signed = "content-type;" + signed
	}
	if r.Header.Get("X-ACS-Content-Sha256") != fixtureDigest(payload) {
		return false
	}
	var headers strings.Builder
	for name := range strings.SplitSeq(signed, ";") {
		if name == "host" {
			fmt.Fprintf(&headers, "host:%s\n", r.Host)
			continue
		}
		fmt.Fprintf(&headers, "%s:%s\n", name, r.Header.Get(name))
	}
	canonical := fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n%s", r.Method, r.URL.EscapedPath(), r.URL.RawQuery, headers.String(), signed, fixtureDigest(payload))
	sig := fixtureHMAC([]byte(secret), "ACS3-HMAC-SHA256\n"+fixtureDigest([]byte(canonical)))
	return r.Header.Get("Authorization") == fmt.Sprintf("ACS3-HMAC-SHA256 Credential=%s,SignedHeaders=%s,Signature=%x", key, signed, sig)
}
