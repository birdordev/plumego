package cloudtest

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/operations"
)

type failoverWatch struct {
	applying    chan int64
	unavailable chan string
	done        chan failoverWatchResult
}

type failoverWatchResult struct {
	events []operations.OperationEvent
	err    error
}

func startFailoverWatch(t *testing.T, api rolloutAPI, operationID string) *failoverWatch {
	t.Helper()
	watch := &failoverWatch{
		applying: make(chan int64, 1), unavailable: make(chan string, 1), done: make(chan failoverWatchResult, 1),
	}
	ctx := t.Context()
	go func() {
		output := failoverWatchOutput{applying: watch.applying}
		err := commands.RunOperationsClient(ctx, []string{"watch", "tenant", "project", operationID, "--timeout", "145s"},
			"http://"+api.address, pitrServiceToken, nil, &output, failoverWatchTransport(watch.unavailable))
		watch.done <- failoverWatchResult{events: output.events, err: err}
	}()
	return watch
}

type failoverWatchTransport chan string

func (outage failoverWatchTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	response, err := http.DefaultTransport.RoundTrip(req)
	if err == nil && response.StatusCode == http.StatusServiceUnavailable {
		select {
		case outage <- req.Header.Get("Last-Event-ID"):
		default:
		}
	}
	return response, err
}

type failoverWatchOutput struct {
	applying chan<- int64
	events   []operations.OperationEvent
}

func (w *failoverWatchOutput) Write(line []byte) (int, error) {
	var event operations.OperationEvent
	if err := json.Unmarshal(line, &event); err != nil {
		return 0, err
	}
	w.events = append(w.events, event)
	if event.Status == "applying" {
		select {
		case w.applying <- event.Sequence:
		default:
		}
	}
	return len(line), nil
}

func (w *failoverWatch) assertStarted(t *testing.T) int64 {
	t.Helper()
	select {
	case seq := <-w.applying:
		return seq
	case result := <-w.done:
		t.Fatalf("operation watch stopped before the database outage: %v", result.err)
	case <-time.After(6 * time.Second):
		t.Fatal("operation watch did not emit the pre-fault event")
	}
	return 0
}

func (w *failoverWatch) assertUnavailable(t *testing.T, sequence int64) {
	t.Helper()
	select {
	case cursor := <-w.unavailable:
		if cursor != strconv.FormatInt(sequence, 10) {
			t.Fatalf("watch retried the unavailable database with cursor %q, want %d", cursor, sequence)
		}
	case result := <-w.done:
		t.Fatalf("operation watch stopped while the database was unavailable: %v", result.err)
	case <-time.After(7 * time.Second):
		t.Fatal("watch did not retry during the database outage")
	}
}

func (w *failoverWatch) assertCompleted(t *testing.T, api rolloutAPI, id string) int {
	t.Helper()
	select {
	case result := <-w.done:
		if result.err != nil || len(result.events) == 0 || result.events[len(result.events)-1].Status != "succeeded" {
			t.Fatalf("watch did not emit the confirmed terminal event: count=%d error=%v", len(result.events), result.err)
		}
		path := rolloutProject + "/operations/" + id + "/events"
		page := decodeRollout[operations.EventPage](t, api, http.MethodGet, path, "", nil, http.StatusOK)
		if page.HasMore || !slices.EqualFunc(page.Events, result.events, func(a, b operations.OperationEvent) bool {
			return a.Sequence == b.Sequence && a.Status == b.Status && a.RecordedAt.Equal(b.RecordedAt)
		}) {
			t.Fatalf("watch output differs from the settled event ledger: watch=%+v ledger=%+v", result.events, page.Events)
		}
		return len(result.events)
	case <-time.After(14 * time.Second):
		t.Fatal("watch did not finish after recovery")
		return 0
	}
}
