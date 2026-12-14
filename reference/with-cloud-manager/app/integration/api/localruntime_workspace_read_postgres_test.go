//go:build linux || darwin

package apitest

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
)

const privateSiteText = "<h1>Private workspace content</h1>"

func assertWorkspaceReads(t *testing.T, db *sql.DB, server *httptest.Server, token, target string,
	send func(string, string, string, string, int, any) string,
) {
	t.Helper()
	root := target + "/file-workspaces"
	var catalog struct {
		Items []localruntime.WorkspaceSource `json:"items"`
	}
	send("GET", root, "viewer", "", 403, nil)
	send("GET", root, "admin", "", 200, &catalog)
	if len(catalog.Items) != 0 {
		t.Fatalf("unconfigured workspace was discoverable: %+v", catalog)
	}

	watch := prepareWorkspaceWatch(t, server, token)
	defer watch()
	for range 40 {
		send("GET", root, "admin", "", 200, &catalog)
		if len(catalog.Items) != 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(catalog.Items) != 1 || catalog.Items[0].Name != "website" {
		t.Fatalf("unexpected workspace catalog: %+v", catalog)
	}
	binding := catalog.Items[0]
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	workspace := localruntime.WorkspaceReadInput{ID: "b354e3a3-6206-4ad2-bc84-28872c9c8add", Workspace: binding.Name,
		Generation: binding.Generation, Action: "list", Path: ".", PublicKey: key.PublicKey().Bytes()}
	rejected := workspace
	rejected.Path = "../outside"
	send("POST", root+"/requests", "admin", workspaceJSON(t, rejected), 400, nil)
	rejected = workspace
	rejected.Generation = strings.Repeat("1", 64)
	send("POST", root+"/requests", "admin", workspaceJSON(t, rejected), 409, nil)
	send("POST", root+"/requests", "viewer", workspaceJSON(t, workspace), 403, nil)
	send("POST", root+"/claim", "lease-agent", workspaceJSON(t, catalog), 403, nil)
	result := awaitWorkspaceRead(t, root, workspace, send)
	if result.Status != "ready" || result.Sealed == nil {
		t.Fatalf("workspace listing did not complete: %+v", result)
	}
	var listing struct {
		Page delivery.WorkspacePage `json:"page"`
	}
	decryptWorkspaceRead(t, key, workspace, result.Sealed, &listing)
	if len(listing.Page.Items) != 2 || listing.Page.Items[0].Name != "index.html" ||
		listing.Page.Items[1].Name != "static" || !listing.Page.Items[1].Directory {
		t.Fatalf("directory included an unapproved path or invalid page: %+v", listing)
	}

	workspace.ID = "b354e3a3-6206-4ad2-bc84-28872c9c8ade"
	workspace.Action = "read"
	workspace.Path = "index.html"
	result = awaitWorkspaceRead(t, root, workspace, send)
	if result.Status != "ready" || result.Sealed == nil {
		t.Fatalf("workspace text did not complete: %+v", result)
	}
	var payload struct {
		Text struct {
			Path string `json:"path"`
			Body []byte `json:"body"`
		} `json:"text"`
	}
	decryptWorkspaceRead(t, key, workspace, result.Sealed, &payload)
	if payload.Text.Path != "index.html" || string(payload.Text.Body) != privateSiteText {
		t.Fatalf("unexpected decrypted file: %q", payload.Text.Path)
	}
	if data := send("GET", root+"/requests/"+workspace.ID, "admin", "", 200, nil); strings.Contains(data, privateSiteText) {
		t.Fatal("response returned workspace plaintext")
	}
	send("GET", root+"/requests/"+workspace.ID, "outsider", "", 403, nil)
	send("GET", root+"/requests/"+workspace.ID, "viewer", "", 403, nil)
	var replay localruntime.WorkspaceReadState
	send("POST", root+"/requests", "admin", workspaceJSON(t, workspace), 201, &replay)
	if replay.Status != "ready" || !replay.ExpiresAt.Equal(result.ExpiresAt) {
		t.Fatal("idempotent admission changed the original job")
	}
	workspaceBrowserFixture(t, key, workspace, result.Sealed)
	assertWorkspaceDirectoryQuery(t, root, key, workspace, send)
	assertWorkspaceRanges(t, root, key, workspace, send)
	workspace.Path = "linked.html"
	send("POST", root+"/requests", "admin", workspaceJSON(t, workspace), 409, nil)
	workspace.ID = "b354e3a3-6206-4ad2-bc84-28872c9c8adf"
	blocked := awaitWorkspaceRead(t, root, workspace, send)
	if blocked.Status != "unavailable" || blocked.Sealed != nil {
		t.Fatal("agent followed an unapproved symbolic link")
	}
	watch()
	assertWorkspaceLeaseExpiry(t, db, root, catalog, workspace, send)
	assertWorkspaceMembershipRevoked(t, db, root, send)
	assertWorkspaceDelegatedReader(t, server, token, root, send)
}

func assertWorkspaceDirectoryQuery(t *testing.T, endpoint string, key *ecdh.PrivateKey, input localruntime.WorkspaceReadInput,
	send func(string, string, string, string, int, any) string,
) {
	t.Helper()
	input.ID = "b354e3a3-6206-4ad2-bc84-28872c9c8ae1"
	input.Filter = "INVENTORY"
	send("POST", endpoint+"/requests", "admin", workspaceJSON(t, input), 400, nil)
	input.Action, input.Path, input.Descending = "list", "static", true
	invalid := input
	invalid.Filter = "../invalid"
	send("POST", endpoint+"/requests", "admin", workspaceJSON(t, invalid), 400, nil)
	result := awaitWorkspaceRead(t, endpoint, input, send)
	if result.Status != "ready" || result.Sealed == nil {
		t.Fatalf("filtered directory read did not finish: %+v", result)
	}
	var first struct {
		Page delivery.WorkspacePage
	}
	decryptWorkspaceRead(t, key, input, result.Sealed, &first)
	if len(first.Page.Items) != 100 || first.Page.Items[0].Name != "inventory-103" || first.Page.Next != "inventory-004" {
		t.Fatalf("unexpected first descending page: count=%d cursor=%q", len(first.Page.Items), first.Page.Next)
	}
	changed := input
	changed.Descending = false
	send("POST", endpoint+"/requests", "admin", workspaceJSON(t, changed), 409, nil)
	input.ID = "b354e3a3-6206-4ad2-bc84-28872c9c8ae2"
	input.After = first.Page.Next
	result = awaitWorkspaceRead(t, endpoint, input, send)
	if result.Status != "ready" || result.Sealed == nil {
		t.Fatalf("filtered directory continuation did not finish: %+v", result)
	}
	var last struct {
		Page delivery.WorkspacePage
	}
	decryptWorkspaceRead(t, key, input, result.Sealed, &last)
	if len(last.Page.Items) != 4 || last.Page.Items[0].Name != "inventory-003" ||
		last.Page.Items[3].Name != "inventory-000" || last.Page.Next != "" {
		t.Fatalf("filtered page repeated or skipped results: %+v", last.Page)
	}
}

func assertWorkspaceMembershipRevoked(t *testing.T, db *sql.DB, root string, send func(string, string, string, string, int, any) string) {
	t.Helper()
	ready := root + "/requests/b354e3a3-6206-4ad2-bc84-28872c9c8ade"
	setRole := func(role string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), `UPDATE cmp_memberships SET role=$1
			WHERE (tenant_id,project_id,principal_id)=('tenant','project','admin')`, role); err != nil {
			t.Fatal(err)
		}
	}
	setRole("viewer")
	send("GET", ready, "admin", "", 403, nil)
	setRole("admin")
	send("GET", ready, "admin", "", 404, nil)
}

