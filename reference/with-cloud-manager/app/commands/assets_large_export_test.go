package commands

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"with-cloud-manager/app/models"
)

func TestLargeAssetExportPublishesOnlyVerifiedCompleteFile(t *testing.T) {
	const payload = "id,name\ninstance,example\n"
	const credential = "fixture-export-token"
	for _, mode := range []string{"complete", "wrong digest", "truncated", "missing length", "duplicate digest", "existing", "concurrent destination"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			name := filepath.Join(dir, "requested.csv")
			writeExisting := func() {
				t.Helper()
				if err := os.WriteFile(name, []byte("original"), 0600); err != nil {
					t.Error(err)
				}
			}
			if mode == "existing" {
				writeExisting()
			}
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if mode == "existing" || r.Method != http.MethodGet || r.URL.Path != "/v1/tenants/lab/projects/test/assets/export-large" ||
					r.URL.RawQuery != "kind=instance&region=x" || r.Header.Get("Authorization") != "Bearer "+credential || r.Header.Get("Accept-Encoding") != "identity" {
					t.Error("unexpected export request")
				}
				if mode == "concurrent destination" {
					writeExisting()
				}
				w.Header().Set("Content-Type", "text/csv; charset=utf-8")
				sum := sha256.Sum256([]byte(payload))
				if mode == "wrong digest" {
					sum = [sha256.Size]byte{}
				}
				w.Header().Set(models.AssetExportSHA256, hex.EncodeToString(sum[:]))
				if mode == "duplicate digest" {
					w.Header().Add(models.AssetExportSHA256, hex.EncodeToString(sum[:]))
				}
				w.Header().Set(models.AssetExportRows, "1")
				if mode != "missing length" {
					w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				} else if err := http.NewResponseController(w).Flush(); err != nil {
					t.Error(err)
				}
				content := payload
				if mode == "truncated" {
					content = strings.TrimSuffix(payload, "\n")
				}
				if _, err := io.WriteString(w, content); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			args := []string{"export-large", "lab", "test", "--output", name, "--kind", "instance", "--region", "x"}
			err := RunAssetsClient(t.Context(), args, server.URL, credential, io.Discard, server.Client().Transport)
			if (err == nil) != (mode == "complete") {
				t.Fatalf("unexpected export outcome: %v", err)
			}
			data, err := os.ReadFile(name)
			switch mode {
			case "complete":
				if err != nil || string(data) != payload {
					t.Fatalf("verified export not saved: %q %v", data, err)
				}
				info, err := os.Stat(name)
				if err != nil || info.Mode().Perm()&0077 != 0 {
					t.Fatalf("export permissions exposed the file: %v %v", info, err)
				}
			case "existing", "concurrent destination":
				if err != nil || string(data) != "original" {
					t.Fatalf("user's output file was overwritten: %q %v", data, err)
				}
			default:
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("invalid export published a partial file: %q %v", data, err)
				}
			}
			left, err := filepath.Glob(filepath.Join(dir, ".cloud-manager-asset-export-*"))
			if err != nil || len(left) != 0 {
				t.Fatalf("incomplete export left a temporary file: %v %v", left, err)
			}
		})
	}
}
