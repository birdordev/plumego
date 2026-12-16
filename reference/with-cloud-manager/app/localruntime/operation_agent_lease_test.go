package localruntime

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type leaseTestTransport func(*http.Request) (*http.Response, error)

func (fn leaseTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return fn(r)
}

func TestAgentRestoreLeaseSurvivesInitialWindowAndStopsOnDenial(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("fixture-agent-token"), 0600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		target, err := url.Parse("https://localhost/connector")
		if err != nil {
			t.Fatal(err)
		}
		until := time.Now().Add(3 * time.Minute)
		fingerprint := strings.Repeat("a", 64)
		op := Operation{OperationInput: OperationInput{ID: "restore", Plan: OperationPlan{
			Kind: "site-postgres-stream-restore", SHA256: fingerprint}}, Status: operationClaimed, ClaimUntil: &until}
		input := operationLeaseInput{SHA256: fingerprint, Lease: strings.Repeat("A", 26)}
		var calls atomic.Int32
		transport := leaseTestTransport(func(req *http.Request) (*http.Response, error) {
			count := calls.Add(1)
			var sent operationLeaseInput
			if req.URL.Path != "/connector/operations/restore/renew" || req.Method != http.MethodPost ||
				req.Header.Get("Authorization") != "Bearer fixture-agent-token" || json.NewDecoder(req.Body).Decode(&sent) != nil || sent != input {
				t.Error("renewal did not preserve the existing lease and plan")
			}
			headers := http.Header{"Content-Type": {"application/json"}}
			if count == 5 {
				return &http.Response{StatusCode: http.StatusForbidden, Header: headers, Body: http.NoBody}, nil
			}
			next := op
			extended := time.Now().Add(3 * time.Minute)
			next.ClaimUntil = &extended
			body, err := json.Marshal(struct {
				Data Operation `json:"data"`
			}{Data: next})
			if err != nil {
				return nil, err
			}
			return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
		})
		a := agent{target: target, config: collectorConfig{TokenFile: tokenFile}, transport: transport}
		work, stop := a.operationContext(t.Context(), op, true, input)
		defer stop()
		time.Sleep(181 * time.Second)
		synctest.Wait()
		if work.Err() != nil || calls.Load() != 4 {
			t.Fatalf("renewal did not outlive initial deadline: calls=%d err=%v", calls.Load(), work.Err())
		}
		time.Sleep(45 * time.Second)
		synctest.Wait()
		if work.Err() == nil || calls.Load() != 5 {
			t.Fatalf("renewal denial did not cancel the native operation: calls=%d err=%v", calls.Load(), work.Err())
		}
		if phase := operationFailurePhases(context.Cause(work)); phase != "lease_renewal" {
			t.Fatalf("renewal denial did not retain the failure phase: %q", phase)
		}
	})
}

func TestAcceptanceNativeLNMPObservationCoversBothRevisionChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var op Operation
		op.Plan.Kind = nativeLNMPReleaseKind
		ctx, cancel := (agent{}).operationContext(t.Context(), op, false, operationLeaseInput{})
		defer cancel()
		// 候选版本就绪检查和中断现场核对分别最多耗时 12 秒。
		time.Sleep(24 * time.Second)
		if ctx.Err() != nil {
			t.Fatal("read-only verification expired before both probes could finish")
		}
		time.Sleep(3*time.Minute - 24*time.Second)
		if ctx.Err() == nil {
			t.Fatal("observation outlived its lease")
		}
	})
}
