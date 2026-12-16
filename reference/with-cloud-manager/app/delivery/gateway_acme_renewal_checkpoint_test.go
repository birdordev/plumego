package delivery

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestACMERenewalCheckpointRejectsReplacingUnsettledRecord(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	const domain = "renewal.example.test"
	const scope = "test-ingress"
	enrollment := strings.Repeat("a", 64)
	certificate := func(version, marker string, expires time.Time) ingressCertificate {
		return ingressCertificate{Directory: filepath.Join(dir, version), ACME: enrollment,
			Bundle: GatewayCertificateBundle{Domain: domain, Version: version, LeafSHA: strings.Repeat(marker, 64),
				ChainSHA: strings.Repeat("c", 64), ExpiresAt: expires}}
	}
	now := time.Now().UTC().Truncate(time.Second)
	prior := certificate("v1", "b", now.Add(time.Hour))
	candidate := certificate("v2", "d", now.Add(2*time.Hour))
	a := gatewayACME{site: gatewaySite{domain: domain}}
	if err := a.stageRenewal(root, scope, candidate, prior, "etag"); !errors.Is(err, errTLSIngress) {
		t.Fatalf("accepted a checkpoint without an expiry extension: %v", err)
	}
	if err := a.stageRenewal(root, scope, prior, candidate, "etag"); err != nil {
		t.Fatal(err)
	}
	foreign := certificate("v3", "e", now.Add(3*time.Hour))
	if err := a.stageRenewal(root, scope, prior, foreign, "etag"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("replaced an unsettled checkpoint: %v", err)
	}
	stored, err := readSiteDestination(root, a.renewalCheckpointName())
	if err != nil {
		t.Fatal(err)
	}
	var checkpoint acmeRenewalCheckpoint
	if err := json.Unmarshal(stored, &checkpoint); err != nil || checkpoint.Previous != prior || checkpoint.Candidate != candidate {
		t.Fatalf("original checkpoint was modified: %v", err)
	}
	if err := a.finishRenewal(root); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Lstat(a.renewalCheckpointName()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("settled checkpoint was not removed: %v", err)
	}
}
