//go:build linux || darwin

package apitest

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestWorkspaceBrowserRoundTrip(t *testing.T) {
	testWorkspaceBrowser(t, "archive")
}

func TestWorkspaceBrowserDownload(t *testing.T) {
	testWorkspaceBrowser(t, "download")
}

func TestWorkspaceBrowserUpload(t *testing.T) {
	testWorkspaceBrowser(t, "upload")
}

func TestWorkspaceBrowserBatch(t *testing.T) {
	for _, action := range []string{"copy", "move", "rename", "trash"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			testWorkspaceBrowser(t, action)
		})
	}
}

func testWorkspaceBrowser(t *testing.T, action string) {
	t.Helper()
	module := os.Getenv("CMP_TEST_PLAYWRIGHT_MODULE")
	if module == "" {
		t.Skip("requires Playwright and Chrome")
	}
	if !filepath.IsAbs(module) || os.Getenv("CLOUD_MANAGER_TEST_DATABASE_URL") == "" {
		t.Fatal("provide an absolute Playwright module path and isolated PostgreSQL database")
	}
	db := dbtest.Open(t)
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, api, tokens)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	fixture := prepareWorkspaceEditFixture(t, tokens["agent"])
	permission := action
	switch action {
	case "rename":
		permission = "move"
	case "trash":
		permission = "recycle"
	}
	if action != "download" {
		enableWorkspaceFixture(t, fixture.config, "allow_"+permission)
	}
	root := filepath.Dir(filepath.Dir(fixture.file))
	files := map[string][]byte{"a.txt": []byte("first page\n"), "末页.bin": {0, 1, 127, 255}}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 100 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("filler-%03d", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	agentAPI := httptest.NewTLSServer(api)
	t.Cleanup(agentAPI.Close)
	watchWorkspaceEditFixture(t, agentAPI, fixture.config)
	site := awaitWorkspaceWritePolicy(t, func(method, path, actor, body string, status int, result any) {
		send(method, path, actor, body, status, result)
	}, false, permission, func(site localruntime.WorkspaceSource) bool {
		switch permission {
		case "download":
			return site.Name == "website" && !site.Archive && !site.Upload
		case "upload":
			return site.Upload
		case "copy":
			return site.Copy
		case "move":
			return site.Move
		case "recycle":
			return site.Recycle
		default:
			return site.Archive
		}
	})
	browserAPI := httptest.NewServer(api)
	t.Cleanup(browserAPI.Close)
	if action == "download" {
		dir := t.TempDir()
		large := filepath.Join(root, "b.bin")
		expectedDigest := writeBrowserStreamSource(t, large)
		source := filepath.Join(root, "a.bin")
		data := bytes.Repeat([]byte{0, 1, 255}, 50000)
		if err := os.WriteFile(source, data, 0600); err != nil {
			t.Fatal(err)
		}
		runWorkspaceBrowserProcess(t, module, browserAPI.URL, tokens["admin"], dir, action, source)
		result, err := os.Open(filepath.Join(dir, "stream.bin"))
		if err != nil {
			t.Fatal(err)
		}
		hash := sha256.New()
		size, readErr := io.Copy(hash, result)
		if err := errors.Join(readErr, result.Close()); err != nil {
			t.Fatal(err)
		}
		if size != (64<<20)+1 || !bytes.Equal(hash.Sum(nil), expectedDigest) {
			t.Fatal("saved stream differs from source")
		}
		t.Logf("verified %d bytes after interrupted download", size)
		for name, expected := range map[string][]byte{"original.bin": data, "updated.bin": bytes.Repeat([]byte{98}, len(data))} {
			body, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil || !bytes.Equal(body, expected) {
				t.Fatalf("unexpected %s contents: %v", name, err)
			}
		}
		return
	}
	if action == "upload" {
		expired := localruntime.WorkspaceUploadManifest{ID: "93af282a-bfa4-4043-91ea-6844e876a6c1", Workspace: site.Name, Generation: site.Generation,
			Path: "expired.bin", Size: 0, SHA256: fmt.Sprintf("%x", sha256.Sum256(nil)), KeySHA256: fmt.Sprintf("%x", sha256.Sum256(site.WritePublicKey))}
		send("POST", editWorkspace+"/uploads", "admin", workspaceJSON(t, expired), 201, nil)
		diagnosticExec(t, db, `UPDATE cmp_local_workspace_uploads SET expires_at=statement_timestamp()-interval '1 second' WHERE upload_id=$1`, expired.ID)
		ids := runWorkspaceBrowser(t, module, browserAPI.URL, tokens["admin"], t.TempDir(), action, 2)
		verifyWorkspaceBrowserUploads(t, send, root, ids)
		return
	}
	if action != "archive" {
		ids := runWorkspaceBrowser(t, module, browserAPI.URL, tokens["admin"], t.TempDir(), action, 2)
		verifyWorkspaceBrowserBatch(t, send, root, action, ids, files)
		return
	}
	for _, step := range []struct{ action, target, receipt string }{
		{"archive", "batch.zip", "archived"}, {"extract", "restored", "extracted"},
	} {
		dir := t.TempDir()
		id := runWorkspaceBrowser(t, module, browserAPI.URL, tokens["admin"], dir, step.action, 1)[0]
		if step.action == "archive" {
			checkBrowserZIP(t, filepath.Join(dir, "download.zip"), files)
		}
		path := editConnector + "/operations/" + id
		var op localruntime.Operation
		send("GET", path, "admin", "", 200, &op)
		if op.Status != "requested" || op.Plan.Kind != "workspace-archive" || op.Plan.Action != step.action || op.Plan.Resource != step.target || op.WriteAuthorizedAt != nil {
			t.Fatalf("unexpected %s plan", step.action)
		}
		review := workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: op.Plan.SHA256})
		send("PUT", path+"/review", "admin", review, 403, nil)
		target := filepath.Join(root, step.target)
		if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected output before independent approval: %v", err)
		}
		send("PUT", path+"/review", "reviewer", review, 200, nil)
		awaitBrowserReceipt(t, send, path, step.receipt)
		if step.action == "archive" {
			checkBrowserZIP(t, target, files)
		} else {
			entries, err := os.ReadDir(target)
			if err != nil || len(entries) != len(files) {
				t.Fatalf("unexpected restored directory: %v", err)
			}
			for name, data := range files {
				raw, err := os.ReadFile(filepath.Join(target, name))
				if err != nil || !bytes.Equal(raw, data) {
					t.Fatalf("restored content mismatch: %v", err)
				}
			}
		}
		t.Logf("verified %s with independent approval and filesystem readback", step.receipt)
	}
}

