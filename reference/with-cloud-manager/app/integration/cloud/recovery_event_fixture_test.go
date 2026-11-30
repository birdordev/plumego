package cloudtest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/operations"
)

func readRecoveryTerminalEvent(t *testing.T, handler http.Handler, id string) operations.OperationEvent {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, rolloutProject+"/operations/"+id+"/events", nil)
	req.Header.Set("Authorization", "Bearer "+pitrServiceToken)
	handler.ServeHTTP(w, req)
	var page struct {
		Data operations.EventPage `json:"data"`
	}
	err := json.NewDecoder(w.Body).Decode(&page)
	if w.Code != http.StatusOK || err != nil || page.Data.HasMore || len(page.Data.Events) == 0 {
		t.Fatalf("could not save the recovery event: HTTP %d, %v", w.Code, err)
	}
	event := page.Data.Events[len(page.Data.Events)-1]
	if event.Status != "succeeded" || event.Sequence <= 0 || page.Data.NextAfter != event.Sequence ||
		!operations.ValidEventCursorFingerprint(event.CursorFingerprint) {
		t.Fatal("terminal event did not carry a valid cursor")
	}
	return event
}

func requestRecoveryEventAnchor(t *testing.T, handler http.Handler, id string, event operations.OperationEvent) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodHead, rolloutProject+"/operations/"+id+"/events/stream", nil)
	req.Header.Set("Authorization", "Bearer "+pitrServiceToken)
	req.Header.Set("Prefer", "operation-terminal-status")
	req.Header.Set("Last-Event-ID", strconv.FormatInt(event.Sequence, 10))
	req.Header.Set("Operation-Event-Cursor-Fingerprint", event.CursorFingerprint)
	handler.ServeHTTP(w, req)
	return w
}

func requireRecoveryEventAnchor(t *testing.T, handler http.Handler, id string, event operations.OperationEvent) {
	t.Helper()
	w := requestRecoveryEventAnchor(t, handler, id, event)
	if w.Code != http.StatusNoContent || w.Header().Get("Operation-Status") != event.Status ||
		w.Header().Get("Operation-Event-Cursor-Verified") != "true" {
		t.Fatalf("recovery event could not be verified: HTTP %d, %v", w.Code, w.Header())
	}
}

func requirePITREwoundEventAnchor(t *testing.T, handler http.Handler, id string, discarded operations.OperationEvent) int64 {
	t.Helper()
	w := requestRecoveryEventAnchor(t, handler, id, discarded)
	last := w.Header().Get("Operation-Event-Last-Sequence")
	sequence, err := strconv.ParseInt(last, 10, 64)
	if w.Code != http.StatusConflict || err != nil || sequence <= 0 || sequence >= discarded.Sequence ||
		strconv.FormatInt(sequence, 10) != last ||
		w.Header().Get("Operation-Event-Cursor-Conflict") != "" || w.Header().Get("Operation-Event-Cursor-Verified") != "" {
		t.Fatalf("restored history did not reject the ahead-of-history cursor: HTTP %d, %v", w.Code, w.Header())
	}
	return sequence
}

func requirePITRDivergedEventAnchor(t *testing.T, handler http.Handler, id string, discarded, recovered operations.OperationEvent) {
	t.Helper()
	w := requestRecoveryEventAnchor(t, handler, id, discarded)
	if w.Code != http.StatusConflict || w.Header().Get("Operation-Event-Cursor-Conflict") != "diverged" ||
		w.Header().Get("Operation-Event-Last-Sequence") != strconv.FormatInt(recovered.Sequence, 10) ||
		w.Header().Get("Operation-Event-Cursor-Verified") != "" {
		t.Fatalf("recovered history did not reject the divergent cursor: HTTP %d, %v", w.Code, w.Header())
	}
}

func requirePITRWatchCursors(t *testing.T, handler http.Handler, id string, discarded, recovered operations.OperationEvent) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	for _, cursor := range []struct {
		event operations.OperationEvent
		issue string
	}{
		{discarded, "does not match available history"},
		{recovered, ""},
	} {
		var output bytes.Buffer
		args := []string{"watch", "tenant", "project", id, "--after", strconv.FormatInt(cursor.event.Sequence, 10),
			"--after-fingerprint", cursor.event.CursorFingerprint, "--timeout", "3s"}
		err := commands.RunOperationsClient(t.Context(), args, server.URL, pitrServiceToken, nil, &output, server.Client().Transport)
		if output.Len() != 0 || (cursor.issue == "" && err != nil) ||
			(cursor.issue != "" && (err == nil || !strings.Contains(err.Error(), cursor.issue))) {
			t.Fatalf("CLI watch at sequence %d emitted %d bytes and returned %v", cursor.event.Sequence, output.Len(), err)
		}
	}
}
