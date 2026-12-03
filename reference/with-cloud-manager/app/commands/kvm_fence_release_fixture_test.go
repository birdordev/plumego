package commands

import (
	"crypto/ed25519"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/kvm"
)

type hostFenceReleaseFixture struct {
	policy    hostFenceReleasePolicy
	isolation hostFenceIsolationEvidence
	rejoin    hostFenceRejoinEvidence
	agents    hostFenceAgentTransition
	events    [2]kvm.HostFenceHistory
	host      kvm.Host
	pageBuild string
}

func newHostFenceReleaseFixture() hostFenceReleaseFixture {
	base := time.Now().UTC().Truncate(time.Second).Add(-15 * time.Minute)
	build := strings.Repeat("a", 40)
	target := hostFenceTarget{Site: "site-a", Host: "host-one", HostUUID: "02aafe35-a9d6-48aa-bd41-74c7bbf523e3"}
	const wrong = "02aafe35-a9d6-48aa-bd41-74c7bbf523e4"
	const bmc = "c750f673-e41b-4dc6-8463-a3eb257322b4"
	host := kvm.Host{HostSpec: kvm.HostSpec{ID: target.Host, UUID: target.HostUUID, Agent: "new-agent", Networks: []string{"tenant-net"}},
		Site: target.Site, Revision: 6, Generation: 3, Sequence: 2, ReportedAt: new(base.Add(95 * time.Second)),
		Capacity: kvm.Capacity{VCPU: 8, MemoryMiB: 4096, DiskMiB: 20480}}
	return hostFenceReleaseFixture{
		policy: hostFenceReleasePolicy{Version: 1, Tenant: "lab", Project: "compute", hostFenceTarget: target, APIRevision: build,
			BMCSystemUUID: bmc, From: base, Until: base.Add(3 * time.Minute), FenceGeneration: 2, OldAgent: "old-agent",
			ReplacementAgent: "new-agent", Networks: []string{"tenant-net"}},
		isolation: hostFenceIsolationEvidence{Version: 1, hostFenceTarget: target, BMCSystemUUID: bmc, Generation: 2,
			PoweredOff: new(true), OffAt: base.Add(15 * time.Second),
			Networks: []hostFenceNetworkObservation{{Network: "tenant-net", Blocked: new(true), ObservedAt: base.Add(25 * time.Second)}}},
		rejoin: hostFenceRejoinEvidence{Version: 1, hostFenceTarget: target, Generation: 2, ReplacementAgent: "new-agent",
			InspectedAt: base.Add(35 * time.Second), OldGuestsCleared: new(true)},
		agents: hostFenceAgentTransition{Version: 1, hostFenceTarget: target,
			Old: hostAgentProbe{Agent: "old-agent", RequestUUID: target.HostUUID, Generation: 3, Status: http.StatusForbidden,
				ObservedAt: base.Add(82 * time.Second)},
			WrongHost: hostAgentProbe{Agent: "new-agent", RequestUUID: wrong, Generation: 3, Status: http.StatusForbidden,
				ObservedAt: base.Add(83 * time.Second)},
			New: acceptedHostAgentReport{hostAgentProbe: hostAgentProbe{Agent: "new-agent", RequestUUID: target.HostUUID, Generation: 3,
				Status: http.StatusOK, ObservedAt: base.Add(86 * time.Second)},
				HostRevision: 6, Sequence: 1, ReportedAt: base.Add(85 * time.Second)}},
		host:      host,
		pageBuild: build,
		events: [2]kvm.HostFenceHistory{
			{Host: host, SnapshotRevision: 6, Next: "previous", Events: []kvm.HostFenceEvent{
				{Revision: 5, Generation: 3, Action: "approve-rejoin", Actor: "reviewer", OccurredAt: base.Add(80 * time.Second)},
				{Revision: 4, Generation: 2, Action: "request-rejoin", Actor: "operator", OccurredAt: base.Add(50 * time.Second), ReplacementAgent: "new-agent"},
			}},
			{Host: host, SnapshotRevision: 6, Events: []kvm.HostFenceEvent{
				{Revision: 3, Generation: 2, Action: "confirm", Actor: "reviewer", OccurredAt: base.Add(30 * time.Second)},
				{Revision: 2, Generation: 2, Action: "request", Actor: "operator", OccurredAt: base.Add(5 * time.Second)},
			}},
		},
	}
}

func (f *hostFenceReleaseFixture) writeProofs(t *testing.T, dir string) {
	t.Helper()
	f.isolation.PowerRaw = writeReclaimFixtureFile(t, dir, "power.log", []byte("private BMC power reading"))
	f.isolation.Networks[0].Raw = writeReclaimFixtureFile(t, dir, "network.log", []byte("private host network isolation"))
	f.rejoin.Raw = writeReclaimFixtureFile(t, dir, "inspection.log", []byte("private libvirt inspection"))
	f.agents.Old.Raw = writeReclaimFixtureFile(t, dir, "old.log", []byte("private old agent response"))
	f.agents.WrongHost.Raw = writeReclaimFixtureFile(t, dir, "wrong-host.log", []byte("private wrong target response"))
	f.agents.New.Raw = writeReclaimFixtureFile(t, dir, "new.log", []byte("private replacement agent response"))
}

func (f *hostFenceReleaseFixture) signArchive(t *testing.T, dir string) ([]byte, []byte, signedHostFenceFiles) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	f.policy.ReviewerPublicKey = hex.EncodeToString(public)
	rawPolicy := marshalReclaimFixture(t, f.policy)
	writeReclaimFixtureFile(t, dir, "policy.json", rawPolicy)
	files := signedHostFenceFiles{Version: 1, PolicySHA256: releaseSHA256(rawPolicy), FenceRevision: 3, RejoinRevision: 5,
		Isolation: writeReclaimFixtureFile(t, dir, "isolation.json", marshalReclaimFixture(t, f.isolation)),
		Rejoin:    writeReclaimFixtureFile(t, dir, "rejoin.json", marshalReclaimFixture(t, f.rejoin)),
		Agents:    writeReclaimFixtureFile(t, dir, "agents.json", marshalReclaimFixture(t, f.agents)),
		Rollback:  writeReclaimFixtureFile(t, dir, "rollback.log", []byte("private recovery rollback record")),
	}
	if f.events[1].Events[0].EvidenceSHA256 == "" {
		f.events[1].Events[0].EvidenceSHA256 = files.Isolation.SHA256
	}
	if f.events[0].Events[1].EvidenceSHA256 == "" {
		f.events[0].Events[1].EvidenceSHA256 = files.Rejoin.SHA256
	}
	payload := marshalReclaimFixture(t, files)
	return payload, ed25519.Sign(private, payload), files
}