func awaitBrowserReceipt(t *testing.T, send diagnosticSend, path, receipt string) {
	t.Helper()
	var op localruntime.Operation
	for until := time.Now().Add(35 * time.Second); time.Now().Before(until); {
		send("GET", path, "admin", "", 200, &op)
		if op.Receipt != nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if op.Receipt == nil || op.Receipt.State != receipt || op.WriteAuthorizedAt == nil {
		t.Fatalf("missing %s receipt, status %s", receipt, op.Status)
	}
}

func runWorkspaceBrowser(t *testing.T, module, base, token, dir, action string, count int) []string {
	t.Helper()
	runWorkspaceBrowserProcess(t, module, base, token, dir, action, "")
	raw, err := os.ReadFile(filepath.Join(dir, "operation"))
	if err != nil {
		t.Fatal(err)
	}
	ids := strings.Split(string(raw), "\n")
	if len(ids) != count {
		t.Fatal("incorrect browser receipt count")
	}
	for _, id := range ids {
		if len(id) != 36 || strings.ContainsAny(id, "/?#") {
			t.Fatal("invalid browser operation")
		}
	}
	return ids
}

func verifyWorkspaceBrowserBatch(t *testing.T, send diagnosticSend, root, action string, ids []string, files map[string][]byte) {
	t.Helper()
	names := []string{"a.txt", "末页.bin"}
	kind, verb, receipt := "workspace-"+action, action, "copied"
	switch action {
	case "move":
		receipt = "moved"
	case "rename":
		kind, verb, receipt = "workspace-move", "move", "moved"
	case "trash":
		kind, receipt = "workspace-recycle", "trashed"
	}
	targets := make([]string, len(ids))
	for i, id := range ids {
		name := names[i]
		source, dest := name, "html/"+name
		switch action {
		case "rename":
			dest = "new-" + name
		case "trash":
			source, dest = "", name
		}
		targets[i] = dest
		path := editConnector + "/operations/" + id
		var op localruntime.Operation
		send("GET", path, "admin", "", 200, &op)
		if op.Status != "requested" || op.Plan.Kind != kind || op.Plan.Action != verb || op.Plan.Resource != dest || op.Plan.Source != source ||
			op.Plan.ArtifactSHA256 != fmt.Sprintf("%x", sha256.Sum256(files[name])) || op.WriteAuthorizedAt != nil {
			t.Fatal("browser batch item was not bound to its source, target and digest")
		}
		review := workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: op.Plan.SHA256})
		send("PUT", path+"/review", "admin", review, 403, nil)
		assertWorkspaceEditFile(t, filepath.Join(root, name), string(files[name]))
		send("PUT", path+"/review", "reviewer", review, 200, nil)
	}
	for i, id := range ids {
		awaitBrowserReceipt(t, send, editConnector+"/operations/"+id, receipt)
		name := names[i]
		if action != "trash" {
			assertWorkspaceEditFile(t, filepath.Join(root, targets[i]), string(files[name]))
		}
		original := filepath.Join(root, name)
		if action == "copy" {
			assertWorkspaceEditFile(t, original, string(files[name]))
		} else if _, err := os.Lstat(original); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("original remained after %s: %v", action, err)
		}
	}
	assertWorkspaceEditFile(t, filepath.Join(root, "html", "index.html"), editBefore)
}

