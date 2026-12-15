package apitest

import (
	"crypto/ecdh"
	"crypto/rand"
	"os"
	"testing"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
)

func publishNativeProjectUpload(t *testing.T, send func(string, string, string, any, int, any),
	upload delivery.ProjectArtifactUpload, artifact string,
) {
	t.Helper()
	raw, err := os.ReadFile(artifact)
	if err != nil || int64(len(raw)) != upload.Size || composeFixtureDigest(string(raw)) != upload.SHA256 {
		t.Fatalf("invalid exported workspace artifact: %v", err)
	}
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	source := localruntime.WorkspaceSource{Name: upload.Workspace, Generation: upload.Generation,
		WritePublicKey: key.PublicKey().Bytes(), Upload: true}
	send("POST", editWorkspace+"/claim", "agent", map[string]any{"items": []localruntime.WorkspaceSource{source}}, 200, nil)
	m := localruntime.WorkspaceUploadManifest{ID: upload.ID, Workspace: upload.Workspace, Generation: upload.Generation,
		Path: upload.Path, SHA256: upload.SHA256, Size: upload.Size, KeySHA256: composeFixtureDigest(string(source.WritePublicKey))}
	base := editWorkspace + "/uploads"
	send("POST", base, "admin", m, 201, nil)
	item := base + "/" + m.ID
	for offset := int64(0); offset < m.Size; offset += delivery.WorkspaceRangeBytes {
		part := sealedWorkspaceUploadPart(t, source, m, offset, raw[offset:min(m.Size, offset+delivery.WorkspaceRangeBytes)])
		send("PUT", item, "admin", part, 200, nil)
	}
	var submitted localruntime.Operation
	send("POST", item+"/submit", "admin", nil, 201, &submitted)
	op := editConnector + "/operations/" + m.ID
	send("PUT", op+"/review", "reviewer", localruntime.OperationReview{Action: "approve", SHA256: submitted.Plan.SHA256}, 200, nil)
	var work localruntime.OperationWork
	send("POST", editConnector+"/operation-claim?mode=target", "agent", nil, 200, &work)
	if work.Operation == nil || work.Operation.ID != m.ID || work.Mode != "execute" || work.Lease == "" {
		t.Fatal("missing upload execution lease")
	}
	send("POST", op+"/authorize", "agent", map[string]string{"lease": work.Lease, "sha256": submitted.Plan.SHA256}, 200, nil)
	send("PUT", op+"/receipt", "agent", map[string]string{"lease": work.Lease, "sha256": submitted.Plan.SHA256,
		"status": "succeeded", "state": "uploaded"}, 200, nil)
}