func prepareWorkspaceWatch(t *testing.T, server *httptest.Server, token string) func() {
	return startWorkspaceWatch(t, server, token, false)
}

func startWorkspaceWatch(t *testing.T, server *httptest.Server, token string, delegated bool) func() {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "site")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "static"), 0700); err != nil {
		t.Fatal(err)
	}
	for index := range 104 {
		path := filepath.Join(root, "static", fmt.Sprintf("inventory-%03d", index))
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "static", "unrelated"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "static", "payload.bin"), workspaceRangeFixture(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeLargeWorkspaceRangeFixture(filepath.Join(root, "static", "stream.bin")); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"index.html": privateSiteText, ".env": "not listed"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "workspace.json"), filepath.Join(root, "linked.html")); err != nil {
		t.Fatal(err)
	}
	tokenPath, profile, config := filepath.Join(dir, "agent-token"), filepath.Join(dir, "workspace.json"), filepath.Join(dir, "agent.json")
	mount := map[string]any{"name": "website", "profile": profile}
	settings := map[string]any{"token_file": tokenPath, "workspaces": []map[string]any{mount}}
	if delegated {
		settings["workspace_groups"] = map[string][]string{"site-readers": {"viewer"}}
		mount["read_members"] = map[string][]string{"groups": {"site-readers"}}
		mount["read_paths"] = []string{"index.html"}
	}
	writes := map[string]string{
		tokenPath: token,
		profile:   workspaceJSON(t, delivery.FileWorkspace{Root: root}),
		config:    workspaceJSON(t, settings),
	}
	for path, data := range writes {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- localruntime.Run(ctx, []string{"watch", "tenant", "project", "mac", config}, server.URL, "", nil,
			io.Discard, server.Client().Transport)
	}()
	return func() {
		if ctx.Err() != nil {
			return
		}
		cancel()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("workspace agent terminated with error: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("workspace agent did not stop")
		}
	}
}

