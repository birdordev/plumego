package operationhttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/birdordev/plumego/contract"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/router"

	"with-cloud-manager/app/handlers/transport"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

const OperationEventStreamRoute = ProjectOperationsRoute + "/:operation/events/stream"

const (
	eventStreamLifetime    = 8 * time.Second
	eventStreamPoll        = 2 * time.Second
	eventStreamPageSize    = 100
	eventStreamTenantLimit = 8
)

type tenantEventStreams struct {
	mu     sync.Mutex
	active map[string]int
}

func (s *tenantEventStreams) acquire(tenant string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active[tenant] >= eventStreamTenantLimit {
		return false
	}
	s.active[tenant]++
	return true
}

func (s *tenantEventStreams) release(tenant string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active[tenant] == 1 {
		delete(s.active, tenant)
	} else {
		s.active[tenant]--
	}
}

func OperationEventStreamHandler(store operations.Store, logger plumelog.StructuredLogger) http.Handler {
	slots := tenantEventStreams{active: make(map[string]int)}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := transport.RequestCredential(r)
		if !ok {
			writeOperationEventError(w, r, identity.ErrUnauthenticated, logger)
			return
		}
		cursor, err := operationStreamCursor(r)
		if err != nil {
			writeOperationEventError(w, r, err, logger)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), eventStreamLifetime)
		defer cancel()
		scope := identity.Scope{Tenant: router.Param(r, "tenant"), Project: router.Param(r, "project")}
		id := router.Param(r, "operation")
		terminalStatusPreferred := r.Header.Get("Prefer") == "operation-terminal-status"
		fingerprints := r.Header.Values("Operation-Event-Cursor-Fingerprint")
		if len(fingerprints) != 0 {
			if len(fingerprints) != 1 || !terminalStatusPreferred || cursor.Sequence == 0 ||
				!operations.ValidEventCursorFingerprint(fingerprints[0]) {
				writeOperationEventError(w, r, operations.ErrInvalid, logger)
				return
			}
			cursor.Fingerprint = fingerprints[0]
		}
		readEvents := store.Events
		if terminalStatusPreferred {
			readEvents = store.StreamEvents
		}
		read := func() (operations.EventPage, time.Time, error) {
			queryCtx, cancel := context.WithTimeout(ctx, eventStreamPoll)
			defer cancel()
			until, _ := queryCtx.Deadline()
			page, err := readEvents(queryCtx, token, scope, id, cursor, eventStreamPageSize)
			if err == nil && !time.Now().Before(until) {
				err = context.DeadlineExceeded
			}
			return page, until, err
		}
		page, authorizedUntil, err := read()
		if err != nil {
			var conflict *operations.EventCursorConflict
			if errors.As(err, &conflict) {
				w.Header().Set("Operation-Event-Last-Sequence", strconv.FormatInt(conflict.LastSequence, 10))
				if conflict.Diverged {
					w.Header().Set("Operation-Event-Cursor-Conflict", "diverged")
				}
				w.Header().Set("Preference-Applied", "operation-terminal-status")
				err = contract.NewErrorBuilder().Type(contract.TypeConflict).Message(conflict.Error()).Build()
			}
			writeOperationEventError(w, r, err, logger)
			return
		}
		if page.TerminalStatus != "" {
			if cursor.Fingerprint != "" {
				w.Header().Set("Operation-Event-Cursor-Verified", "true")
			}
			w.Header().Set("Operation-Status", page.TerminalStatus)
			w.Header().Set("Preference-Applied", "operation-terminal-status")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		controller := http.NewResponseController(w)
		if r.Method != http.MethodHead {
			if !slots.acquire(scope.Tenant) {
				w.Header().Set("Retry-After", strconv.FormatInt(int64(eventStreamPoll/time.Second), 10))
				writeOperationEventError(w, r, contract.NewErrorBuilder().Type(contract.TypeRateLimited).
					Message("tenant operation event stream capacity is busy").Build(), logger)
				return
			}
			defer slots.release(scope.Tenant)
			if err := controller.SetWriteDeadline(authorizedUntil); err != nil {
				writeOperationEventError(w, r, err, logger)
				return
			}
		}
		if cursor.Fingerprint != "" {
			w.Header().Set("Operation-Event-Cursor-Verified", "true")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Accel-Buffering", "no")
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		send := func(frame string, until time.Time) bool {
			if ctx.Err() != nil || !time.Now().Before(until) || controller.SetWriteDeadline(until) != nil {
				return false
			}
			if _, err := io.WriteString(w, frame); err != nil || controller.Flush() != nil {
				return false
			}
			return controller.SetWriteDeadline(time.Time{}) == nil
		}
		if !send("retry: 2000\n: connected\n\n", authorizedUntil) {
			return
		}
		reauthorize := time.NewTimer(time.Until(authorizedUntil))
		defer reauthorize.Stop()
		for written := 0; ; {
			for _, event := range page.Events {
				data, err := json.Marshal(event)
				if err != nil || !send(fmt.Sprintf("id: %d\nevent: operation\ndata: %s\n\n", event.Sequence, data), authorizedUntil) {
					return
				}
				cursor = operations.EventCursor{Sequence: event.Sequence, Fingerprint: event.CursorFingerprint}
				written++
				if written >= eventStreamPageSize {
					return
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-reauthorize.C:
			}
			page, authorizedUntil, err = read()
			if err != nil {
				if errors.Is(err, identity.ErrUnauthenticated) || errors.Is(err, identity.ErrForbidden) {
					send("event: access-revoked\ndata: {}\n\n", authorizedUntil)
				}
				return
			}
			if page.TerminalStatus != "" {
				return
			}
			reauthorize.Reset(time.Until(authorizedUntil))
		}
	})
}

func operationStreamCursor(r *http.Request) (operations.EventCursor, error) {
	var cursor operations.EventCursor
	if len(r.URL.RawQuery) > 32 {
		return cursor, operations.ErrInvalid
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return cursor, operations.ErrInvalid
	}
	after := values["after"]
	if len(values) > 1 || (r.URL.RawQuery != "" && len(after) != 1) {
		return cursor, operations.ErrInvalid
	}
	for _, field := range [][]string{after, r.Header.Values("Last-Event-ID")} {
		if len(field) == 0 {
			continue
		}
		if len(field) != 1 || len(field[0]) > 19 {
			return cursor, operations.ErrInvalid
		}
		parsed, err := strconv.ParseUint(field[0], 10, 63)
		if err != nil || strconv.FormatUint(parsed, 10) != field[0] {
			return cursor, operations.ErrInvalid
		}
		cursor.Sequence = int64(parsed)
	}
	return cursor, nil
}
