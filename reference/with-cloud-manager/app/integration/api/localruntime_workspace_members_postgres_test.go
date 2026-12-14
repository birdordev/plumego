//go:build linux || darwin

package apitest

import (
	"crypto/ecdh"
	"crypto/rand"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
)

func assertWorkspaceDelegatedReader(t *testing.T, server *httptest.Server, token, root string,
	send func(string, string, string, string, int, any) string,
) {
	t.Helper()
	stop := startWorkspaceWatch(t, server, token, true)
	defer stop()
	var admin struct {
		Items []localruntime.WorkspaceSource `json:"items"`
	}
	for range 80 {
		send("GET", root, "admin", "", 200, &admin)
		if len(admin.Items) == 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(admin.Items) != 0 {
		t.Fatal("administrator bypassed the explicit reader set")
	}
	var catalog struct {
		Items []localruntime.WorkspaceSource `json:"items"`
	}
	body := send("GET", root, "viewer", "", 200, &catalog)
	if len(catalog.Items) != 1 || strings.Contains(body, "reader_principals") || strings.Contains(body, "site-readers") {
		t.Fatalf("unexpected delegated workspace catalog: %s", body)
	}
	send("GET", root, "reviewer", "", 403, nil)
	send("GET", root, "outsider", "", 403, nil)
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	site := catalog.Items[0]
	input := localruntime.WorkspaceReadInput{ID: "b354e3a3-6206-4ad2-bc84-28872c9c8af1",
		Workspace: site.Name, Generation: site.Generation, Action: "read", Path: "index.html", PublicKey: key.PublicKey().Bytes()}
	send("POST", root+"/requests", "admin", workspaceJSON(t, input), 403, nil)
	blocked := input
	blocked.Path = "static/payload.bin"
	send("POST", root+"/requests", "viewer", workspaceJSON(t, blocked), 409, nil)
	result := awaitWorkspaceReadAs(t, root, input, "viewer", send)
	var payload struct {
		Text struct {
			Body []byte `json:"body"`
		} `json:"text"`
	}
	if result.Status != "ready" || result.Sealed == nil {
		t.Fatalf("delegated read did not complete: %+v", result)
	}
	decryptWorkspaceRead(t, key, input, result.Sealed, &payload)
	if string(payload.Text.Body) != privateSiteText {
		t.Fatal("delegated read returned unexpected content")
	}
	stop()

	digest := input
	digest.ID, digest.Action = "b354e3a3-6206-4ad2-bc84-28872c9c8af3", "digest"
	send("POST", root+"/requests", "viewer", workspaceJSON(t, digest), 201, nil)
	send("DELETE", root+"/requests/"+digest.ID, "reviewer", "", 403, nil)
	send("DELETE", root+"/requests/"+digest.ID, "viewer", "", 200, nil)

	pending := input
	pending.ID = "b354e3a3-6206-4ad2-bc84-28872c9c8af2"
	send("POST", root+"/requests", "viewer", workspaceJSON(t, pending), 201, nil)
	var claim struct {
		Work  *localruntime.WorkspaceReadInput `json:"work"`
		Lease string                           `json:"lease"`
	}
	report := `{"items":[{"name":"website","generation":"` + site.Generation + `","read_paths":["index.html"],"reader_principals":`
	send("POST", root+"/claim", "agent", report+`["viewer"]}]}`, 200, &claim)
	if claim.Work == nil || claim.Work.ID != pending.ID {
		t.Fatalf("connector did not claim the delegated read: %+v", claim.Work)
	}
	receipt := localruntime.WorkspaceReadReceipt{Lease: claim.Lease, Status: "unavailable"}
	send("POST", root+"/claim", "agent", report+`[]}]}`, 200, nil)
	send("PUT", root+"/receipts/"+pending.ID, "agent", workspaceJSON(t, receipt), 409, nil)
	send("GET", root+"/requests/"+input.ID, "viewer", "", 403, nil)
	send("POST", root+"/requests", "viewer", workspaceJSON(t, input), 403, nil)
	send("POST", root+"/claim", "agent", report+`["viewer"]}]}`, 200, nil)
	send("GET", root+"/requests/"+input.ID, "viewer", "", 403, nil)
}
