//go:build linux || darwin

package apitest

import (
	"bytes"
	"crypto/ecdh"
	"errors"
	"os"
	"strings"
	"testing"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
)

func workspaceRangeFixture() []byte {
	return append(bytes.Repeat([]byte{0, 33, 127, 200}, delivery.WorkspaceRangeBytes/4), 7, 255, 13)
}

const workspaceStreamFixtureSize = delivery.WorkspaceTransferLimit + delivery.WorkspaceRangeBytes + 3

func writeLargeWorkspaceRangeFixture(destination string) error {
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = file.WriteAt([]byte{7, 255, 13}, workspaceStreamFixtureSize-3)
	return errors.Join(err, file.Close())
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
	assertLargeWorkspaceRanges(t, root, key, input, send)
}

func assertLargeWorkspaceRanges(t *testing.T, root string, key *ecdh.PrivateKey, input localruntime.WorkspaceReadInput,
	send func(string, string, string, string, int, any) string,
) {
	t.Helper()
	input.ID, input.Path, input.Offset, input.Revision = "b354e3a3-6206-4ad2-bc84-28872c9c8ae6", "static/stream.bin", 0, ""
	var first struct{ Range delivery.WorkspaceRange }
	result := awaitWorkspaceRead(t, root, input, send)
	if result.Sealed == nil {
		t.Fatal("large file did not return an encrypted range")
	}
	decryptWorkspaceRead(t, key, input, result.Sealed, &first)
	if first.Range.Size != workspaceStreamFixtureSize || first.Range.Offset != 0 ||
		len(first.Range.Body) != delivery.WorkspaceRangeBytes || first.Range.Revision == "" {
		t.Fatalf("invalid first range of large file: size=%d offset=%d", first.Range.Size, first.Range.Offset)
	}
	send("DELETE", root+"/requests/"+input.ID, "admin", "", 200, nil)
	input.ID, input.Offset, input.Revision = "b354e3a3-6206-4ad2-bc84-28872c9c8ae7", workspaceStreamFixtureSize-3, first.Range.Revision
	result = awaitWorkspaceRead(t, root, input, send)
	if result.Sealed == nil {
		t.Fatal("large file did not return an encrypted range beyond 64 MiB")
	}
	var last struct{ Range delivery.WorkspaceRange }
	decryptWorkspaceRead(t, key, input, result.Sealed, &last)
	if last.Range.Size != first.Range.Size || last.Range.Revision != first.Range.Revision ||
		last.Range.Offset != input.Offset || !bytes.Equal(last.Range.Body, []byte{7, 255, 13}) {
		t.Fatalf("invalid final range of large file: size=%d offset=%d", last.Range.Size, last.Range.Offset)
	}
	send("DELETE", root+"/requests/"+input.ID, "admin", "", 200, nil)
}
