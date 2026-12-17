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
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceWorkspaceUpload(t *testing.T) {
	t.Parallel()
	body := workspaceRangeFixture()
	assertWorkspaceUpload(t, bytes.NewReader(body), int64(len(body)), false, false)
}

func TestAcceptanceWorkspaceUploadActionPolicy(t *testing.T) {
	t.Parallel()
	body := workspaceRangeFixture()
	assertWorkspaceUpload(t, bytes.NewReader(body), int64(len(body)), true, false)
}

func TestAcceptanceWorkspaceDelegatedUpload(t *testing.T) {
	t.Parallel()
	body := workspaceRangeFixture()
	assertWorkspaceUpload(t, bytes.NewReader(body), int64(len(body)), true, true)
}

func TestAcceptanceLargeWorkspaceUpload(t *testing.T) {
	t.Parallel()
	source, err := os.OpenFile(filepath.Join(t.TempDir(), "source.bin"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := source.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := source.WriteAt([]byte{7, 255, 13}, delivery.WorkspaceUploadLimit-3); err != nil {
		t.Fatal(err)
	}
	assertWorkspaceUpload(t, source, delivery.WorkspaceUploadLimit, false, false)
}

func assertWorkspaceUpload(t *testing.T, source io.ReaderAt, size int64, explicit, delegated bool) {
	t.Helper()
	db := dbtest.Open(t)
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	writer, deniedWriter := "admin", "viewer"
	if delegated {
		writer, deniedWriter = "viewer", "admin"
		if _, err := db.ExecContext(t.Context(), `UPDATE cmp_memberships SET role='operator'
			WHERE (tenant_id,project_id,principal_id)=('tenant','project','viewer')`); err != nil {
			t.Fatal(err)
		}
	}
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
	if explicit {
		setWorkspaceFixturePaths(t, fixture.config, map[string]fixtureWorkspacePathGrant{
			"upload": {Targets: []string{"html/upload.bin"}},
		})
	} else {
		enableWorkspaceFixture(t, fixture.config, "allow_upload")
	}
	if delegated {
		updateWorkspaceFixture(t, fixture.config, func(mount map[string]any) {
			mount["read_members"] = map[string][]string{}
			mount["write_members"] = map[string][]string{"principals": {writer}}
			mount["review_members"] = map[string][]string{"principals": {"reviewer"}}
		})
	}
	watchWorkspaceEditFixture(t, server, fixture.config)
	if delegated {
		awaitScopedWorkspaceAdvertisement(t, db)
	}
	readCatalog := func(method, path, _ string, body string, status int, out any) {
		send(method, path, writer, body, status, out)
	}
	s := awaitWorkspaceWritePolicy(t, readCatalog, explicit, "upload", func(site localruntime.WorkspaceSource) bool { return site.Upload })
	if delegated && (s.ReadPaths == nil || len(s.ReadPaths) != 0) {
		t.Fatal("upload-only operator received browse permissions")
	}
	if explicit {
		var legacyEditKey bool
		if err := db.QueryRowContext(t.Context(), `SELECT write_keys ? $1
			FROM cmp_local_workspace_catalogs WHERE (tenant_id,project_id,connector_id)=('tenant','project','site')`,
			s.Name).Scan(&legacyEditKey); err != nil {
			t.Fatal(err)
		}
		if legacyEditKey {
			t.Fatal("upload-only key was persisted in the legacy edit catalog")
		}
		edit := newWorkspaceEdit(t, s, "93af282a-bfa4-4043-91ea-6844e876a6b3", editBefore, "upload is not edit")
		expected := 409
		if delegated {
			expected = 403
		}
		send("POST", editWorkspace+"/edits", writer, workspaceJSON(t, edit), expected, nil)
	}
	sum := sha256.New()
	if _, err := io.Copy(sum, io.NewSectionReader(source, 0, size)); err != nil {
		t.Fatal(err)
	}
	m := localruntime.WorkspaceUploadManifest{ID: "93af282a-bfa4-4043-91ea-6844e876a6b2", Workspace: s.Name, Generation: s.Generation,
		Path: "html/upload.bin", SHA256: fmt.Sprintf("%x", sum.Sum(nil)),
		KeySHA256: fmt.Sprintf("%x", sha256.Sum256(s.WritePublicKey)), Size: size}
	if explicit {
		denied := m
		denied.Path = "html/upload.bin.extra"
		send("POST", editWorkspace+"/uploads", writer, workspaceJSON(t, denied), 409, nil)
	}
	partAt := func(offset int64) localruntime.WorkspaceUploadPart {
		t.Helper()
		data := make([]byte, min(delivery.WorkspaceRangeBytes, size-offset))
		if _, err := source.ReadAt(data, offset); err != nil {
			t.Fatal(err)
		}
		return sealedWorkspaceUploadPart(t, s, m, offset, data)
	}
	root := editWorkspace + "/uploads"
	target := root + "/" + m.ID
	path := filepath.Join(filepath.Dir(fixture.file), "upload.bin")
	send("POST", root, deniedWriter, workspaceJSON(t, m), 403, nil)
	oversize := m
	oversize.Size = delivery.WorkspaceUploadLimit + 1
	send("POST", root, "admin", workspaceJSON(t, oversize), 400, nil)
	if size == delivery.WorkspaceUploadLimit {
		assertWorkspaceUploadReservation(t, db, app, tokens["admin"], s, m, send)
	}
	quotaManaged := !delegated && size != delivery.WorkspaceUploadLimit
	if quotaManaged {
		assertWorkspaceUploadQuotaManagement(t, send, size)
	}
	if quotaManaged {
		draft := m
		draft.ID = "93af282a-bfa4-4043-91ea-6844e876a6b1"
		var saved localruntime.WorkspaceUploadState
		item := root + "/" + draft.ID
		send("POST", root, writer, workspaceJSON(t, draft), 201, &saved)
		for _, query := range []string{"checkpoint=", "checkpoint=0", "checkpoint=0@bad", "checkpoint=missing&checkpoint=missing", "checkpoint=missing&extra=1", "checkpoint=-1@2026-01-01T00:00:00Z"} {
			send("DELETE", item+"?"+query, writer, "", 400, nil)
		}
		condition := func(deadline time.Time) string {
			return item + "?checkpoint=" + url.QueryEscape("0@"+deadline.Format(time.RFC3339Nano))
		}
		send("DELETE", item+"?checkpoint=missing", writer, "", 409, nil)
		send("DELETE", condition(saved.ExpiresAt.Add(time.Microsecond)), writer, "", 409, nil)
		send("GET", item, writer, "", 200, nil)
		send("DELETE", condition(saved.ExpiresAt), writer, "", 200, nil)
		send("DELETE", item+"?checkpoint=missing", writer, "", 200, nil)
		var audits int
		if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_project_audit WHERE action='workspace_upload_discarded' AND subject_id=$1`, draft.ID).Scan(&audits); err != nil || audits != 1 {
			t.Fatalf("撤销审计数量 %d，错误 %v", audits, err)
		}
		send("DELETE", root+"/"+draft.ID, writer, "", 200, nil)
		send("GET", root+"/"+draft.ID, writer, "", 404, nil)
	}
	var checkpoint localruntime.WorkspaceUploadState
	queue := editWorkspace + "/upload-queue"
	batch := func(items ...localruntime.WorkspaceUploadManifest) string {
		return workspaceJSON(t, map[string]any{"items": items})
	}
	send("POST", queue, writer, batch(m, m), 400, nil)
	send("POST", queue, deniedWriter, batch(m), 403, nil)
	if explicit {
		blocked := m
		blocked.ID = "93af282a-bfa4-4043-91ea-6844e876a6b8"
		blocked.Path = "private/hidden.bin"
		send("POST", queue, writer, batch(m, blocked), 409, nil)
		send("GET", target, writer, "", 404, nil)
	}
	if !explicit && quotaManaged {
		assertExpiredUploadPruning(t, db, send, m, partAt(0))
		assertWorkspaceQueuedFiles(t, send, m)
	}
	var queued localruntime.WorkspaceUploadState
	send("POST", queue, writer, batch(m), 200, nil)
	send("GET", target, writer, "", 200, &queued)
	send("POST", queue, writer, batch(m), 200, nil)
	send("GET", target, writer, "", 200, &checkpoint)
	if !queued.Queued || !queued.ExpiresAt.Equal(checkpoint.ExpiresAt) {
		t.Fatal("重复排队未保留原期限")
	}
	assertUploadUsage(t, send, "queued", 1, 0)
	send("POST", target+"/submit", writer, "", 409, nil)
	send("PUT", target, writer, workspaceJSON(t, partAt(0)), 409, nil)
	if quotaManaged {
		var quota map[string]int64
		send("GET", workspaceUploadQuotaTestRoute, "admin", "", 200, &quota)
		if quota["active"] != 0 || quota["reserved_bytes"] != 0 {
			t.Fatal("队列占用了传输配额")
		}
	}
	send("POST", root, writer, workspaceJSON(t, m), 201, &checkpoint)
	if checkpoint.Queued || !checkpoint.ExpiresAt.After(queued.ExpiresAt) {
		t.Fatal("未切换到有效上传")
	}
	send("DELETE", target+"?checkpoint="+url.QueryEscape("0@"+queued.ExpiresAt.Format(time.RFC3339Nano)), writer, "", 409, nil)
	if quotaManaged {
		pauseWorkspaceUploadQuota(t, send, m)
	}
	send("POST", target+"/submit", writer, "", 409, nil)
	one := partAt(0)
	two := partAt(delivery.WorkspaceRangeBytes)
	send("PUT", target, writer, workspaceJSON(t, two), 409, nil)
	stale := target + "?checkpoint=" + url.QueryEscape("0@"+checkpoint.ExpiresAt.Format(time.RFC3339Nano))
	send("PUT", target, writer, workspaceJSON(t, one), 200, &checkpoint)
	assertUploadUsage(t, send, "transferring", 1, m.Size)
	send("POST", workspaceUploadQuotaTestRoute+"/prune", "admin", "", 200, nil)
	send("DELETE", stale, writer, "", 409, nil)
	send("PUT", target, writer, workspaceJSON(t, one), 200, nil)
	send("POST", root, writer, workspaceJSON(t, m), 201, &checkpoint)
	if checkpoint.NextOffset != delivery.WorkspaceRangeBytes {
		t.Fatalf("lost part response did not reconcile: %+v", checkpoint)
	}
	list := root + "?workspace=" + url.QueryEscape(m.Workspace) + "&generation=" + m.Generation
	send("GET", root, writer, "", 400, nil)
	send("GET", list+"&workspace=other", writer, "", 400, nil)
	send("GET", list, deniedWriter, "", 403, nil)
	var drafts struct {
		Items []struct {
			Manifest   localruntime.WorkspaceUploadManifest
			NextOffset int64     `json:"next_offset"`
			ExpiresAt  time.Time `json:"expires_at"`
		}
	}
	send("GET", list, writer, "", 200, &drafts)
	if len(drafts.Items) != 1 || drafts.Items[0].Manifest != m || drafts.Items[0].NextOffset != checkpoint.NextOffset || !drafts.Items[0].ExpiresAt.Equal(checkpoint.ExpiresAt) {
		t.Fatalf("断点清单不匹配 %+v", drafts)
	}
	assertHidden := func(path string) {
		t.Helper()
		send("GET", path, writer, "", 200, &drafts)
		if len(drafts.Items) != 0 {
			t.Fatal("不应返回已失效或已提交的上传")
		}
	}
	assertHidden(strings.Replace(list, m.Generation, strings.Repeat("a", 64), 1))
	if explicit {
		// 只修改隔离库中的暂存元数据，逐项验证清单过滤，再恢复后继续传输。
		const updateDraft = `UPDATE cmp_local_workspace_uploads SET `
		const ownedDraft = ` WHERE (tenant_id,project_id,connector_id,upload_id)=('tenant','project','site',$1)`
		var revision int64
		var siteKey string
		if err := db.QueryRowContext(t.Context(), `SELECT requester_revision,site_key FROM cmp_local_workspace_uploads WHERE upload_id=$1`, m.ID).Scan(&revision, &siteKey); err != nil {
			t.Fatal(err)
		}
		for _, change := range []string{
			"requester='reviewer'",
			"requester_revision=requester_revision+1",
			"site_key='stale'",
			`manifest=jsonb_set(manifest,'{path}','"private/hidden.bin"')`,
			"expires_at=statement_timestamp()-interval '1 second'",
		} {
			diagnosticExec(t, db, updateDraft+change+ownedDraft, m.ID)
			assertHidden(list)
			diagnosticExec(t, db, updateDraft+`requester=$2,requester_revision=$3,site_key=$4,manifest=$5::jsonb,expires_at=$6`+ownedDraft,
				m.ID, writer, revision, siteKey, workspaceJSON(t, m), checkpoint.ExpiresAt)
		}
	}
	send("PUT", target, writer, workspaceJSON(t, two), 200, &checkpoint)
	for offset := int64(2 * delivery.WorkspaceRangeBytes); offset < size; offset += delivery.WorkspaceRangeBytes {
		send("PUT", target, writer, workspaceJSON(t, partAt(offset)), 200, &checkpoint)
	}
	if checkpoint.NextOffset != m.Size {
		t.Fatal("upload checkpoint is incomplete")
	}
	assertUploadUsage(t, send, "ready", 1, m.Size)
	var op localruntime.Operation
	send("POST", target+"/submit", writer, "", 201, &op)
	assertHidden(list)
	assertUploadUsage(t, send, "submitted", 1, m.Size)
	send("POST", workspaceUploadQuotaTestRoute+"/prune", "admin", "", 200, nil)
	send("POST", target+"/submit", writer, "", 201, nil)
	send("DELETE", target, writer, "", 409, nil)
	send("DELETE", target+"?checkpoint="+url.QueryEscape(fmt.Sprintf("%d@%s", checkpoint.NextOffset, checkpoint.ExpiresAt.Format(time.RFC3339Nano))), writer, "", 409, nil)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unapproved upload reached the site")
	}
	opPath := editConnector + "/operations/" + op.ID
	review := workspaceJSON(t, localruntime.OperationReview{Action: "approve", SHA256: op.Plan.SHA256})
	send("PUT", opPath+"/review", writer, review, 403, nil)
	send("PUT", opPath+"/review", "reviewer", review, 200, nil)
	receiptWait := 30 * time.Second
	if size > delivery.WorkspaceDownloadLimit {
		receiptWait = 4 * time.Minute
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
	if size <= delivery.WorkspaceDownloadLimit && extra > time.Second ||
		size > delivery.WorkspaceDownloadLimit && (extra < 10*time.Minute || extra > 13*time.Minute) {
		t.Fatalf("unexpected upload lease bounds for size %d: %s", size, extra)
	}
	actual, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	sum.Reset()
	written, copyErr := io.Copy(sum, actual)
	if err := errors.Join(copyErr, actual.Close()); err != nil {
		t.Fatal(err)
	}
	if written != size || fmt.Sprintf("%x", sum.Sum(nil)) != m.SHA256 {
		t.Fatal("site content differs from approved binary input")
	}
	if quotaManaged {
		assertUploadUsage(t, send, "reclaimable", 1, m.Size)
		var outcome map[string]int64
		send("POST", workspaceUploadQuotaTestRoute+"/prune", "admin", "", 200, &outcome)
		if outcome["terminal_parts"] != (m.Size+delivery.WorkspaceRangeBytes-1)/delivery.WorkspaceRangeBytes || outcome["expired"] != 0 {
			t.Fatalf("终态清理结果异常 %+v", outcome)
		}
		assertUploadUsage(t, send, "reclaimable", 0, 0)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_local_workspace_uploads SET expires_at=statement_timestamp()-interval '1 second'
		WHERE (tenant_id,project_id,connector_id,upload_id)=('tenant','project','site',$1)`, m.ID); err != nil {
		t.Fatal(err)
	}
	if err := dbutil.WithTransaction(t.Context(), db, nil, func(tx *sql.Tx) error {
		return localruntime.PruneWorkspaceUploads(t.Context(), tx, "tenant", "project")
	}); err != nil {
		t.Fatal(err)
	}
	var settled struct {
		ID         string     `json:"id"`
		Submitted  bool       `json:"submitted"`
		NextOffset int64      `json:"next_offset"`
		ExpiresAt  *time.Time `json:"expires_at"`
	}
	send("GET", target, writer, "", 200, &settled)
	if settled.ID != op.ID || !settled.Submitted || settled.NextOffset != size || settled.ExpiresAt != nil {
		t.Fatalf("read-only upload lookup lost the operation after pruning: %+v", settled)
	}
	var recovered localruntime.Operation
	send("POST", target+"/submit", writer, "", 201, &recovered)
	if recovered.ID != op.ID || recovered.Plan != op.Plan || recovered.Receipt == nil || recovered.Receipt.State != "uploaded" {
		t.Fatalf("upload retry lost the original operation: %+v", recovered)
	}
	send("DELETE", target, writer, "", 409, nil)
	if delegated {
		send("POST", target+"/submit", deniedWriter, "", 404, nil)
		send("GET", target, deniedWriter, "", 404, nil)
	}
	if quotaManaged {
		send("PUT", workspaceUploadQuotaTestRoute, "admin",
			fmt.Sprintf(`{"revision":2,"session_limit":1,"byte_limit":%d}`, size), 200, nil)
	}
	send("POST", root, writer, workspaceJSON(t, m), 409, nil)
}

func assertWorkspaceUploadReservation(t *testing.T, db *sql.DB, app http.Handler, token string,
	s localruntime.WorkspaceSource, base localruntime.WorkspaceUploadManifest,
	send func(string, string, string, string, int, any),
) {
	t.Helper()
	root := editWorkspace + "/uploads"
	requests := []localruntime.WorkspaceUploadManifest{base, base}
	requests[0].ID = "93af282a-bfa4-4043-91ea-6844e876a6b3"
	requests[1].ID = "93af282a-bfa4-4043-91ea-6844e876a6b4"
	type result struct {
		manifest localruntime.WorkspaceUploadManifest
		status   int
	}
	start := make(chan struct{})
	results := make(chan result, len(requests))
	for _, manifest := range requests {
		req := httptest.NewRequest(http.MethodPost, root, strings.NewReader(workspaceJSON(t, manifest)))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		go func() {
			<-start
			res := httptest.NewRecorder()
			app.ServeHTTP(res, req)
			results <- result{manifest, res.Code}
		}()
	}
	close(start)
	var admitted localruntime.WorkspaceUploadManifest
	var rejected int
	for range requests {
		switch result := <-results; result.status {
		case http.StatusCreated:
			admitted = result.manifest
		case http.StatusConflict:
			rejected++
		default:
			t.Fatalf("quota admission returned %d", result.status)
		}
	}
	if admitted.ID == "" || rejected != 1 {
		t.Fatal("concurrent reservations exceeded the project byte quota")
	}
	part := sealedWorkspaceUploadPart(t, s, admitted, 0, make([]byte, delivery.WorkspaceRangeBytes))
	send("PUT", root+"/"+admitted.ID, "admin", workspaceJSON(t, part), 200, nil)
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_local_workspace_uploads SET expires_at=statement_timestamp()-interval '1 second'
		WHERE (tenant_id,project_id,connector_id,upload_id)=('tenant','project','site',$1)`, admitted.ID); err != nil {
		t.Fatal(err)
	}
	send("POST", root, "admin", workspaceJSON(t, base), 409, nil)
	if err := dbutil.WithTransaction(t.Context(), db, nil, func(tx *sql.Tx) error {
		return localruntime.PruneWorkspaceUploads(t.Context(), tx, "tenant", "project")
	}); err != nil {
		t.Fatal(err)
	}
	var retained bool
	if err := db.QueryRowContext(t.Context(), `SELECT EXISTS(SELECT FROM cmp_local_workspace_upload_parts WHERE upload_id=$1)`, admitted.ID).
		Scan(&retained); err != nil {
		t.Fatal(err)
	}
	if retained {
		t.Fatal("expired upload ciphertext remained after pruning")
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
