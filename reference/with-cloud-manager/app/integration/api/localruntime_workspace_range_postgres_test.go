//go:build linux || darwin

package apitest

import (
	"bytes"
	"crypto/ecdh"
	"strings"
	"testing"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
)

func workspaceRangeFixture() []byte {
	return append(bytes.Repeat([]byte{0, 33, 127, 200}, delivery.WorkspaceRangeBytes/4), 7, 255, 13)
}

func assertWorkspaceRanges(t *testing.T, root string, key *ecdh.PrivateKey, input localruntime.WorkspaceReadInput,
	send func(string, string, string, string, int, any) string,
) {
	t.Helper()
	send("DELETE", root+"/requests/"+input.ID, "admin", "", 200, nil)
	send("GET", root+"/requests/"+input.ID, "admin", "", 200, nil)
	input.ID = "b354e3a3-6206-4ad2-bc84-28872c9c8ae3"
	input.Action, input.Path = "range", "static/payload.bin"
	bad := input
	bad.Offset = 1
	send("POST", root+"/requests", "admin", workspaceJSON(t, bad), 400, nil)
	result := awaitWorkspaceRead(t, root, input, send)
	var first struct{ Range delivery.WorkspaceRange }
	if result.Status != "ready" || result.Sealed == nil {
		t.Fatalf("binary range unavailable: %+v", result)
	}
	decryptWorkspaceRead(t, key, input, result.Sealed, &first)
	want := workspaceRangeFixture()
	if first.Range.Size != int64(len(want)) || first.Range.Offset != 0 || first.Range.Revision == "" ||
		!bytes.Equal(first.Range.Body, want[:delivery.WorkspaceRangeBytes]) {
		t.Fatal("incorrect first binary range")
	}
	path := root + "/requests/" + input.ID
	send("DELETE", path, "viewer", "", 403, nil)
	send("GET", path, "admin", "", 200, nil)
	send("DELETE", path, "admin", "", 200, nil)
	send("DELETE", path, "admin", "", 200, nil)
	send("GET", path, "admin", "", 404, nil)
	input.ID = "b354e3a3-6206-4ad2-bc84-28872c9c8ae4"
	input.Offset, input.Revision = delivery.WorkspaceRangeBytes, first.Range.Revision
	result = awaitWorkspaceRead(t, root, input, send)
	var last struct{ Range delivery.WorkspaceRange }
	if result.Sealed == nil {
		t.Fatal("resume did not return an encrypted range")
	}
	decryptWorkspaceRead(t, key, input, result.Sealed, &last)
	if last.Range.Revision != input.Revision || last.Range.Size != first.Range.Size ||
		last.Range.Offset != input.Offset || !bytes.Equal(last.Range.Body, want[input.Offset:]) {
		t.Fatal("incorrect resumed range")
	}
	input.ID = "b354e3a3-6206-4ad2-bc84-28872c9c8ae5"
	input.Revision = strings.Repeat("0", 64)
	if bad := awaitWorkspaceRead(t, root, input, send); bad.Status != "unavailable" || bad.Sealed != nil {
		t.Fatal("stale revision could resume")
	}
}
