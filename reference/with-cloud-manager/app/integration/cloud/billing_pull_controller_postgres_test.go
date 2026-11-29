package cloudtest

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	billingservice "with-cloud-manager/app/services/billing"
	"with-cloud-manager/internal/billing"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/provider"
)

func TestBillingPullControllerIsolatesSlowAccounts(t *testing.T) {
	verifyBillingPullControllerShutdown(t, false)
}

func TestBillingPullControllerReportsLeaseReleaseFailure(t *testing.T) {
	verifyBillingPullControllerShutdown(t, true)
}

func verifyBillingPullControllerShutdown(t *testing.T, rejectRelease bool) {
	t.Helper()
	ctx := t.Context()
	db := dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	pitrExec(t, db, `INSERT INTO cmp_tenants VALUES ('tenant');
		INSERT INTO cmp_projects VALUES ('tenant','finance')`)
	pitrExec(t, db, `INSERT INTO cmp_cloud_accounts(tenant_id,project_id,account_id,provider,remote_identity,credential_ref,mode) VALUES
		('tenant','finance','tc','tencent-cvm','10001','fixture','read_only'),
		('tenant','finance','ali','alibaba-ecs','10002','fixture','read_only'),
		('tenant','finance','hw','huawei-ecs',$1,'fixture','read_only')`, strings.Repeat("a", 32)+":"+strings.Repeat("b", 32))
	const slowPath, sameAccountPath, aliPath, hwPath = "tc-dec.csv", "tc-nov.csv", "ali.csv", "hw.csv"
	profiles := []billingservice.BillingPullProfile{
		rollingBillingProfile(provider.TencentCVM, "tc", "ap-guangzhou", "exports-1250000000"),
		rollingBillingProfile(provider.TencentCVM, "tc", "ap-guangzhou", "exports-1250000000"),
		rollingBillingProfile(provider.AlibabaECS, "ali", "cn-hangzhou", "exports-ali"),
		rollingBillingProfile(provider.HuaweiECS, "hw", "cn-north-4", "exports-hw"),
	}
	for i, path := range []string{slowPath, sameAccountPath, aliPath, hwPath} {
		profiles[i].MonthWindow, profiles[i].Period, profiles[i].Objects[0].Key = nil, "2026-12", path
	}
	profiles[1].Period = "2026-11"
	profiles[3].Manifest.Columns.Project = "Project"
	requested, allowAli, slowCanceled := make(chan string, len(profiles)), make(chan struct{}), make(chan struct{})
	transport := billingControllerTransport(func(req *http.Request) (*http.Response, error) {
		path := strings.TrimPrefix(req.URL.Path, "/")
		requested <- path
		switch path {
		case slowPath:
			<-req.Context().Done()
			close(slowCanceled)
			return nil, req.Context().Err()
		case aliPath:
			select {
			case <-req.Context().Done():
				return nil, req.Context().Err()
			case <-allowAli:
			}
		}
		return &http.Response{StatusCode: http.StatusNotFound, Header: make(http.Header), Body: http.NoBody}, nil
	})
	store := billing.NewStore(db)
	calendar := func() time.Time { return time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC) }
	profilePath := writeBillingPullProfiles(t, profiles...)
	plan, err := billingservice.LoadBillingPullPlan(store, profilePath, transport, calendar())
	if err != nil {
		t.Fatal(err)
	}
	controllerCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	var controllerErr error
	go func() {
		defer close(done)
		controllerErr = billingservice.RunBillingPullController(controllerCtx, plan, calendar)
	}()
	t.Cleanup(func() {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("billing controller did not exit")
		}
	})
	nextRequest := func() string {
		t.Helper()
		select {
		case path := <-requested:
			return path
		case <-time.After(3 * time.Second):
			t.Fatal("another account could not start while the slow request was pending")
			return ""
		}
	}
	started := map[string]bool{nextRequest(): true, nextRequest(): true}
	if len(started) != 2 || !started[slowPath] || !started[aliPath] {
		t.Fatalf("unexpected initial accounts: %v", started)
	}
	manual := profiles[1].Key
	args := []string{"billing-pull", manual.Tenant, manual.Project, manual.Account, manual.Period, manual.Source}
	if err := billingservice.RunBillingPull(ctx, db, args, profilePath, io.Discard, transport); !errors.Is(err, billing.ErrPullAccountBusy) {
		t.Fatalf("manual command could not detect the other period's lease: %v", err)
	}
	select {
	case path := <-requested:
		t.Fatalf("third pull entered while both slots were held: %s", path)
	case <-time.After(150 * time.Millisecond):
	}
	close(allowAli)
	if path := nextRequest(); path != hwPath {
		t.Fatalf("another period from the blocked account used a free slot: %s", path)
	}
	waitRollingBill(t, store, profiles[3].Key, "not_found")
	if rejectRelease {
		pitrExec(t, db, `ALTER TABLE cmp_billing_pull_jobs ADD CONSTRAINT reject_release
			CHECK (lease_token IS NOT NULL) NOT VALID`)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("controller did not wait for cancellation")
	}
	select {
	case <-slowCanceled:
	default:
		t.Fatal("controller returned with a live provider request")
	}
	status, err := store.PullStatus(ctx, profiles[0].Key)
	if err != nil {
		t.Fatal(err)
	}
	if rejectRelease {
		if !errors.Is(controllerErr, billing.ErrPullRelease) || status.Outcome != "pulling" {
			t.Fatalf("release failure was not reported or changed the active lease: %+v %v", status, controllerErr)
		}
	} else if controllerErr != nil || status.Outcome != "pending" || status.AttemptedAt != nil {
		t.Fatalf("controller did not restore the canceled task: %+v %v", status, controllerErr)
	}
}

type billingControllerTransport func(*http.Request) (*http.Response, error)

func (f billingControllerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}
