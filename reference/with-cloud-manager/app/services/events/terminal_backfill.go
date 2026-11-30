package events

import (
	"context"
	"encoding/json"
	"io"
	"strconv"
	"time"

	"with-cloud-manager/internal/delivery"
)

func ValidTerminalBackfillArgs(args []string) bool {
	return (len(args) == 4 || (len(args) == 6 && args[4] == "--limit")) && args[0] == "--from" && args[2] == "--until"
}

func backfillTerminal(ctx context.Context, store delivery.Store, dest delivery.Destination, args []string, out io.Writer) error {
	if !ValidTerminalBackfillArgs(args) {
		return delivery.ErrTerminalBackfillInput
	}
	from, fromErr := time.Parse(time.RFC3339Nano, args[1])
	until, untilErr := time.Parse(time.RFC3339Nano, args[3])
	if fromErr != nil || untilErr != nil {
		return delivery.ErrTerminalBackfillInput
	}
	limit := delivery.DefaultTerminalBackfillLimit
	if len(args) == 6 {
		value, err := strconv.Atoi(args[5])
		if err != nil {
			return delivery.ErrTerminalBackfillInput
		}
		limit = value
	}
	queued, err := store.BackfillTerminalEvents(ctx, dest, delivery.ReceiptCoverage{From: from, Until: until}, limit)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(struct {
		Queued int64 `json:"queued"`
	}{Queued: queued})
}
