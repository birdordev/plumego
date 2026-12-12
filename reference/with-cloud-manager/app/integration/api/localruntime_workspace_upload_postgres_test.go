//go:build linux || darwin

package apitest

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceWorkspaceUpload(t *testing.T) {
	t.Parallel()
	assertWorkspaceUpload(t, workspaceRangeFixture)
}

func TestAcceptanceLargeWorkspaceUpload(t *testing.T) {
	t.Parallel()
	assertWorkspaceUpload(t, func() []byte {
		return bytes.Repeat([]byte{0, 33, 127, 200}, delivery.WorkspaceTransferLimit/4)
	})
}

func assertWorkspaceUpload(t *testing.T, payload func() []byte) {
	t.Helper()
	db := dbtest.Open(t)
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Prepare(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(app)
	t.Cleanup(server.Close)
	send := func(method, path, principal, body string, status int, out any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tokens[principal])
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s as %s: got %d want %d: %s", method, path, principal, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	fixture := prepareWorkspaceEditFixture(t, tokens["agent"])
	enableWorkspaceFixture(t, fixture.config, "allow_upload")
	watchWorkspaceEditFixture(t, server, fixture.config)
	var sources struct {
		Items []localruntime.WorkspaceSource
	}
	for until := time.Now().Add(6 * time.Second); time.Now().Before(until); {
		send("GET", editWorkspace, "admin", "", 200, &sources)
		if len(sources.Items) == 1 && sources.Items[0].Upload {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(sources.Items) != 1 || !sources.Items[0].Upload {
		t.Fatal("upload capability unavailable")
	}
	s := sources.Items[0]
	body := payload()
	m := localruntime.WorkspaceUploadManifest{ID: "93af282a-bfa4-4043-91ea-6844e876a6b2", Workspace: s.Name, Generation: s.Generation,
		Path: "html/upload.bin", SHA256: fmt.Sprintf("%x", sha256.Sum256(body)),
		KeySHA256: fmt.Sprintf("%x", sha256.Sum256(s.WritePublicKey)), Size: int64(len(body))}
	root := editWorkspace + "/uploads"
	target := root + "/" + m.ID
	path := filepath.Join(filepath.Dir(fixture.file), "upload.bin")
	send("POST", root, "viewer", workspaceJSON(t, m), 403, nil)
	oversize := m
	oversize.Size = delivery.WorkspaceTransferLimit + 1
	send("POST", root, "admin", workspaceJSON(t, oversize), 400, nil)
	var checkpoint localruntime.WorkspaceUploadState
	send("POST", root, "admin", workspaceJSON(t, m), 201, &checkpoint)
	send("POST", target+"/submit", "admin", "", 409, nil)
	one := sealedWorkspaceUploadPart(t, s, m, 0, body[:delivery.WorkspaceRangeBytes])
	two := sealedWorkspaceUploadPart(t, s, m, delivery.WorkspaceRangeBytes, body[delivery.WorkspaceRangeBytes:min(len(body), 2*delivery.WorkspaceRangeBytes)])
	send("PUT", target, "admin", workspaceJSON(t, two), 409, nil)
	send("PUT", target, "admin", workspaceJSON(t, one), 200, &checkpoint)
	send("PUT", target, "admin", workspaceJSON(t, one), 200, nil)
	send("POST", root, "admin", workspaceJSON(t, m), 201, &checkpoint)
	if checkpoint.NextOffset != delivery.WorkspaceRangeBytes {
		t.Fatalf("lost part response did not reconcile: %+v", checkpoint)
	}
	send("PUT", target, "admin", workspaceJSON(t, two), 200, &checkpoint)
	for offset := 2 * delivery.WorkspaceRangeBytes; offset < len(body); offset += delivery.WorkspaceRangeBytes {
		part := sealedWorkspaceUploadPart(t, s, m, int64(offset), body[offset:min(len(body), offset+delivery.WorkspaceRangeBytes)])
		send("PUT", target, "admin", workspaceJSON(t, part), 200, &checkpoint)
	}
	if checkpoint.NextOffset != m.Size {
		t.Fatal("upload checkpoint is incomplete")
	}
	var op localruntime.Operation
	send("POST", target+"/submit", "admin", "", 201, &op)
	send("POST", target+"/submit", "admin", "", 201, nil)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unapproved upload reached the site")
	}
	opPath := editConnector + "/operations/" + op.ID
	review := workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: op.Plan.SHA256})
	send("PUT", opPath+"/review", "admin", review, 403, nil)
	send("PUT", opPath+"/review", "reviewer", review, 200, nil)
	receiptWait := 30 * time.Second
	if len(body) > delivery.WorkspaceDownloadLimit {
		receiptWait = 100 * time.Second
	}
	for until := time.Now().Add(receiptWait); time.Now().Before(until); {
		send("GET", opPath, "admin", "", 200, &op)
		if op.Receipt != nil {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	if op.Receipt == nil || op.Receipt.State != "uploaded" || op.WriteAuthorizedAt == nil {
		t.Fatalf("missing verified upload receipt: %+v", op)
	}
	if op.ClaimUntil == nil || op.RunUntil == nil {
		t.Fatalf("missing upload lease bounds: %+v", op)
	}
	extra := op.RunUntil.Sub(*op.ClaimUntil)
	if len(body) <= delivery.WorkspaceDownloadLimit && extra > time.Second ||
		len(body) > delivery.WorkspaceDownloadLimit && (extra < 10*time.Minute || extra > 13*time.Minute) {
		t.Fatalf("unexpected upload lease bounds for size %d: %s", len(body), extra)
	}
	if actual, err := os.ReadFile(path); err != nil || !bytes.Equal(actual, body) {
		t.Fatalf("site content differs from approved binary input: %v", err)
	}
}

func sealedWorkspaceUploadPart(t *testing.T, s localruntime.WorkspaceSource, m localruntime.WorkspaceUploadManifest,
	offset int64, body []byte,
) localruntime.WorkspaceUploadPart {
	t.Helper()
	recipient, err := ecdh.P256().NewPublicKey(s.WritePublicKey)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := key.ECDH(recipient)
	if err != nil {
		t.Fatal(err)
	}
	context := strings.Join([]string{"plumego.workspace.upload.v1", "tenant", "project", "site", m.ID, m.Workspace, m.Generation,
		m.Path, m.SHA256, m.KeySHA256, fmt.Sprint(m.Size), fmt.Sprint(offset)}, "\x00")
	secret, err := hkdf.Key(sha256.New, shared, nil, context, 32)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(secret)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	return localruntime.WorkspaceUploadPart{Offset: offset, Sealed: localruntime.WorkspaceEnvelope{
		PublicKey: key.PublicKey().Bytes(), Nonce: nonce, Data: gcm.Seal(nil, nonce, body, []byte(context)),
	}}
}
