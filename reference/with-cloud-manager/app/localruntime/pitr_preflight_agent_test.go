package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/delivery"
)

func TestPITRPreflightHeartbeatStopsOnLeaseLoss(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000072"
	const route = "/site/pitr-preflights/" + id + "/renew"
	const token = "fixture-token"
	lease := strings.Repeat("a", 26)
	root := t.TempDir()
	profile, tokenFile := filepath.Join(root, "pitr.json"), filepath.Join(root, "token")
	rpo, before, after := int64(1000), int64(1), int64(2)
	now := time.Now().UTC().Truncate(time.Second)
	retirementFixtureJSON(t, profile, delivery.PostgresPITRApprovalProfile{
		Restore: delivery.PostgresPITRProfile{Destination: filepath.Join(root, "isolated"), RecoverUntil: now.Add(-time.Second)},
		Name:    "billing", Database: "billing", Role: "postgres", ConsoleRecovery: true,
		Witness:   delivery.PITRWitness{Table: "ledger", KeyColumn: "id", BeforeKey: &before, AfterKey: &after, Column: "body", SHA256: strings.Repeat("b", 64)},
		FailureAt: now, MaxRPOMS: &rpo, MaxRTOMS: 500,
	})
	if err := os.WriteFile(tokenFile, []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := collectorConfig{TokenFile: tokenFile, PostgresPITR: []string{profile}}
	targets, _, err := describePITRProfiles(t.Context(), cfg)
	if err != nil || len(targets) != 1 {
		t.Fatalf("recovery target: %v", err)
	}
	var work pitrPreflightInput
	for key, target := range targets {
		work = pitrPreflightInput{ID: id, Profile: key, Generation: target.Generation}
	}
	cfg.MySQLPITR = []string{filepath.Join(root, "missing-mysql.json")}
	calls := 0
	connector := agent{config: cfg, target: &url.URL{Scheme: "https", Host: "fixture.local", Path: "/site"}}
	connector.transport = leaseTestTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != route || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("heartbeat did not use its leased preflight endpoint and connector identity")
		}
		var body preflightRenewal[pitrTargets]
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Lease != lease || !work.matches(body.Targets) {
			t.Errorf("heartbeat did not retain the expected catalog generation: %v", err)
		}
		status := http.StatusOK
		if calls > 1 {
			status = http.StatusConflict
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{"data":{}}`))}, nil
	})
	ticks := make(chan time.Time, 3)
	for range cap(ticks) {
		ticks <- now
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result := renewPreflightUntilDone(ctx, ticks, func(ctx context.Context) (error, error) {
		return connector.refreshPITRPreflight(ctx, work, lease)
	})
	var status *projecthttp.StatusError
	if !errors.As(result.leaseErr, &status) || status.Status != http.StatusConflict || calls != 2 || result.catalogErr == nil {
		t.Fatalf("heartbeat handling of catalog and lease failures: calls=%d, result=%+v", calls, result)
	}
}
