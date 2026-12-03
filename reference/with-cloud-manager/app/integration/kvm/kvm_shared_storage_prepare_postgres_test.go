//go:build linux || darwin

package kvmtest

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
)

func checkSharedStorageDraftRoundtrip(t *testing.T, a *hostFenceArchive, server *httptest.Server, policy, trace map[string]any,
	private ed25519.PrivateKey, rollback string) {
	t.Helper()
	selection, originals := sharedStorageDraftSelection(t, a, trace, rollback)
	policyPath := a.write("draft-policy.json", a.encode(policy))
	run := func(token, name string, manifest map[string]any, output io.Writer) error {
		args := []string{"prepare-shared-storage-release", "lab", "compute", "--policy", policyPath,
			"--artifacts", a.dir, "--draft", name}
		return commands.RunOperationsClient(t.Context(), args, server.URL, token, bytes.NewReader(a.encode(manifest)),
			output, server.Client().Transport)
	}
	var payload bytes.Buffer
	if err := run(fixtureKVMOperator, "draft", selection, &payload); err != nil {
		t.Fatal(err)
	}
	var prepared struct {
		Trace struct {
			Path string `json:"path"`
		} `json:"trace"`
	}
	if err := json.Unmarshal(payload.Bytes(), &prepared); err != nil || prepared.Trace.Path != "draft/trace.json" {
		t.Fatalf("missing prepared output: %q, %v", payload.String(), err)
	}
	root := filepath.Join(a.dir, "draft")
	for output, original := range originals {
		raw, err := os.ReadFile(filepath.Join(root, output))
		if err != nil || !bytes.Equal(raw, original) {
			t.Fatalf("derived raw witness %q changed: %v", output, err)
		}
	}
	signature := a.write("draft.sig", ed25519.Sign(private, payload.Bytes()))
	args := []string{"verify-shared-storage-release", "lab", "compute", "--policy", policyPath,
		"--artifacts", a.dir, "--signature", signature}
	var verified bytes.Buffer
	if err := commands.RunOperationsClient(t.Context(), args, server.URL, fixtureKVMOperator, bytes.NewReader(payload.Bytes()),
		&verified, server.Client().Transport); err != nil || verified.Len() == 0 {
		t.Fatalf("prepared evidence was not accepted after signing: %v", err)
	}

	t.Run("existing draft remains intact", func(t *testing.T) {
		draftTrace := filepath.Join(root, "trace.json")
		before, err := os.ReadFile(draftTrace)
		if err != nil {
			t.Fatal(err)
		}
		if err := run(fixtureKVMOperator, "draft", selection, io.Discard); err == nil || !strings.Contains(err.Error(), "new shared storage draft") {
			t.Fatalf("existing draft was not rejected: %v", err)
		}
		after, err := os.ReadFile(draftTrace)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatalf("existing draft was changed: %v", err)
		}
	})
	t.Run("a missing witness creates no draft", func(t *testing.T) {
		incomplete := maps.Clone(selection)
		incomplete["witness_logs"] = []string{"a-holder.ndjson"}
		if err := run(fixtureKVMOperator, "incomplete", incomplete, io.Discard); err == nil || !strings.Contains(err.Error(), "incomplete shared storage witness") {
			t.Fatalf("missing witness was not rejected: %v", err)
		}
		assertSharedStorageDraftAbsent(t, a.dir, "incomplete")
	})
	t.Run("cross tenant cleanup", func(t *testing.T) {
		var output bytes.Buffer
		if err := run(fixtureKVMGuest, "tenant-rejected", selection, &output); err == nil || !strings.Contains(err.Error(), "HTTP 403") || output.Len() != 0 {
			t.Fatalf("cross-tenant draft created: %v, %q", err, output.String())
		}
		assertSharedStorageDraftAbsent(t, a.dir, "tenant-rejected")
	})
	t.Run("output failure cleanup", func(t *testing.T) {
		if err := run(fixtureKVMOperator, "output-rejected", selection, shortSharedStorageDraftWriter{}); !errors.Is(err, io.ErrShortWrite) {
			t.Fatalf("short output was not rejected: %v", err)
		}
		assertSharedStorageDraftAbsent(t, a.dir, "output-rejected")
	})
}

type shortSharedStorageDraftWriter struct{}

func (shortSharedStorageDraftWriter) Write(data []byte) (int, error) {
	return len(data) - 1, nil
}

func assertSharedStorageDraftAbsent(t *testing.T, archive, name string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(archive, name)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial draft remains: %v", err)
	}
}

func sharedStorageDraftSelection(t *testing.T, a *hostFenceArchive, trace map[string]any, rollback string) (map[string]any, map[string][]byte) {
	t.Helper()
	source := func(value any) string { return value.(map[string]string)["path"] }
	read := func(value any) []byte {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(a.dir, source(value)))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	logs := trace["locks"].([]map[string]any)
	rawEvents := make([][]byte, len(logs))
	for i, event := range logs {
		rawEvents[i] = read(event["file"])
	}
	checkpoint := read(trace["checkpoint_log"])
	write := func(name string, records ...[]byte) string {
		t.Helper()
		var raw bytes.Buffer
		for _, record := range records {
			raw.Write(record)
			raw.WriteByte('\n')
		}
		a.write(name, raw.Bytes())
		return name
	}
	witness := []string{write("a-holder.ndjson", rawEvents[0], checkpoint, rawEvents[3]),
		write("b-holder.ndjson", rawEvents[4], rawEvents[6]), write("a-contender.ndjson", rawEvents[5]),
		write("b-contender-after.ndjson", rawEvents[2]), write("b-contender-before.ndjson", rawEvents[1])}
	var hosts []map[string]any
	for _, h := range trace["hosts"].([]map[string]any) {
		host := maps.Clone(h)
		for _, key := range []string{"before", "unavailable", "rejected", "recovered", "mountinfo", "readback"} {
			observation := h[key].(map[string]any)
			host[key] = map[string]any{"at": observation["at"], "path": source(observation["file"])}
		}
		hosts = append(hosts, host)
	}
	slices.Reverse(hosts)
	return map[string]any{"version": 1, "trial_id": trace["trial_id"], "fault_at": trace["fault_at"],
			"reconnected_at": trace["reconnected_at"], "fault_log": source(trace["fault_log"]), "rollback": rollback,
			"data_before": source(trace["data_before"].(map[string]any)["file"]), "hosts": hosts, "witness_logs": witness},
		map[string][]byte{"lock-01.json": rawEvents[0], "lock-04.json": rawEvents[3], "checkpoint.json": checkpoint}
}
