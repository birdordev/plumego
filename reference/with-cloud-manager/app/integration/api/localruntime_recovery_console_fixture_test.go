package apitest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

type recoveryAgentOutput struct{ t *testing.T }

func (w recoveryAgentOutput) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimSpace(string(p)))
	return len(p), nil
}

type recoveryConsoleRequest func(method, path, actor string, value any, status int, out any)

type recoveryConsoleClient struct {
	token string
	call  recoveryConsoleRequest
}

func startRecoveryConsoleAPI(t *testing.T, receiptRoute string) (*sql.DB, *httptest.Server, *atomic.Bool, recoveryConsoleClient) {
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
	var lostReceipt atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Path == receiptRoute && !lostReceipt.Load() {
			if r.Body == nil {
				t.Error("operation receipt body is missing")
				http.Error(w, "missing receipt", http.StatusBadRequest)
				return
			}
			var receipt localruntime.OperationReceipt
			raw, err := io.ReadAll(r.Body)
			if err != nil || json.Unmarshal(raw, &receipt) != nil {
				t.Error("operation receipt could not be decoded")
				http.Error(w, "invalid receipt", http.StatusBadRequest)
				return
			}
			if receipt.State == "restored" && lostReceipt.CompareAndSwap(false, true) {
				http.Error(w, "injected transport failure", http.StatusServiceUnavailable)
				return
			}
			t.Logf("site receipt status %s, state %s", receipt.Status, receipt.State)
			r.Body = io.NopCloser(bytes.NewReader(raw))
		}
		app.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	send := func(method, path, actor string, value any, status int, out any) {
		t.Helper()
		var raw string
		if value != nil {
			raw = workspaceJSON(t, value)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+tokens[actor])
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s as %s: got %d, want %d: %s", method, path, actor, w.Code, status, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}
	return db, server, &lostReceipt, recoveryConsoleClient{token: tokens["agent"], call: send}
}

func makeRecoveryAgentConfig(t *testing.T, field, profile, credential string) string {
	t.Helper()
	root := t.TempDir()
	token, cfg, journal := filepath.Join(root, "token"), filepath.Join(root, "agent.json"), filepath.Join(root, "journal")
	if err := os.Mkdir(journal, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(token, []byte(credential), 0600); err != nil {
		t.Fatal(err)
	}
	raw := workspaceJSON(t, map[string]any{"token_file": token, field: []string{profile},
		"operation_workers": 1, "operation_journal": journal})
	if err := os.WriteFile(cfg, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func verifyCorruptRecoveryPreflight(t *testing.T, send recoveryConsoleRequest, request map[string]string, id, route, payload string) {
	t.Helper()
	f, err := os.OpenFile(payload, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}()
	var before [1]byte
	if _, err := f.ReadAt(before[:], 0); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := f.WriteAt(before[:], 0); err != nil {
			t.Error(err)
		}
	}()
	if _, err := f.WriteAt([]byte{before[0] ^ 0xff}, 0); err != nil {
		t.Fatal(err)
	}
	send(http.MethodPost, route+"-preflights", "admin",
		map[string]string{"id": id, "profile": request["profile"], "generation": request["generation"]}, 201, nil)
	awaitLiveConnectorWorkflow(t, "corrupt recovery artifact rejection", func() bool {
		var preview localruntime.ConnectorPreflightState
		send(http.MethodGet, route+"-preflights/"+id, "admin", nil, 200, &preview)
		if preview.Status == "ready" || preview.Plan != nil {
			t.Fatalf("corrupt recovery artifact produced an approval plan: %+v", preview)
		}
		return preview.Status == "unavailable"
	})
}