func checkBrowserZIP(t *testing.T, path string, want map[string][]byte) {
	t.Helper()
	reader, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := reader.Close(); err != nil {
			t.Error(err)
		}
	}()
	if len(reader.File) != len(want) {
		t.Fatalf("unexpected ZIP entries: %d", len(reader.File))
	}
	seen := map[string]bool{}
	for _, file := range reader.File {
		expected, ok := want[file.Name]
		if !ok || seen[file.Name] {
			t.Fatal("unselected or duplicate ZIP member")
		}
		seen[file.Name] = true
		stream, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(io.LimitReader(stream, int64(len(expected)+1)))
		if err = errors.Join(err, stream.Close()); err != nil || !bytes.Equal(raw, expected) {
			t.Fatalf("ZIP content mismatch: %v", err)
		}
	}
}

func verifyWorkspaceBrowserUploads(t *testing.T, send diagnosticSend, root string, ids []string) {
	t.Helper()
	expected := map[string][]byte{"large.bin": bytes.Repeat([]byte{'a'}, 2*131072+17), "small.bin": {0, 1, 255}}
	for _, id := range ids {
		path := editConnector + "/operations/" + id
		var op localruntime.Operation
		send("GET", path, "admin", "", 200, &op)
		name := op.Plan.Resource
		data, ok := expected[name]
		if !ok || op.Status != "requested" || op.Plan.Kind != "workspace-blob-upload" || op.Plan.Size != int64(len(data)) || op.Plan.ArtifactSHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) || op.WriteAuthorizedAt != nil {
			t.Fatal("unexpected upload plan")
		}
		delete(expected, name)
		review := workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: op.Plan.SHA256})
		send("PUT", path+"/review", "admin", review, 403, nil)
		target := filepath.Join(root, name)
		if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected file before approval: %v", err)
		}
		send("PUT", path+"/review", "reviewer", review, 200, nil)
		awaitBrowserReceipt(t, send, path, "uploaded")
		raw, err := os.ReadFile(target)
		if err != nil || !bytes.Equal(raw, data) {
			t.Fatalf("uploaded content mismatch: %v", err)
		}
	}
	if len(expected) != 0 {
		t.Fatal("missing upload")
	}
}

func runWorkspaceBrowserProcess(t *testing.T, module, base, token, dir, action, source string) {
	t.Helper()
	timeout := 110 * time.Second
	if action == "download" {
		timeout = 9 * time.Minute
	}
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "scripts/workspace-browser.mjs", module, base, dir, action, source)
	cmd.Dir = "../../handlers/console/web"
	cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH"), "TMPDIR=" + dir}
	cmd.Stdin = strings.NewReader(token)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("browser %s: %v: %s", action, err, strings.ReplaceAll(stderr.String(), token, "[redacted]"))
	}
}

func writeBrowserStreamSource(t *testing.T, path string) []byte {
	t.Helper()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.New()
	writer := io.MultiWriter(file, hash)
	// 每段的开头和结尾都可识别，最后一段只剩一个字节。
	block := make([]byte, 128<<10)
	for i := range 512 {
		for j := range block {
			block[j] = byte(i + j)
		}
		block[0] = byte(i >> 8)
		if _, err = writer.Write(block); err != nil {
			break
		}
	}
	if err == nil {
		_, err = writer.Write([]byte{0xaf})
	}
	if err := errors.Join(err, file.Close()); err != nil {
		t.Fatal(err)
	}
	return hash.Sum(nil)
}
