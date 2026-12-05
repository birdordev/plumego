package cloud

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

const (
	RedfishEventTokenEnv     = "CLOUD_MANAGER_REDFISH_EVENT_TOKEN"
	RedfishSubscriptionUsage = "redfish-subscription {status|enable|disable} TENANT PROJECT ACCOUNT SITE|" +
		"redfish-subscription {request-recovery|approve-recovery} TENANT PROJECT ACCOUNT SITE REVISION EVIDENCE_SHA256"
)

type redfishSubscriptionCommand struct {
	store         controller.Store
	target        controller.RedfishSubscriptionTarget
	binding       identity.CloudAccountBinding
	operatorToken string
	remote        redfish.EventSubscriptions
	startedAt     time.Time
}

type redfishSubscriptionReport struct {
	Status         string `json:"status"`
	Revision       int64  `json:"revision,string"`
	SubscriptionID string `json:"subscription_id,omitempty"`
}

func ValidRedfishSubscriptionArgs(args []string) bool {
	if len(args) < 5 {
		return false
	}
	for _, arg := range args[1:5] {
		if !models.ValidRequestSegment(arg) {
			return false
		}
	}
	switch args[0] {
	case "status", "enable", "disable":
		return len(args) == 5
	case "request-recovery", "approve-recovery":
		return len(args) == 7 && redfishSubscriptionRecoveryArgs(args[5:]).Valid()
	default:
		return false
	}
}

func RunRedfishSubscription(parent context.Context, db *sql.DB, args []string, profilePath, apiURL, token, deliveryToken string,
	output io.Writer, transport http.RoundTripper) (retErr error) {
	if !ValidRedfishSubscriptionArgs(args) {
		return errors.New("usage: cloud-manager " + RedfishSubscriptionUsage)
	}
	base, err := projecthttp.BaseURL(apiURL)
	if err != nil || base.Scheme != "https" {
		return errors.New("the Redfish event destination requires an HTTPS cloud manager URL")
	}
	target := controller.RedfishSubscriptionTarget{
		Scope: identity.Scope{Tenant: args[1], Project: args[2]}, Account: args[3], Site: args[4],
		Destination: base.JoinPath("v1", "tenants", args[1], "projects", args[2], "cloud-accounts", args[3], "inventory-events", "redfish").String(),
	}
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	store := controller.NewStore(db)
	var input controller.RedfishSubscriptionRecovery
	if len(args) == 7 {
		input = redfishSubscriptionRecoveryArgs(args[5:])
	}
	if args[0] == "request-recovery" {
		if err := store.RequestRedfishSubscriptionRecovery(ctx, target, token, input); err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(redfishSubscriptionReport{Status: "recovery_requested", Revision: input.Revision})
	}
	command := redfishSubscriptionCommand{store: store, target: target, operatorToken: token}
	state, permission, settled, err := command.prepare(ctx, args[0], input)
	if err != nil {
		return err
	}
	if settled {
		return json.NewEncoder(output).Encode(command.report(state))
	}
	var profile RedfishProfile
	if err := LoadPrivateProfile(profilePath, &profile); err != nil {
		return err
	}
	binding := command.binding
	if !profile.matches(binding, false) || profile.Site != target.Site {
		return identity.ErrForbidden
	}
	client, err := redfish.ConnectWithReadBudget(ctx, profile.Config, transport, store.RedfishSubscriptionReadGuard(target, token, binding, permission))
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, client.Close(ctx)) }()
	command.remote, err = client.EventSubscriptions(ctx)
	if err != nil {
		return err
	}
	var result redfishSubscriptionReport
	if args[0] == "approve-recovery" {
		result, err = command.approveRecovery(ctx, input, state)
	} else {
		result, err = command.run(ctx, args[0], deliveryToken, state)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(result)
}

func (c redfishSubscriptionCommand) run(ctx context.Context, operation, deliveryToken string, state controller.RedfishSubscriptionState) (redfishSubscriptionReport, error) {
	switch state.Phase {
	case controller.RedfishSubscriptionCreating, controller.RedfishSubscriptionDeleting:
		return c.observe(ctx, state)
	case controller.RedfishSubscriptionAbsent:
		if operation == "disable" {
			return c.report(state), nil
		}
		member, err := c.remote.Find(ctx, c.target.Destination)
		if err != nil {
			return redfishSubscriptionReport{}, err
		}
		if member != "" {
			result := c.report(state)
			result.Status, result.SubscriptionID = "unmanaged", path.Base(member)
			return result, nil
		}
		if operation == "enable" {
			return c.enable(ctx, state, deliveryToken)
		}
	case controller.RedfishSubscriptionActive:
		if operation == "disable" {
			return c.disable(ctx, state)
		}
		present, err := c.remote.Confirm(ctx, state.Member, c.target.Destination)
		if err != nil {
			return redfishSubscriptionReport{}, err
		}
		if !present {
			result := c.report(state)
			result.Status = "missing"
			return result, nil
		}
	}
	return c.report(state), nil
}

