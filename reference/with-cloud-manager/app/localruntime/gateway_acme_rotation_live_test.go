package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func rotateLiveIngressACMEAccount(t *testing.T, root, previousPath string, issuer delivery.GatewayACMEProfile,
	previous *delivery.GatewayACMEEvidence, previousRevision string,
) *delivery.GatewayACMEEvidence {
	t.Helper()
	ctx := t.Context()
	accounts := liveACMEAccountURIs(t, issuer.Ingress.StateDir)
	if len(accounts) != 1 {
		t.Fatalf("initial issuance registered %d accounts", len(accounts))
	}
	path := filepath.Join(root, "successor.json")
	previousVersion := issuer.Version
	issuer.Version, issuer.RotateFrom = "v2", previousPath
	retirementFixtureJSON(t, path, issuer)
	target, err := delivery.DescribeGatewayACMETarget(path)
	if err != nil || !target.Valid() || target.PreviousAccountVersion != previousVersion {
		t.Fatalf("invalid rotation target: %v", err)
	}
	work := acmeCertificatePreflightInput{Profile: target.ConsoleKey(), Generation: target.Generation}
	plan, err := prepareCertificateACMEPreflight(ctx, work, path)
	if err != nil || !work.matchesCatalogPlan(acmeCertificateTargets{work.Profile: target}, *plan) ||
		strings.Contains(plan.Manifest, previousPath) {
		t.Fatalf("invalid rotation plan: %v", err)
	}
	cfg := collectorConfig{CertificateAutomation: []string{previousPath, path}}
	op := Operation{OperationInput: OperationInput{Plan: *plan}}
	status, wrote, _, err := siteCertificateACMEOperation(ctx, cfg, op, true, func(context.Context) error {
		return errors.New("rotation authorization denied")
	})
	if status != "" || wrote || err == nil || ingressFixtureCaddyRevision(t, issuer.Ingress.IssuerSocket) != previousRevision {
		t.Fatalf("rejected rotation returned (%s, %t, %v)", status, wrote, err)
	}
	interruptLiveACMEAccountRotation(t, cfg, op, issuer.Ingress.StateDir)
	if ingressFixtureCaddyRevision(t, issuer.Ingress.IssuerSocket) != previousRevision {
		t.Fatal("interrupted rotation did not restore the previous issuer policy")
	}
	status, wrote, evidence, err := siteCertificateACMEOperation(ctx, cfg, op, true, func(context.Context) error { return nil })
	if status != "acme_managed" || !wrote || err != nil || evidence == nil || evidence.LeafSHA == previous.LeafSHA {
		t.Fatalf("account rotation returned (%s, %t, %+v, %v)", status, wrote, evidence, err)
	}
	after := liveACMEAccountURIs(t, issuer.Ingress.StateDir)
	if len(after) != 2 {
		t.Fatalf("rotation left %d distinct CA registrations", len(after))
	}
	for uri := range accounts {
		if _, retained := after[uri]; !retained {
			t.Fatal("rotation removed the previous CA registration")
		}
	}
	if changed, err := delivery.ReconcileGatewayACMEIngress(ctx, previousPath); changed || err != nil {
		t.Fatalf("previous account reconciled the active slot: %t %v", changed, err)
	}
	status, wrote, readback, err := siteCertificateACMEOperation(ctx, cfg, op, false, nil)
	if status != "acme_managed" || wrote || err != nil || readback == nil || *readback != *evidence {
		t.Fatalf("rotation readback returned (%s, %t, %+v, %v)", status, wrote, readback, err)
	}
	return evidence
}

func interruptLiveACMEAccountRotation(t *testing.T, cfg collectorConfig, op Operation, storage string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	type outcome struct {
		status string
		wrote  bool
		err    error
	}
	complete := make(chan outcome, 1)
	go func() {
		status, wrote, _, err := siteCertificateACMEOperation(ctx, cfg, op, true, func(context.Context) error { return nil })
		complete <- outcome{status, wrote, err}
	}()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case result := <-complete:
			t.Fatalf("rotation finished before test interruption: %+v", result)
		case <-ctx.Done():
			<-complete
			t.Fatal("the successor CA registration did not appear")
		case <-ticker.C:
			if len(liveACMEAccountURIs(t, storage)) == 2 {
				cancel()
				result := <-complete
				if result.status != "rolled_back" || !result.wrote || !errors.Is(result.err, context.Canceled) {
					t.Fatalf("interrupted rotation returned %+v", result)
				}
				return
			}
		}
	}
}

func liveACMEAccountURIs(t *testing.T, root string) map[string]struct{} {
	t.Helper()
	accounts := make(map[string]struct{})
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || filepath.Ext(path) != ".json" || !strings.Contains(path, "/users/") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var registration struct {
			Location string `json:"location"`
		}
		if err := json.Unmarshal(raw, &registration); err != nil {
			return err
		}
		if registration.Location == "" {
			return errors.New("ACME registration is missing its CA account URL")
		}
		accounts[registration.Location] = struct{}{}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return accounts
}
