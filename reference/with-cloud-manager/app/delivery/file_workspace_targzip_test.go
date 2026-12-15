//go:build linux || darwin

package delivery

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWorkspaceTarGzipSystemCompatibility(t *testing.T) {
	binary, err := exec.LookPath("tar")
	if err != nil {
		t.Skip("requires a system tar command")
	}
	root, reader := workspaceArchiveFixture(t)
	input := t.TempDir()
	source := workspaceArchiveFile(t, input, "html/index.html", []byte("from system tar"))
	var commandErr bytes.Buffer
	command := exec.CommandContext(t.Context(), binary, "-czf", "-", "-C", input, ".")
	command.Env = append(os.Environ(), "COPYFILE_DISABLE=1")
	command.Stderr = &commandErr
	payload, err := command.Output()
	if err != nil {
		t.Fatalf("system tar: %v %s", err, &commandErr)
	}
	archived := workspaceArchiveFile(t, root, "input.TGZ", payload)
	extract := WorkspaceArchive{ID: "extract", Action: "extract", Target: "restored", Files: []WorkspaceArchiveFile{archived}}
	allow := func(context.Context) error { return nil }
	if written, err := reader.PublishArchive(t.Context(), extract, allow); !written || err != nil {
		t.Fatalf("extract system tar: %t %v", written, err)
	}
	create := WorkspaceArchive{ID: "create", Action: "archive", Target: "output.tar.gz",
		Files: []WorkspaceArchiveFile{{Path: "restored/" + source.Path, SHA256: source.SHA256}}}
	if written, err := reader.PublishArchive(t.Context(), create, allow); !written || err != nil {
		t.Fatalf("create tar.gz: %t %v", written, err)
	}
	got, err := exec.CommandContext(t.Context(), binary, "-xOzf", filepath.Join(root, create.Target), create.Files[0].Path).Output()
	if err != nil || string(got) != "from system tar" {
		t.Fatalf("system tar readback: %q %v", got, err)
	}
}

func TestWorkspaceTarGzipRejectsDamagedOrUnsupportedArchives(t *testing.T) {
	regular := tar.Header{Name: "note.txt", Mode: 0600, Typeflag: tar.TypeReg}
	root, reader := workspaceArchiveFixture(t)
	good := makeWorkspaceTestTar(t, true, regular)
	checksum := bytes.Clone(good)
	checksum[len(checksum)-8] ^= 1
	for _, item := range []struct {
		name    string
		payload []byte
	}{
		{"checksum", checksum},
		{"missing-footer", makeWorkspaceTestTar(t, false, regular)},
		{"additional-member", append(bytes.Clone(good), good...)},
		{"duplicate", makeWorkspaceTestTar(t, true, regular, tar.Header{Name: "./note.txt", Typeflag: tar.TypeReg})},
		{"link", makeWorkspaceTestTar(t, true, regular, tar.Header{Name: "alias", Linkname: "note.txt", Typeflag: tar.TypeSymlink})},
	} {
		t.Run(item.name, func(t *testing.T) {
			file := workspaceArchiveFile(t, root, item.name+".tar.gz", item.payload)
			plan := WorkspaceArchive{ID: item.name, Action: "extract", Target: item.name, Files: []WorkspaceArchiveFile{file}}
			changed, err := reader.PublishArchive(t.Context(), plan, func(context.Context) error {
				t.Error("invalid archive reached authorization")
				return nil
			})
			if changed || err == nil {
				t.Fatalf("invalid archive accepted: %t %v", changed, err)
			}
			if _, err := os.Lstat(filepath.Join(root, item.name)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("invalid archive left a visible target: %v", err)
			}
		})
	}
}

func makeWorkspaceTestTar(t *testing.T, finish bool, headers ...tar.Header) []byte {
	t.Helper()
	var payload bytes.Buffer
	compressed := gzip.NewWriter(&payload)
	writer := tar.NewWriter(compressed)
	for _, header := range headers {
		if err := writer.WriteHeader(&header); err != nil {
			t.Fatal(err)
		}
	}
	if finish {
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	return payload.Bytes()
}