func (c redfishSubscriptionCommand) enable(ctx context.Context, state controller.RedfishSubscriptionState, deliveryToken string) (redfishSubscriptionReport, error) {
	create, err := c.remote.PrepareCreate(c.target.Destination, deliveryToken)
	if err != nil {
		return redfishSubscriptionReport{}, err
	}
	armed, err := c.change(ctx, deliveryToken, state, controller.RedfishSubscriptionCreating, "")
	if err != nil {
		return redfishSubscriptionReport{}, err
	}
	member, err := create(ctx, c.subscriptionDispatchGuard(armed, deliveryToken))
	if err != nil {
		return redfishSubscriptionReport{}, c.revertRejectedDispatch(ctx, armed, state, err)
	}
	return c.record(ctx, armed, controller.RedfishSubscriptionActive, member)
}

func (c redfishSubscriptionCommand) disable(ctx context.Context, state controller.RedfishSubscriptionState) (redfishSubscriptionReport, error) {
	remove, err := c.remote.PrepareDelete(ctx, state.Member, c.target.Destination)
	if err != nil && !provider.IsFailure(err, provider.Absent) {
		return redfishSubscriptionReport{}, err
	}
	armed, err := c.change(ctx, "", state, controller.RedfishSubscriptionDeleting, state.Member)
	if err != nil {
		return redfishSubscriptionReport{}, err
	}
	if remove != nil {
		if err := remove(ctx, c.subscriptionDispatchGuard(armed, "")); err != nil {
			return redfishSubscriptionReport{}, c.revertRejectedDispatch(ctx, armed, state, err)
		}
	}
	return c.observe(ctx, armed)
}

func (c redfishSubscriptionCommand) observe(ctx context.Context, state controller.RedfishSubscriptionState) (redfishSubscriptionReport, error) {
	if state.Phase == controller.RedfishSubscriptionCreating {
		member, err := c.remote.Find(ctx, c.target.Destination)
		if err != nil {
			return redfishSubscriptionReport{}, err
		}
		if member != "" {
			return c.record(ctx, state, controller.RedfishSubscriptionActive, member)
		}
	} else {
		present, err := c.remote.Confirm(ctx, state.Member, c.target.Destination)
		if err != nil {
			return redfishSubscriptionReport{}, err
		}
		if !present {
			return c.record(ctx, state, controller.RedfishSubscriptionAbsent, "")
		}
	}
	return c.report(state), nil
}

func (c redfishSubscriptionCommand) change(ctx context.Context, deliveryToken string, before controller.RedfishSubscriptionState,
	phase controller.RedfishSubscriptionPhase, member string) (controller.RedfishSubscriptionState, error) {
	return c.store.ChangeRedfishEventSubscription(ctx, c.target, c.operatorToken, deliveryToken, c.binding, c.startedAt, before,
		controller.RedfishSubscriptionState{Phase: phase, Member: member})
}

func (c redfishSubscriptionCommand) record(ctx context.Context, before controller.RedfishSubscriptionState,
	phase controller.RedfishSubscriptionPhase, member string) (redfishSubscriptionReport, error) {
	state, err := c.change(context.WithoutCancel(ctx), "", before, phase, member)
	return c.report(state), err
}

func (c redfishSubscriptionCommand) subscriptionDispatchGuard(armed controller.RedfishSubscriptionState, deliveryToken string) func(context.Context) error {
	return func(ctx context.Context) error {
		return c.store.AuthorizeRedfishSubscriptionDispatch(ctx, c.target, c.operatorToken, deliveryToken, c.binding, c.startedAt, armed)
	}
}

func (c redfishSubscriptionCommand) revertRejectedDispatch(ctx context.Context, armed, original controller.RedfishSubscriptionState, failure error) error {
	if !errors.Is(failure, redfish.ErrSubscriptionNotSent) && !errors.Is(failure, redfish.ErrSubscriptionRejected) {
		return failure
	}
	_, err := c.change(context.WithoutCancel(ctx), "", armed, original.Phase, original.Member)
	return errors.Join(failure, err)
}

func (c redfishSubscriptionCommand) report(state controller.RedfishSubscriptionState) redfishSubscriptionReport {
	result := redfishSubscriptionReport{Status: string(state.Phase), Revision: state.Revision}
	if state.Member != "" {
		result.SubscriptionID = path.Base(state.Member)
	}
	return result
}
