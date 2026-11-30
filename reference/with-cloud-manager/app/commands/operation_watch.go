package commands

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/internal/operations"
)

const (
	watchRequestTimeout = 12 * time.Second
	watchRetryDelay     = 2 * time.Second
	watchLineLimit      = 4096
	watchFrameLimit     = 8192
)

var errInvalidWatchStream = errors.New("invalid operation event stream")
var errWatchAccessRevoked = errors.New("operation event access was revoked")
var errWatchedOperationFailed = errors.New("operation reached failed state")

func runOperationWatch(ctx context.Context, base *url.URL, args []string, token string, output io.Writer, transport http.RoundTripper) error {
	if len(args) < 4 {
		return errors.New(operationsUsage)
	}
	plan, err := PlanOperationRequest(base, []string{"get", args[1], args[2], args[3]})
	if err != nil {
		return err
	}
	flags := flag.NewFlagSet("operations watch", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	after := flags.String("after", "0", "")
	timeout := flags.Duration("timeout", 10*time.Minute, "")
	if flags.Parse(args[4:]) != nil || flags.NArg() != 0 || *timeout <= 0 {
		return errors.New(operationsUsage)
	}
	initial, err := strconv.ParseInt(*after, 10, 64)
	if err != nil || initial < 0 || strconv.FormatInt(initial, 10) != *after {
		return errors.New(operationsUsage)
	}
	if !projecthttp.ValidToken(token) {
		return errors.New("a valid CLOUD_MANAGER_API_TOKEN is required")
	}

	target := plan.Target.JoinPath("events", "stream")
	target.RawQuery = url.Values{"after": {*after}}.Encode()
	client := projecthttp.NewClient(transport)
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	cursor := initial
	for ctx.Err() == nil {
		complete, err := connectOperationWatch(ctx, client, target, token, initial, &cursor, output)
		if err != nil || complete {
			return err
		}
		timer := time.NewTimer(watchRetryDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	return ctx.Err()
}

func connectOperationWatch(ctx context.Context, client *http.Client, target *url.URL, token string, initial int64, cursor *int64, output io.Writer) (bool, error) {
	window, cancel := context.WithTimeout(ctx, watchRequestTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(window, http.MethodGet, target.String(), nil)
	if err != nil {
		return false, errors.New("invalid operation watch request")
	}
	request.Header.Set("Accept", "text/event-stream")
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Prefer", "operation-terminal-status")
	if *cursor > initial {
		request.Header.Set("Last-Event-ID", strconv.FormatInt(*cursor, 10))
	}
	response, err := client.Do(request)
	if err != nil {
		var verification *tls.CertificateVerificationError
		if errors.As(err, &verification) {
			return false, errors.New("operation event stream TLS verification failed")
		}
		return false, nil
	}
	defer func() { _ = response.Body.Close() }()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusNoContent:
		statuses := response.Header.Values("Operation-Status")
		if *cursor == 0 || len(statuses) != 1 {
			return false, errInvalidWatchStream
		}
		switch statuses[0] {
		case "succeeded":
			return true, nil
		case "failed":
			return false, errWatchedOperationFailed
		default:
			return false, errInvalidWatchStream
		}
	case http.StatusConflict:
		values := response.Header.Values("Operation-Event-Last-Sequence")
		if len(values) == 0 {
			return false, &projecthttp.StatusError{Status: response.StatusCode}
		}
		if len(values) != 1 {
			return false, errInvalidWatchStream
		}
		latest, err := strconv.ParseInt(values[0], 10, 64)
		if err != nil || latest < 0 || latest >= *cursor || strconv.FormatInt(latest, 10) != values[0] {
			return false, errInvalidWatchStream
		}
		return false, fmt.Errorf("operation event cursor %d is ahead of available history (last sequence %d). Reread operation history before resuming", *cursor, latest)
	case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return false, nil
	default:
		return false, &projecthttp.StatusError{Status: response.StatusCode}
	}
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || media != "text/event-stream" {
		return false, errInvalidWatchStream
	}
	return consumeOperationWatch(response.Body, cursor, output)
}

type operationWatchFrame struct {
	id, name, data string
	size           int
}

func consumeOperationWatch(body io.Reader, cursor *int64, output io.Writer) (bool, error) {
	reader := bufio.NewReaderSize(body, watchLineLimit)
	var frame operationWatchFrame
	var previous int64
	for {
		line, err := reader.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			return false, errInvalidWatchStream
		}
		if err != nil {
			// On disconnect, keep the cursor of the last fully written frame; the server resumes any incomplete frame on the next read.
			return false, nil
		}
		text := strings.TrimRight(string(line), "\r\n")
		if text != "" {
			if !frame.readLine(text, len(line)) {
				return false, errInvalidWatchStream
			}
			continue
		}
		complete, err := frame.emit(cursor, &previous, output)
		if err != nil || complete {
			return complete, err
		}
		frame = operationWatchFrame{}
	}
}

func (f *operationWatchFrame) readLine(line string, size int) bool {
	f.size += size
	if f.size > watchFrameLimit {
		return false
	}
	field, value, _ := strings.Cut(line, ":")
	value = strings.TrimPrefix(value, " ")
	switch field {
	case "id":
		if f.id != "" || value == "" {
			return false
		}
		f.id = value
	case "event":
		if f.name != "" || value == "" {
			return false
		}
		f.name = value
	case "data":
		if f.data != "" {
			f.data += "\n"
		}
		f.data += value
	}
	return true
}

func (f operationWatchFrame) emit(cursor, previous *int64, output io.Writer) (bool, error) {
	switch f.name {
	case "":
		if f.id == "" && f.data == "" {
			return false, nil
		}
	case "access-revoked":
		return false, errWatchAccessRevoked
	case "operation":
		var event operations.OperationEvent
		if json.Unmarshal([]byte(f.data), &event) == nil && event.Sequence > 0 && f.id == strconv.FormatInt(event.Sequence, 10) &&
			event.Sequence >= *previous && !event.RecordedAt.IsZero() && validWatchedOperationStatus(event.Status) {
			*previous = event.Sequence
			if event.Sequence <= *cursor {
				return false, nil
			}
			return emitWatchedOperation(event, cursor, output)
		}
	}
	return false, errInvalidWatchStream
}

func validWatchedOperationStatus(status string) bool {
	switch status {
	case "awaiting_approval", "queued", "applying", "observing", "succeeded", "failed", "needs_review":
		return true
	default:
		return false
	}
}

func emitWatchedOperation(event operations.OperationEvent, cursor *int64, output io.Writer) (bool, error) {
	data, err := json.Marshal(event)
	if err != nil {
		return false, errInvalidWatchStream
	}
	data = append(data, '\n')
	n, err := output.Write(data)
	if err != nil {
		return false, err
	}
	if n != len(data) {
		return false, io.ErrShortWrite
	}
	*cursor = event.Sequence
	if event.Status == "failed" {
		return false, errWatchedOperationFailed
	}
	return event.Status == "succeeded", nil
}
