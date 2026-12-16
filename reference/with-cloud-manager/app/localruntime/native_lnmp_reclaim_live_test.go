package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func verifyNativeReclaim(t *testing.T, site delivery.NativeLNMPProfile, point delivery.SiteRecoveryReceipt, repository string,
	approved Operation, hold *time.Time, prepare func() (Operation, error), apply func(Operation),
) Operation {
	t.Helper()
	ctx := t.Context()
	directory := filepath.Dir(site.MySQLData)
	tick := func(want string, wantError bool) {
		t.Helper()
		var reports []delivery.NativeLNMPReclaimResult
		var err error
		if cli := os.Getenv("CMP_TEST_NATIVE_LNMP_RECOVERY_CLI"); cli != "" {
			cmd := exec.CommandContext(ctx, cli, "native-lnmp-reclaim-tick", "-repository", repository)
			cmd.Stderr = os.Stderr
			var raw []byte
			raw, err = cmd.Output()
			if parseErr := json.Unmarshal(raw, &reports); parseErr != nil {
				t.Fatalf("read reclamation receipt: %v", errors.Join(err, parseErr))
			}
		} else {
			reports, err = delivery.RunNativeLNMPReclaimTick(ctx, repository)
		}
		if len(reports) != 1 || reports[0].State != want || reports[0].ApprovalSHA != approved.Plan.SHA256 ||
			(err != nil) != wantError {
			t.Fatalf("reclamation state = %+v, error = %v, want %s, error=%t", reports, err, want, wantError)
		}
		observed, err := delivery.ObserveNativeLNMPReclaim(ctx, repository, point.Point.ID, approved.Plan.SHA256)
		if err != nil || !observed.Valid() || observed.NativeLNMPReclaimResult != reports[0] ||
			observed.RecoverySHA != point.SHA256 || observed.NotBefore.Before(*hold) {
			t.Fatalf("read-only reclamation observation: %+v, %v", observed, err)
		}
	}
	wait := func() {
		t.Helper()
		timer := time.NewTimer(time.Until(*hold) + 100*time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	tick("scheduled", false)
	changed := filepath.Join(site.Content, "after-retirement.txt")
	if err := os.WriteFile(changed, []byte("post-retirement change"), 0600); err != nil {
		t.Fatal(err)
	}
	wait()
	tick("scheduled", true)
	if _, err := delivery.RetireSiteRecoveryPoint(ctx, repository, point.Point.ID, point.SHA256); !errors.Is(err, delivery.ErrRecoveryPointHeld) {
		t.Fatalf("a queued reclamation must retain its recovery point: %v", err)
	}
	if _, err := delivery.CancelNativeLNMPReclaim(ctx, repository, point.Point.ID, approved.Plan.ArtifactSHA256); err == nil {
		t.Fatal("accepted an incorrect cancellation fingerprint")
	}
	manifest, err := delivery.ParseGatewayRetirementManifest(approved.Plan.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	cancel := Operation{OperationInput: OperationInput{ID: "cancel-reclaim", Plan: OperationPlan{
		Kind: nativeReclaimCancelKind, Action: "cancel-reclaim", Target: manifest.Application,
		Resource: "retirement-fixture", Source: point.Point.ID, ArtifactSHA256: approved.Plan.SHA256,
		Generation: point.SHA256, BaselineSHA256: manifest.ReclaimTreeSHA,
	}}}
	cancel.Plan.SHA256 = cancel.Plan.nativeReclaimCancelFingerprint()
	cancelConfig := collectorConfig{NativeLNMPReclaimRepositories: []string{repository}}
	denied := errors.New("fixture lost cancellation authorization")
	state, dispatched, proof, err := nativeReclaimCancelOperation(ctx, cancelConfig, cancel, true, func(context.Context) error { return denied })
	if state != "" || dispatched || proof != nil || !errors.Is(err, denied) {
		t.Fatalf("cancel without authorization: %q %t %+v %v", state, dispatched, proof, err)
	}
	tick("scheduled", true)
	state, dispatched, proof, err = nativeReclaimCancelOperation(ctx, cancelConfig, cancel, true, func(context.Context) error { return nil })
	if err != nil || !dispatched || state != nativeReclaimCancelled || proof == nil || proof.ApprovalSHA != approved.Plan.SHA256 {
		t.Fatalf("cancel scheduled reclaim: %q %t %+v %v", state, dispatched, proof, err)
	}
	authorizedAt := time.Now()
	cancel.WriteAuthorizedAt = &authorizedAt
	state, dispatched, observedCancel, err := nativeReclaimCancelOperation(ctx, cancelConfig, cancel, false, nil)
	if err != nil || dispatched || state != nativeReclaimCancelled || observedCancel == nil || *observedCancel != *proof {
		t.Fatalf("observe cancellation after lost receipt: %q %t %+v %v", state, dispatched, observedCancel, err)
	}
	tick("cancelled", false)
	if err := os.Remove(changed); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(filepath.Dir(directory), "reclaim-foreign")
	mount := filepath.Join(site.Content, "foreign")
	for _, dir := range []string{foreign, mount} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	sentinel := filepath.Join(foreign, "preserve")
	if err := os.WriteFile(sentinel, []byte("outside site"), 0600); err != nil {
		t.Fatal(err)
	}
	*hold = time.Now().UTC().Truncate(time.Second).Add(5 * time.Second)
	next, err := prepare()
	if err != nil {
		t.Fatal(err)
	}
	apply(next)
	previous, err := delivery.ObserveNativeLNMPReclaim(ctx, repository, point.Point.ID, approved.Plan.SHA256)
	if err != nil || previous.State != "cancelled" || previous.ApprovalSHA != approved.Plan.SHA256 {
		t.Fatalf("rearming replaced the previous cancellation evidence: %+v %v", previous, err)
	}
	approved = next
	wait()
	restore := tamperNativeRecoveryPayload(t, filepath.Join(repository, point.Point.NativeLNMP.Configuration.Manifest.ID, "payload"))
	tick("scheduled", true)
	restore()
	if body, err := exec.CommandContext(ctx, "mount", "--bind", foreign, mount).CombinedOutput(); err != nil {
		t.Fatalf("mount isolated fixture: %v %s", err, body)
	}
	unmount := func() (err error) {
		body, err := exec.CommandContext(ctx, "umount", mount).CombinedOutput()
		if err != nil {
			t.Logf("unmount fixture: %s", body)
		}
		return err
	}
	func() {
		defer func() {
			if err := unmount(); err != nil {
				t.Error(err)
			}
		}()
		tick("scheduled", true)
	}()
	detached := filepath.Join(filepath.Dir(directory), ".plumego-lnmp-reclaim-"+approved.Plan.SHA256)
	if err := os.Rename(directory, detached); err != nil {
		t.Fatal(err)
	}
	manifest, err = delivery.ParseGatewayRetirementManifest(approved.Plan.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	cancel.Plan.ArtifactSHA256, cancel.Plan.BaselineSHA256 = approved.Plan.SHA256, manifest.ReclaimTreeSHA
	cancel.Plan.SHA256 = cancel.Plan.nativeReclaimCancelFingerprint()
	state, dispatched, proof, err = nativeReclaimCancelOperation(ctx, cancelConfig, cancel, true, func(context.Context) error {
		t.Error("dispatched cancellation after the timer detached the directory")
		return nil
	})
	if err != nil || dispatched || state != nativeReclaimCancelTooLate || proof != nil {
		t.Fatalf("accepted cancellation after directory detach: %q %t %+v %v", state, dispatched, proof, err)
	}
	tick("reclaimed", false)
	tick("reclaimed", false)
	verifyNativeReclaimPublication(t, repository, point.Point.ID, approved.Plan.SHA256)
	for _, path := range []string{directory, detached} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("site directory was not reclaimed: %v", err)
		}
	}
	for _, suffix := range []string{"nginx", "php", "mysql"} {
		unit := "plumego-lnmp-" + site.Name + "-" + suffix + ".service"
		if state := nativeRetirementSystemctl(t, "show", "--property=LoadState", "--value", unit); state != "not-found" {
			t.Fatalf("reclaimed unit %s is still %s", unit, state)
		}
	}
	if body, err := os.ReadFile(sentinel); err != nil || string(body) != "outside site" {
		t.Fatalf("unrelated filesystem data was affected: %v", err)
	}
	if _, err := delivery.VerifySiteRecoveryPoint(ctx, repository, point.Point.ID, point.SHA256); err != nil {
		t.Fatalf("reclaimed site lost its recovery point: %v", err)
	}
	recovered := filepath.Join(filepath.Dir(repository), "after-reclaim-recovery")
	if _, err := delivery.StageNativeLNMPRecoveryPoint(ctx, repository, point.Point.ID, point.SHA256, recovered); err != nil {
		t.Fatalf("stage recovery point after reclaiming the source: %v", err)
	}
	if body, err := os.ReadFile(filepath.Join(recovered, "website", "index.html")); err != nil || string(body) != "v3" {
		t.Fatalf("restore website from reclaimed source: %q %v", body, err)
	}
	return approved
}

func verifyNativeReclaimPublication(t *testing.T, repository, point, approval string) {
	t.Helper()
	const operation = "retirement-fixture"
	const token = "fixture-reclaim-token"
	reports := make(chan nativeReclaimBatch, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/site/native-lnmp-reclaims" || r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unexpected request", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			page := nativeReclaimWorkPage{Items: []nativeReclaimWork{{Operation: operation, Point: point, Approval: approval}}}
			if err := json.NewEncoder(w).Encode(map[string]any{"data": page}); err != nil {
				t.Error(err)
			}
		case http.MethodPut:
			var batch nativeReclaimBatch
			if err := json.NewDecoder(r.Body).Decode(&batch); err != nil {
				t.Error(err)
				http.Error(w, "invalid report", http.StatusBadRequest)
				return
			}
			reports <- batch
			if err := json.NewEncoder(w).Encode(map[string]any{"data": struct{}{}}); err != nil {
				t.Error(err)
			}
		default:
			http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	target, err := url.Parse(server.URL + "/site")
	if err != nil {
		t.Fatal(err)
	}
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	a := agent{target: target, transport: server.Client().Transport,
		config: collectorConfig{TokenFile: tokenFile, NativeLNMPReclaimRepositories: []string{repository}}}
	var after string
	if err := a.pollNativeLNMPReclaims(t.Context(), &after); err != nil {
		t.Fatalf("publish reclaim observation from the connector: %v", err)
	}
	select {
	case batch := <-reports:
		if len(batch.Items) != 1 || batch.Items[0].Operation != operation || batch.Items[0].ApprovalSHA != approval ||
			batch.Items[0].State != "reclaimed" || !batch.Items[0].Valid() {
			t.Fatalf("connector sent an unrelated reclaim observation: %+v", batch)
		}
	default:
		t.Fatal("connector did not publish the persisted reclaim outcome")
	}
}
