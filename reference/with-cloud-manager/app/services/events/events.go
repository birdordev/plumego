package events

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/pgstandby"
)

func RunEventCommand(ctx context.Context, db *sql.DB, args []string, profile string, in io.Reader, out io.Writer) error {
	var configs []delivery.Config
	if err := cloud.LoadPrivateProfile(profile, &configs); err != nil {
		return err
	}
	configured := make(map[string]delivery.Destination, len(configs))
	destinations := make([]delivery.Destination, 0, len(configs))
	for _, cfg := range configs {
		destination, err := delivery.NewDestination(cfg)
		if err != nil {
			return err
		}
		if _, duplicate := configured[cfg.ID]; duplicate {
			return delivery.ErrBinding
		}
		configured[cfg.ID] = destination
		destinations = append(destinations, destination)
	}
	store := delivery.NewStore(db)
	lookup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if args[0] == "event-publisher" {
		publisher, err := delivery.NewPublisher(lookup, store, destinations, nil)
		if err != nil {
			return safeDeliveryError(err)
		}
		if len(args) == 2 {
			return safeDeliveryError(publisher.RunLane(ctx, delivery.PublisherLane(args[1])))
		}
		return safeDeliveryError(publisher.Run(ctx))
	}
	dest, exists := configured[args[1]]
	if !exists {
		return delivery.ErrBinding
	}
	return safeDeliveryError(manageEventSink(lookup, store, dest, args, in, out))
}

func manageEventSink(ctx context.Context, store delivery.Store, dest delivery.Destination, args []string, in io.Reader, out io.Writer) error {
	switch args[0] {
	case "event-register":
		return store.Register(ctx, dest)
	case "event-disable":
		return store.Disable(ctx, dest)
	case "event-retry":
		return store.Retry(ctx, dest, args[2])
	case "event-failures":
		events, err := store.Failures(ctx, dest)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(events)
	case "event-verify-node-alert":
		return verifyNodeAlertReceipts(ctx, store, dest, in, out)
	case "event-reconcile":
		return reconcileEventReceipts(ctx, store, dest, in, out)
	case "event-backfill-terminal":
		return backfillTerminal(ctx, store, dest, args[2:], out)
	case "event-backfill-tickets":
		limit := delivery.TicketBackfillLimit
		if len(args) != 2 {
			if len(args) != 4 || args[2] != "--limit" {
				return delivery.ErrTicketBackfillLimit
			}
			value, err := strconv.Atoi(args[3])
			if err != nil {
				return delivery.ErrTicketBackfillLimit
			}
			limit = value
		}
		queued, err := store.BackfillChangeTickets(ctx, dest, limit)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(struct {
			Queued int64 `json:"queued"`
		}{Queued: queued})
	}
	return errors.New("invalid event command")
}

var ErrEventReconciliationIncomplete = errors.New("terminal receipt reconciliation found differences")

func reconcileEventReceipts(ctx context.Context, store delivery.Store, dest delivery.Destination, in io.Reader, out io.Writer) error {
	raw, err := projecthttp.ReadInput(in, 1<<20)
	if err != nil {
		return delivery.ErrReceiptManifest
	}
	var manifest delivery.ReceiptManifest
	if !models.DecodeUniqueJSONObject(raw, &manifest, true) {
		return delivery.ErrReceiptManifest
	}
	report, err := store.ReconcileTerminalReceipts(ctx, dest, manifest)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(out).Encode(report); err != nil {
		return err
	}
	if !report.Clean {
		return ErrEventReconciliationIncomplete
	}
	return nil
}

func safeDeliveryError(err error) error {
	if errors.Is(err, pgstandby.ErrPrimaryRequired) {
		return pgstandby.ErrPrimaryRequired
	}
	if err == nil || errors.Is(err, delivery.ErrBinding) || errors.Is(err, delivery.ErrNotFailed) ||
		errors.Is(err, delivery.ErrReceiptManifest) || errors.Is(err, delivery.ErrReconcileWindowTooLarge) ||
		errors.Is(err, delivery.ErrNodeAlertManifest) || errors.Is(err, errNodeAlertDeliveryUnverified) ||
		errors.Is(err, delivery.ErrTicketBackfillLimit) || errors.Is(err, delivery.ErrTerminalBackfillInput) || errors.Is(err, ErrEventReconciliationIncomplete) {
		return err
	}
	return errors.New("event delivery is unavailable")
}
