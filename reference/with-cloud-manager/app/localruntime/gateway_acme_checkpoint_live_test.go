package localruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
)

func TestLiveACMEIngressRenewalWorker(t *testing.T) {
	path := os.Getenv("CMP_TEST_ACME_CHECKPOINT_WORKER")
	if path == "" {
		t.Skip("subprocess of the interrupted renewal test")
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		changed, err := delivery.ReconcileGatewayACMEIngress(t.Context(), path)
		if changed || err != nil {
			t.Fatalf("worker returned before interruption: changed=%t error=%v", changed, err)
		}
		select {
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		case <-ticker.C:
		}
	}
}

func testInterruptedIngressRenewal(t *testing.T, g *delivery.Gateway, path, stateDir, domain, sibling string,
	issued *delivery.GatewayACMEEvidence, siblingLeaf string, replaceSibling func(), failIngress *atomic.Bool,
) {
	t.Helper()
	failIngress.Store(true)
	leaf := killIngressRenewalAfterPublication(t, path, stateDir, domain, issued.LeafSHA)
	checkLeaf := func(want, wantSibling string, wantStatus int) bool {
		check, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		sites, err := g.CheckTLS(check, 0)
		if (err != nil) != (wantStatus == http.StatusServiceUnavailable) {
			return false
		}
		var targetMatches, siblingMatches bool
		for _, site := range sites {
			if site.Domain == domain && site.CertificateSHA256 == want && site.HTTPStatus == wantStatus {
				targetMatches = true
			}
			if site.Domain == sibling && (wantSibling == "" || site.CertificateSHA256 == wantSibling) && site.HTTPStatus == http.StatusNoContent {
				siblingMatches = true
			}
		}
		return targetMatches && siblingMatches
	}
	waitLiveIngressFixture(t, "candidate visible after the worker exits", 5*time.Second, func() bool {
		return checkLeaf(leaf, "", http.StatusServiceUnavailable)
	})
	replaceSibling()
	changed, err := delivery.ReconcileGatewayACMEIngress(t.Context(), path)
	var phase *delivery.OperationPhaseError
	if changed || !errors.As(err, &phase) || phase.Phase != "certificate_activation" {
		t.Fatalf("restart did not report rejected activation: changed=%t error=%v", changed, err)
	}
	if !checkLeaf(issued.LeafSHA, siblingLeaf, http.StatusServiceUnavailable) {
		t.Fatal("rollback did not restore the prior leaf while preserving the newer sibling binding")
	}
	checkpoints, err := filepath.Glob(filepath.Join(stateDir, ".ingress-acme-renewal-*"))
	if err != nil || len(checkpoints) != 0 {
		t.Fatalf("settled renewal left a checkpoint: %v %v", checkpoints, err)
	}
	next := killIngressRenewalAfterPublication(t, path, stateDir, domain, issued.LeafSHA)
	failIngress.Store(false)
	changed, err = delivery.ReconcileGatewayACMEIngress(t.Context(), path)
	if err != nil || !changed || !checkLeaf(next, siblingLeaf, http.StatusNoContent) {
		t.Fatalf("healthy restart did not confirm its published candidate: changed=%t error=%v", changed, err)
	}
	checkpoints, err = filepath.Glob(filepath.Join(stateDir, ".ingress-acme-renewal-*"))
	if err != nil || len(checkpoints) != 0 {
		t.Fatalf("confirmed renewal left a checkpoint: %v %v", checkpoints, err)
	}
}

func killIngressRenewalAfterPublication(t *testing.T, path, stateDir, domain, prior string) string {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, executable, "-test.run", "^TestLiveACMEIngressRenewalWorker$")
	child.Env = append(os.Environ(), "CMP_TEST_ACME_CHECKPOINT_WORKER="+path)
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- child.Wait() }()
	defer func() {
		cancel()
		if done != nil {
			if err := <-done; err != nil {
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Error(err)
				}
			}
		}
	}()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case err := <-done:
			done = nil
			t.Fatalf("renewal worker exited before publication: %v", err)
		case <-ctx.Done():
			t.Fatal("renewal certificate was not published in time")
		case <-ticker.C:
			raw, err := os.ReadFile(filepath.Join(stateDir, "ingress-certificates.json"))
			if err != nil {
				t.Fatal(err)
			}
			var current struct {
				Sites map[string]struct {
					Bundle delivery.GatewayCertificateBundle
				} `json:"sites"`
			}
			if err := json.Unmarshal(raw, &current); err != nil {
				t.Fatal(err)
			}
			leaf := current.Sites[domain].Bundle.LeafSHA
			if leaf == "" || leaf == prior {
				continue
			}
			if err := child.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			err = <-done
			done = nil
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != -1 {
				t.Fatalf("expected the worker to be killed in flight: %v", err)
			}
			checkpoints, err := filepath.Glob(filepath.Join(stateDir, ".ingress-acme-renewal-*"))
			if err != nil || len(checkpoints) != 1 {
				t.Fatalf("interruption left no durable checkpoint: %v %v", checkpoints, err)
			}
			return leaf
		}
	}
}

func waitLiveIngressFixture(t *testing.T, phase string, timeout time.Duration, ready func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for !ready() {
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", phase)
		case <-ticker.C:
		}
	}
}
