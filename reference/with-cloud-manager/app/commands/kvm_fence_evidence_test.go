package commands

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/kvm"
)

func TestVerifyHostFenceEvidence(t *testing.T) {
	const hostUUID = "02aafe35-a9d6-48aa-bd41-74c7bbf523e3"
	const path = "/v1/tenants/lab/projects/compute/kvm/sites/site-a/hosts/host-one/fence"
	const token = "fixture-host-fence-viewer"
	build := strings.Repeat("a", 40)
	dir := t.TempDir()
	isolation, rejoin := []byte("out-of-band isolation"), []byte("rejoin inspection")
	writeReleaseFixture(t, dir, "isolation.log", isolation)
	writeReleaseFixture(t, dir, "rejoin.log", rejoin)
	writeReleaseFixture(t, dir, "modified.log", []byte("modified"))
	event := func(revision, generation int64, action, actor, evidence, replacement string) kvm.HostFenceEvent {
		return kvm.HostFenceEvent{Revision: revision, Generation: generation, Action: action, Actor: actor,
			EvidenceSHA256: evidence, ReplacementAgent: replacement, OccurredAt: time.Unix(100+revision, 0).UTC()}
	}
	host := kvm.Host{HostSpec: kvm.HostSpec{ID: "host-one", UUID: hostUUID}, Site: "site-a", Generation: 4, Revision: 10}
	head := kvm.HostFenceHistory{Host: host, SnapshotRevision: 10, Next: "older",
		Events: []kvm.HostFenceEvent{
			event(10, 4, "request", "operator", "", ""),
			event(8, 3, "approve-rejoin", "reviewer", "", ""),
			event(7, 2, "request-rejoin", "operator", releaseSHA256(rejoin), "replacement"),
		}}
	tail := kvm.HostFenceHistory{Host: host, SnapshotRevision: 10,
		Events: []kvm.HostFenceEvent{
			event(3, 2, "confirm", "reviewer", releaseSHA256(isolation), ""),
			event(2, 2, "request", "operator", "", ""),
		}}
	for _, test := range []struct {
		name, isolationFile, wantError string
		change                         func(*kvm.HostFenceHistory, *kvm.HostFenceHistory, *string)
		status                         int
	}{
		{name: "verified"},
		{name: "different host", wantError: "mismatched host", change: func(p, _ *kvm.HostFenceHistory, _ *string) {
			p.Host.UUID = "02aafe35-a9d6-48aa-bd41-74c7bbf523e4"
		}},
		{name: "wrong site", wantError: "mismatched host", change: func(p, _ *kvm.HostFenceHistory, _ *string) {
			p.Host.Site = "site-b"
		}},
		{name: "unauthorized", status: http.StatusForbidden, wantError: "HTTP 403"},
		{name: "mixed build", wantError: "API build revision was not verified", change: func(_, _ *kvm.HostFenceHistory, b *string) {
			*b = strings.Repeat("b", 40)
		}},
		{name: "mixed snapshot", wantError: "snapshot changed", change: func(_, p *kvm.HostFenceHistory, _ *string) {
			p.SnapshotRevision--
		}},
		{name: "repeated event", wantError: "invalid event", change: func(first, second *kvm.HostFenceHistory, _ *string) {
			second.Events[0] = first.Events[2]
		}},
		{name: "missing request", wantError: "approved lifecycle", change: func(_, p *kvm.HostFenceHistory, _ *string) {
			p.Events = p.Events[:1]
		}},
		{name: "self approval", wantError: "approved lifecycle", change: func(p, _ *kvm.HostFenceHistory, _ *string) {
			p.Events[1].Actor = p.Events[2].Actor
		}},
		{name: "rejoin rejected", wantError: "approved lifecycle", change: func(p, _ *kvm.HostFenceHistory, _ *string) {
			p.Events[1].Action = "reject-rejoin"
		}},
		{name: "different cycle", wantError: "approved lifecycle", change: func(p, _ *kvm.HostFenceHistory, _ *string) {
			p.Events[1].Generation++
			p.Events[2].Generation++
		}},
		{name: "reused proof", wantError: "repeated host fence evidence", change: func(first, second *kvm.HostFenceHistory, _ *string) {
			first.Events[2].EvidenceSHA256 = second.Events[0].EvidenceSHA256
		}},
		{name: "tampered file", isolationFile: "modified.log", wantError: "isolation file"},
		{name: "path traversal", isolationFile: "../isolation.log", wantError: "invalid or repeated"},
	} {
		t.Run(test.name, func(t *testing.T) {
			first, second := head, tail
			first.Events = append([]kvm.HostFenceEvent(nil), head.Events...)
			second.Events = append([]kvm.HostFenceEvent(nil), tail.Events...)
			secondBuild := build
			if test.change != nil {
				test.change(&first, &second, &secondBuild)
			}
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != "GET" || req.URL.Path != path || req.Header.Get("Authorization") != "Bearer "+token ||
					req.URL.Query().Get("limit") != "100" {
					t.Error("unexpected fence history request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if test.status != 0 {
					http.Error(w, "private response", test.status)
					return
				}
				page, commit := first, build
				switch req.URL.Query().Get("after") {
				case "older":
					page, commit = second, secondBuild
				case "":
				default:
					t.Error("unexpected continuation")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set(models.BuildRevisionHeader, commit)
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(map[string]any{"data": page}); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			file := test.isolationFile
			if file == "" {
				file = "isolation.log"
			}
			var output bytes.Buffer
			args := []string{"verify-host-fence-evidence", "lab", "compute", "site-a", "host-one",
				"--host-uuid", hostUUID, "--fence-revision", "3", "--rejoin-revision", "8",
				"--artifacts", dir, "--isolation", file, "--rejoin", "rejoin.log", "--api-revision", build}
			err := RunOperationsClient(t.Context(), args, server.URL, token, nil, &output, server.Client().Transport)
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) || strings.Contains(err.Error(), "private response") || output.Len() != 0 {
					t.Fatalf("unexpected verification result: %s %v", output.String(), err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var report fenceEvidenceReport
			if err := json.Unmarshal(output.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			if report.Version != 1 || report.Tenant != "lab" || report.Project != "compute" || report.Site != host.Site ||
				report.HostUUID != hostUUID || report.APIRevision != build || report.SnapshotRevision != 10 ||
				report.Request != tail.Events[1] || report.Confirmation != tail.Events[0] ||
				report.RejoinRequest != head.Events[2] || report.RejoinApproval != head.Events[1] ||
				report.Isolation != (releaseArtifact{Path: file, SHA256: releaseSHA256(isolation)}) ||
				report.Rejoin != (releaseArtifact{Path: "rejoin.log", SHA256: releaseSHA256(rejoin)}) {
				t.Fatalf("unexpected verification report: %+v", report)
			}
		})
	}
}
