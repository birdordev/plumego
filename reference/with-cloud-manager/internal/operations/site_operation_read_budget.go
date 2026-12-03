package operations

import (
	"context"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/provider"
)

// WithSiteOperationReadBudget meters Kubernetes site reads made by worker connectors.
func (s Store) WithSiteOperationReadBudget() Store {
	s.meterSiteReads = true
	return s
}

func (s Store) configureSiteOperationRead(task mq.Task, w work, preflight bool, client any) error {
	if !s.meterSiteReads || w.binding.Provider != provider.KubernetesSite {
		return nil
	}
	metered, ok := client.(interface {
		SetReadBudget(func(context.Context, bool) error)
	})
	if !ok {
		return &provider.Failure{Kind: provider.Unsupported}
	}
	target := operationTarget{account: w.Account, region: w.Region, action: w.Action, binding: w.binding, preflight: preflight}
	metered.SetReadBudget(func(ctx context.Context, identityCheck bool) error {
		return s.checkReadBudget(ctx, task, target, identityCheck)
	})
	return nil
}

func (s Store) blockedSiteOperationRead(w work) error {
	if s.meterSiteReads && s.readBudget != nil && w.binding.Provider == provider.KubernetesSite {
		return s.readBudget.blocked
	}
	return nil
}
