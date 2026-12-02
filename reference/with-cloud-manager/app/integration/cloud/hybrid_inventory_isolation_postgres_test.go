package cloudtest

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceHybridInventoryIsolatesStalledSite(t *testing.T) {
	db := dbtest.Open(t)
	db.SetMaxOpenConns(4)
	seedInventoryProviderProject(t, db)
	execFreshness(t, db, `INSERT INTO cmp_cloud_accounts
		(tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode,credential_revision)
		VALUES ('tenant','offline','project','openstack','site:project','fixture/offline','read_only',1),
		       ('tenant','online','project','aws-ec2','aws:123456789012','fixture/online','read_only',1);
		INSERT INTO cmp_inventory_schedules (tenant_id,account_id,region,kind,interval_seconds)
		VALUES ('tenant','offline','RegionOne','instance',300)`)
	dir := t.TempDir()
	setHybridAWSWorkloadCredentials(t, dir)
	profiles := make(map[string]string)
	for ref, contents := range map[string]string{
		"fixture/offline": `{"credential_ref":"fixture/offline","site":"site","project":"project",
			"identity_url":"https://keystone.example.invalid/v3","endpoint_origins":["https://nova.example.invalid"],
			"application_id":"fixture-application","secret":"fixture-secret"}`,
		"fixture/online": `{"credential_ref":"fixture/online","region":"us-east-1",
			"role_arn":"arn:aws:iam::123456789012:role/inventory","external_id":"fixture-external"}`,
	} {
		path := filepath.Join(dir, filepath.Base(ref)+".json")
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		profiles[ref] = path
	}
	fixture := &hybridInventoryFixture{t: t}
	fixture.pageStatus.Store(http.StatusOK)
	blocked := make(chan struct{}, 1)
	readEnded := make(chan struct{}, 1)
	transport := stalledSiteTransport{fixture: fixture, blocked: blocked, readEnded: readEnded}
	ctx, stop := context.WithTimeout(t.Context(), 12*time.Second)
	controllerResult := make(chan error, 1)
	go func() {
		controllerResult <- controller.NewStore(db).RunInventory(ctx, cloud.InventoryScheduleExecutor(db, profiles, transport))
	}()
	defer func() {
		stop()
		select {
		case err := <-controllerResult:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(6 * time.Second):
			t.Error("inventory controller did not shut down")
			return
		}
		var released bool
		err := db.QueryRowContext(t.Context(), `SELECT
			(SELECT lease_until IS NULL FROM cmp_inventory_schedules
			 WHERE account_id='offline' AND region='RegionOne') AND
			(SELECT lease_until IS NULL FROM cmp_inventory_account_dispatch
			 WHERE tenant_id='tenant' AND account_id='offline')`).Scan(&released)
		if err != nil || !released {
			t.Errorf("offline site leases were not released: %v", err)
		}
	}()
	select {
	case <-blocked:
	case <-ctx.Done():
		t.Fatal("offline site did not reach the blocked Nova request")
	}
	execFreshness(t, db, `INSERT INTO cmp_inventory_schedules (tenant_id,account_id,region,kind,interval_seconds)
		VALUES ('tenant','offline','OtherRegion','instance',300),('tenant','online','us-east-1','instance',300)`)
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		var outcome string
		var sameAccountWaiting bool
		err := db.QueryRowContext(ctx, `SELECT
			(SELECT COALESCE(last_outcome,'') FROM cmp_inventory_schedules WHERE account_id='online'),
			(SELECT fence=0 AND lease_until IS NULL FROM cmp_inventory_schedules
			 WHERE account_id='offline' AND region='OtherRegion')`).Scan(&outcome, &sameAccountWaiting)
		if err != nil || !sameAccountWaiting {
			t.Fatalf("offline account's second scope was not isolated: %v", err)
		}
		if outcome == "success" {
			break
		}
		if outcome != "" {
			t.Fatalf("healthy account attempt did not succeed: %s", outcome)
		}
		select {
		case <-ticker.C:
		case <-readEnded:
			t.Fatal("the blocked Nova request ended before the healthy site completed")
		case <-ctx.Done():
			t.Fatal("offline OpenStack site blocked healthy AWS inventory")
		}
	}
	select {
	case <-readEnded:
		t.Fatal("the AWS schedule completed after the offline site unblocked")
	default:
	}
	read := readHybridInventoryState(t, db, inventory.Key{Tenant: "tenant", Account: "online", Region: "us-east-1", Kind: provider.Instance})
	assertHybridInventoryState(t, read, "", false)
	if fixture.firstPages.Load() != 1 {
		t.Fatalf("healthy site was claimed more than once: %d", fixture.firstPages.Load())
	}
}

type stalledSiteTransport struct {
	fixture   http.RoundTripper
	blocked   chan<- struct{}
	readEnded chan<- struct{}
}

func (s stalledSiteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host == "nova.example.invalid" {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		select {
		case s.blocked <- struct{}{}:
		default:
		}
		<-req.Context().Done()
		select {
		case s.readEnded <- struct{}{}:
		default:
		}
		return nil, req.Context().Err()
	}
	return s.fixture.RoundTrip(req)
}
