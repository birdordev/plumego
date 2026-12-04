package cloud

import (
	"context"
	"strconv"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/identity"
)

func redfishSubscriptionRecoveryArgs(args []string) controller.RedfishSubscriptionRecovery {
	revision, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || strconv.FormatInt(revision, 10) != args[0] {
		return controller.RedfishSubscriptionRecovery{}
	}
	return controller.RedfishSubscriptionRecovery{Revision: revision, Evidence: args[1]}
}

func (c *redfishSubscriptionCommand) prepare(ctx context.Context, action string, input controller.RedfishSubscriptionRecovery) (
	controller.RedfishSubscriptionState, identity.Permission, bool, error) {
	if action == "approve-recovery" {
		binding, state, settled, err := c.store.ReadRedfishSubscriptionReview(ctx, c.target, c.operatorToken, input)
		c.binding = binding
		return state, identity.Approve, settled, err
	}
	binding, state, startedAt, err := c.store.ReadRedfishEventSubscription(ctx, c.target, c.operatorToken)
	c.binding, c.startedAt = binding, startedAt
	return state, identity.Manage, false, err
}

func (c redfishSubscriptionCommand) approveRecovery(ctx context.Context, input controller.RedfishSubscriptionRecovery,
	before controller.RedfishSubscriptionState) (redfishSubscriptionReport, error) {
	if before.Phase == controller.RedfishSubscriptionCreating {
		member, err := c.remote.Find(ctx, c.target.Destination)
		if err != nil {
			return redfishSubscriptionReport{}, err
		}
		if member != "" {
			return redfishSubscriptionReport{}, identity.ErrAccountConflict
		}
	} else {
		present, err := c.remote.Confirm(ctx, before.Member, c.target.Destination)
		if err != nil {
			return redfishSubscriptionReport{}, err
		}
		if !present {
			return redfishSubscriptionReport{}, identity.ErrAccountConflict
		}
	}
	state, err := c.store.FinishRedfishSubscriptionRecovery(ctx, c.target, c.operatorToken, input, c.binding, before)
	return c.report(state), err
}