func awaitWorkspaceRead(t *testing.T, endpoint string, input localruntime.WorkspaceReadInput,
	send func(string, string, string, string, int, any) string,
) localruntime.WorkspaceReadState {
	t.Helper()
	return awaitWorkspaceReadAs(t, endpoint, input, "admin", send)
}

func awaitWorkspaceReadAs(t *testing.T, endpoint string, input localruntime.WorkspaceReadInput, actor string,
	send func(string, string, string, string, int, any) string,
) localruntime.WorkspaceReadState {
	t.Helper()
	var result localruntime.WorkspaceReadState
	send("POST", endpoint+"/requests", actor, workspaceJSON(t, input), 201, &result)
	for until := time.Now().Add(6 * time.Second); time.Now().Before(until); {
		send("GET", endpoint+"/requests/"+input.ID, actor, "", 200, &result)
		if result.Status == "ready" || result.Status == "unavailable" {
			return result
		}
		time.Sleep(60 * time.Millisecond)
	}
	t.Fatal("site workspace read did not finish")
	return result
}

func assertWorkspaceLeaseExpiry(t *testing.T, db *sql.DB, endpoint string, catalog any, input localruntime.WorkspaceReadInput,
	send func(string, string, string, string, int, any) string,
) {
	t.Helper()
	input.ID = "b354e3a3-6206-4ad2-bc84-28872c9c8ae0"
	send("POST", endpoint+"/requests", "admin", workspaceJSON(t, input), 201, nil)
	var first, second struct {
		Lease string `json:"lease"`
	}
	send("POST", endpoint+"/claim", "agent", workspaceJSON(t, catalog), 200, &first)
	if first.Lease == "" {
		t.Fatal("no workspace lease")
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_local_workspace_reads SET lease_until=statement_timestamp()-interval '1 second' WHERE id=$1`, input.ID); err != nil {
		t.Fatal(err)
	}
	receipt := localruntime.WorkspaceReadReceipt{Lease: first.Lease, Status: "unavailable"}
	target := endpoint + "/receipts/" + input.ID
	send("PUT", target, "agent", workspaceJSON(t, receipt), 409, nil)
	send("POST", endpoint+"/claim", "agent", workspaceJSON(t, catalog), 200, &second)
	if second.Lease == "" || second.Lease == first.Lease {
		t.Fatal("expired lease was not replaced")
	}
	send("PUT", target, "agent", workspaceJSON(t, receipt), 409, nil)
	receipt.Lease = second.Lease
	send("PUT", target, "agent", workspaceJSON(t, receipt), 200, nil)
	send("PUT", target, "agent", workspaceJSON(t, receipt), 200, nil)
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_local_workspace_reads SET expires_at=statement_timestamp()-interval '1 second' WHERE id=$1`, input.ID); err != nil {
		t.Fatal(err)
	}
	send("GET", endpoint+"/requests/"+input.ID, "admin", "", 404, nil)
}

func decryptWorkspaceRead(t *testing.T, private *ecdh.PrivateKey, input localruntime.WorkspaceReadInput, sealed *localruntime.WorkspaceEnvelope, output any) {
	t.Helper()
	remote, err := ecdh.P256().NewPublicKey(sealed.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := private.ECDH(remote)
	if err != nil {
		t.Fatal(err)
	}
	fields := []string{"plumego.workspace.read.v1", input.ID, input.Workspace, input.Generation, input.Action, input.Path, input.After}
	if input.Filter != "" || input.Descending {
		fields[0] = "plumego.workspace.read.v2"
		fields = append(fields, input.Filter, fmt.Sprint(input.Descending))
	}
	if input.Action == "range" {
		fields[0] = "plumego.workspace.range.v1"
		fields = append(fields, fmt.Sprint(input.Offset), input.Revision)
	}
	info := strings.Join(fields, "\x00")
	key, err := hkdf.Key(sha256.New, shared, nil, info, 32)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	text, err := gcm.Open(nil, sealed.Nonce, sealed.Data, []byte(info))
	if err != nil || json.Unmarshal(text, output) != nil {
		t.Fatalf("workspace envelope verification failed: %v", err)
	}
	if _, err := gcm.Open(nil, sealed.Nonce, sealed.Data, []byte(info+"changed")); err == nil {
		t.Fatal("workspace envelope accepted altered read metadata")
	}
}

func workspaceJSON(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func workspaceBrowserFixture(t *testing.T, key *ecdh.PrivateKey, input localruntime.WorkspaceReadInput, envelope *localruntime.WorkspaceEnvelope) {
	t.Helper()
	path := os.Getenv("CLOUD_MANAGER_WORKSPACE_WEBCRYPTO_FIXTURE")
	if path == "" {
		return
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	data := workspaceJSON(t, map[string]any{"intent": input, "privateKey": private, "envelope": envelope})
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}
