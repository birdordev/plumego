package billingservice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"with-cloud-manager/internal/billing"
	"with-cloud-manager/internal/dbschema"
)

const BillingPullProfiles = "CLOUD_MANAGER_BILLING_PULL_PROFILES"
const billingPullUsage = "usage: cloud-manager billing-pull-controller | billing-pull TENANT PROJECT ACCOUNT PERIOD SOURCE | billing-pull-status TENANT PROJECT ACCOUNT PERIOD SOURCE | billing-pull-source TENANT PROJECT ACCOUNT PERIOD SOURCE SHA256 OBJECT_NUMBER | billing-pull-{replay,evidence} TENANT PROJECT ACCOUNT PERIOD SOURCE SHA256"

func RunBillingPull(ctx context.Context, db *sql.DB, args []string, path string, output io.Writer, transport http.RoundTripper) error {
	store := billing.NewStore(db)
	switch args[0] {
	case "billing-pull-controller", "billing-pull", "billing-pull-replay", "billing-pull-evidence":
		check, cancel := context.WithTimeout(ctx, time.Second)
		var ready bool
		claimsLease := args[0] == "billing-pull-controller" || args[0] == "billing-pull"
		err := db.QueryRowContext(check, `SELECT count(*)=4 AND (NOT $5 OR
			(SELECT count(*)=2 FROM cmp_migrations WHERE version IN ($6,$7)))
			FROM cmp_migrations WHERE version IN ($1,$2,$3,$4)`, billing.ReadBudgetMigration, dbschema.CloudReadBudgetMigration,
			billing.PullCompletionMigration, billing.PullArchiveProfileMigration, claimsLease, billing.PullAccountLeaseMigration, billing.PullCooldownMigration).Scan(&ready)
		cancel()
		if err != nil || !ready {
			return errors.New("billing pull schema is unavailable; run cloud-manager migrate")
		}
	}
	if args[0] == "billing-pull-controller" {
		plan, err := LoadBillingPullPlan(store, path, transport, time.Now())
		if err != nil {
			return err
		}
		return RunBillingPullController(ctx, plan, time.Now)
	}
	key := billing.Key{Tenant: args[1], Project: args[2], Account: args[3], Period: args[4], Source: args[5]}
	if !key.Valid() {
		return errors.New(billingPullUsage)
	}
	ctx, cancel := context.WithTimeout(ctx, 70*time.Second)
	defer cancel()
	switch args[0] {
	case "billing-pull":
		return PullConfiguredBill(ctx, store, path, key, output, transport, time.Now())
	case "billing-pull-status":
		status, err := store.PullStatus(ctx, key)
		if err != nil {
			return billingStorageError(err)
		}
		return json.NewEncoder(output).Encode(status)
	case "billing-pull-replay":
		report, err := store.VerifyPulledExport(ctx, key, args[6])
		if err != nil {
			return billingStorageError(err)
		}
		return json.NewEncoder(output).Encode(report)
	case "billing-pull-evidence":
		evidence, err := store.VerifyPulledExportEvidence(ctx, key, args[6])
		if err != nil {
			return billingStorageError(err)
		}
		return json.NewEncoder(output).Encode(evidence)
	case "billing-pull-source":
		number, err := strconv.Atoi(args[7])
		if err != nil || strconv.Itoa(number) != args[7] {
			return errors.New(billingPullUsage)
		}
		data, err := store.PulledObject(ctx, key, args[6], number)
		if err != nil {
			return billingStorageError(err)
		}
		_, err = output.Write(data)
		return err
	default:
		return errors.New(billingPullUsage)
	}
}

func PullConfiguredBill(ctx context.Context, store billing.Store, path string, key billing.Key, output io.Writer, transport http.RoundTripper, now time.Time) error {
	plan, err := LoadBillingPullPlan(store, path, transport, now)
	if err != nil {
		return err
	}
	job, ok := plan.Find(key)
	if !ok {
		return errors.New("billing pull scope is not configured")
	}
	status, err := job.puller.RunOnce(ctx, true)
	if err != nil {
		return billingStorageError(err)
	}
	if err := json.NewEncoder(output).Encode(status); err != nil {
		return err
	}
	switch status.Outcome {
	case "published", "unchanged", "replayed", "historical":
		return nil
	case "deferred":
		return errors.New("billing pull deferred by read budget")
	default:
		return errors.New("billing pull did not publish a report")
	}
}
