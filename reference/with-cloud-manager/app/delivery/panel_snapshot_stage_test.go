package delivery

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestPanelArchiveRejectsUnexpectedEntries(t *testing.T) {
	for _, bad := range []string{"../escaped", "settings/../escaped", "settings/api-env", "panel.dump", "admission-archive.dump", "unlisted"} {
		t.Run(bad, func(t *testing.T) {
			var archive bytes.Buffer
			writer := zip.NewWriter(&archive)
			for _, name := range []string{"settings/api-env", panelDatabaseEntry, bad} {
				file, err := writer.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := io.WriteString(file, "sample"); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			stage := t.TempDir()
			if err := os.Mkdir(filepath.Join(stage, "settings"), 0700); err != nil {
				t.Fatal(err)
			}
			reader, err := zip.NewReader(bytes.NewReader(archive.Bytes()), int64(archive.Len()))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := extractPanelArchive(t.Context(), reader, stage, false); err == nil {
				t.Fatal("accepted unexpected archive entry")
			}
		})
	}
}

func TestPanelArchiveRequiresApprovedCompanion(t *testing.T) {
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	for _, name := range []string{"settings/api-env", panelDatabaseEntry} {
		file, err := writer.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(file, "sample"); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	stage := t.TempDir()
	if err := os.Mkdir(filepath.Join(stage, "settings"), 0700); err != nil {
		t.Fatal(err)
	}
	reader, err := zip.NewReader(bytes.NewReader(archive.Bytes()), int64(archive.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := extractPanelArchive(t.Context(), reader, stage, true); err == nil {
		t.Fatal("accepted a panel archive missing its approved admissions dump")
	}
}
