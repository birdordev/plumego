package commands

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"with-cloud-manager/internal/kvm"
)

func TestSharedStorageHeartbeatExpiryProof(t *testing.T) {
	start := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	host := sharedStorageReleaseHost{Host: "host-a", UUID: "4b97ab16-6a68-4d81-a860-1bcab1fd184b",
		LocalPool: "local-nfs", Mount: "/mnt/nfs", Generation: 2}
	policy := sharedStorageReleasePolicy{Site: "site-a", From: start, Until: start.Add(5 * time.Minute),
		Pool: kvm.SharedStorageSpec{ID: "shared"}}
	trace := sharedStorageTrialTrace{FailedAt: start.Add(30 * time.Second), ReconnectedAt: start.Add(2 * time.Minute)}
	beforeAt := start.Add(5 * time.Second)
	baseline := kvm.Host{
		HostSpec: kvm.HostSpec{ID: host.Host, UUID: host.UUID, StoragePool: host.LocalPool, SharedStoragePool: policy.Pool.ID, Agent: "agent-a"},
		Site:     policy.Site, Generation: host.Generation, Revision: 2, Sequence: 5, ReportedAt: &beforeAt,
		Capacity: kvm.Capacity{VCPU: 4, MemoryMiB: 4096, DiskMiB: 4096},
	}
	for _, scenario := range []struct {
		name       string
		offset     time.Duration
		generation int64
		reusePath  bool
		advanced   bool
		pass       bool
	}{
		{name: "exact expiry", offset: kvm.ReportFreshness, generation: 2, pass: true},
		{name: "still inside the freshness window", offset: kvm.ReportFreshness - time.Microsecond, generation: 2},
		{name: "new host generation", offset: kvm.ReportFreshness, generation: 3},
		{name: "reuses original snapshot file", offset: kvm.ReportFreshness, generation: 2, reusePath: true},
		{name: "heartbeat advanced during claimed outage", offset: kvm.ReportFreshness, generation: 2, advanced: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := root.Close(); err != nil {
					t.Error(err)
				}
			}()
			save := func(name string, record kvm.Host) releaseArtifact {
				t.Helper()
				data, err := json.Marshal(record)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
					t.Fatal(err)
				}
				return releaseArtifact{Path: name, SHA256: releaseSHA256(data)}
			}
			baselineFile := save("baseline.json", baseline)
			down := baseline
			if scenario.advanced {
				down.Sequence++
			}
			downFile := save("outage.json", down)
			if scenario.reusePath {
				downFile = baselineFile
			}
			reportAt := trace.ReconnectedAt.Add(time.Second)
			recovered := baseline
			recovered.Sequence, recovered.Generation, recovered.ReportedAt = 6, scenario.generation, &reportAt
			trial := sharedStorageHostTrial{
				Before:      sharedStorageObservedFile{At: beforeAt, File: baselineFile},
				Unavailable: sharedStorageObservedFile{At: beforeAt.Add(scenario.offset), File: downFile},
				Withdrawal:  "heartbeat_expired",
				Recovered:   sharedStorageObservedFile{At: reportAt.Add(time.Second), File: save("recovered.json", recovered)},
				PlacementAt: reportAt.Add(2 * time.Second),
			}
			proof := sharedStorageProofs{archive: releaseArchive{root: root, digests: map[string]string{}}}
			_, _, ok := verifySharedStorageCapacityTrail(policy, host, trace, trial, &proof)
			if ok != scenario.pass {
				t.Fatalf("unexpected expiry proof result: %t", ok)
			}
		})
	}
}
