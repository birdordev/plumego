package commands

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
)

func TestBuildReceiptWitnessUsesVerifiedLifecycleTarget(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		start       int
	}{
		{name: provider.TencentCVM}, {name: provider.AlibabaECS, start: 8}, {name: provider.HuaweiECS, start: 16},
		{name: "missing-progress", issue: "requires --lifecycle-progress"},
		{name: "wrong-digest", issue: "progress or policy binding"},
		{name: "incomplete-progress", issue: "every preceding lifecycle step"},
		{name: "different-create-operation", issue: "operation_mismatch"},
		{name: "different-created-instance", issue: "operation_mismatch"},
		{name: "wrong-observer-target", issue: "does not match approved instance"},
		{name: "witness-overlaps-previous-step", issue: "instance_lifecycle_order_unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newInstanceLifecycleFixture(t)
			index := tc.start + 4
			approveLifecycleWitness(t, &f, index)
			if tc.name == "different-created-instance" {
				f.ledger[tc.start].AssetID = "unrelated-instance"
			}
			if tc.name == "witness-overlaps-previous-step" {
				f.ledger[index].CreatedAt = f.ledger[index-1].UpdatedAt.Add(-time.Second)
			}
			server := f.server(t)
			_, policyPath, digest := prepareReleaseFixturePolicy(t, f, server)
			steps := fixtureLifecycleProgress(f, tc.start, 4)
			progress := lifecycleProgressInput{Version: 1, PolicySHA256: digest, Steps: steps}
			trace := fixtureLifecycleWitnessTrace(f, index, digest)
			switch tc.name {
			case "wrong-digest":
				progress.PolicySHA256 = strings.Repeat("e", 64)
			case "incomplete-progress":
				progress.Steps = steps[:3]
			case "different-create-operation":
				progress.Steps[0].Operation = f.records[tc.start+8].Operation
			case "wrong-observer-target":
				trace.AssetID = "unrelated-instance"
			}
			args := []string{"build-receipt-witness", "lab", "compute", "--policy", policyPath, "--case", trace.Case}
			if tc.name != "missing-progress" {
				path := writeReleaseFixture(t, f.root, "progress.json", marshalReleasePreflightFixture(t, progress))
				args = append(args, "--lifecycle-progress", path)
			}
			var output bytes.Buffer
			err := RunOperationsClient(t.Context(), args, server.URL+"/prefix", releaseFixtureToken,
				bytes.NewReader(marshalReleasePreflightFixture(t, trace)), &output, server.Client().Transport)
			if tc.issue != "" {
				if err == nil || !strings.Contains(err.Error(), tc.issue) || output.Len() != 0 {
					t.Fatalf("expected %q without witness output, got %v %s", tc.issue, err, output.String())
				}
				return
			}
			var witness releaseReceiptLossWitness
			if err != nil || json.Unmarshal(output.Bytes(), &witness) != nil ||
				witness.AssetID != f.ledger[tc.start].AssetID || witness.Operation != f.ledger[index].ID {
				t.Fatalf("unexpected witness: %+v %v", witness, err)
			}
		})
	}
}

func TestQueuedReceiptWitnessUsesVerifiedLifecycleTarget(t *testing.T) {
	for _, name := range []string{"queued", "other-instance", "already-dispatched"} {
		t.Run(name, func(t *testing.T) {
			f := newInstanceLifecycleFixture(t)
			approveLifecycleWitness(t, &f, 4)
			f.ledger[4].Status = "queued"
			switch name {
			case "other-instance":
				f.ledger[4].AssetID = "unrelated-instance"
			case "already-dispatched":
				f.ledger[4].Status = "applying"
			}
			server := f.server(t)
			_, _, digest := prepareReleaseFixturePolicy(t, f, server)
			base, err := url.Parse(server.URL + "/prefix")
			if err != nil {
				t.Fatal(err)
			}
			project := operationReleaseProject(base, f.policy)
			transport := &releaseRevisionTransport{next: server.Client().Transport, expected: f.policy.Revision}
			progress := lifecycleProgressInput{Version: 1, PolicySHA256: digest, Steps: fixtureLifecycleProgress(f, 0, 4)}
			path := writeReleaseFixture(t, f.root, "progress.json", marshalReleasePreflightFixture(t, progress))
			c := f.policy.Cases[4]
			target, err := resolveReceiptWitnessTarget(t.Context(), project, f.policy, c, digest, path, releaseFixtureToken, transport)
			if err != nil {
				t.Fatal(err)
			}
			if accepted := verifyQueuedReceiptWitness(t.Context(), project, f.policy, c, f.ledger[4].ID, target, releaseFixtureToken, transport); accepted != (name == "queued") {
				t.Fatalf("unexpected queue eligibility for %s: %v", name, accepted)
			}
		})
	}
}

func approveLifecycleWitness(t *testing.T, f *instanceLifecycleFixture, index int) ed25519.PrivateKey {
	t.Helper()
	public, private := fixtureReceiptLossWitnessKey(t)
	f.policy.Cases[index].ReceiptLossWitnessKey = hex.EncodeToString(public)
	return private
}

func fixtureLifecycleWitnessTrace(f instanceLifecycleFixture, index int, digest string) releaseReceiptLossTrace {
	c, op, packet := f.policy.Cases[index], f.ledger[index], f.pages[index].Events
	return releaseReceiptLossTrace{Version: 1, PolicySHA256: digest, Case: c.Name, Operation: op.ID,
		Provider: c.Provider, Account: c.Account, Region: c.Region, Action: c.Action, AssetID: op.AssetID,
		ProviderAPIVersion: c.ProviderAPIVersion, ObservedFrom: packet[0].RecordedAt.Add(-time.Second), ObservedUntil: packet[2].RecordedAt.Add(time.Second),
		Events: []releaseReceiptLossTraceEvent{
			{Kind: "write_requested", At: packet[0].RecordedAt, SHA256: releaseSHA256([]byte("request-" + op.ID))},
			{Kind: "write_accepted", At: packet[0].RecordedAt.Add(250 * time.Millisecond), SHA256: releaseSHA256([]byte("provider-receipt-" + op.ID))},
			{Kind: "reply_discarded", At: packet[0].RecordedAt.Add(500 * time.Millisecond)},
			{Kind: "read_requested", At: packet[1].RecordedAt},
			{Kind: "read_observed", At: packet[1].RecordedAt.Add(250 * time.Millisecond), PowerState: "running"},
		}}
}
