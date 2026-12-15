package localruntime

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/internal/identity"
)

type ConnectorPreflightState struct {
	ID        string         `json:"id"`
	Status    string         `json:"status"`
	ExpiresAt time.Time      `json:"expires_at"`
	Plan      *OperationPlan `json:"plan,omitempty"`
}

type connectorPreflightClaim[I any] struct {
	Work  *I     `json:"work,omitempty"`
	Lease string `json:"lease,omitempty"`
}

type connectorPreflightReceipt struct {
	Plan   *OperationPlan `json:"plan,omitempty"`
	Lease  string         `json:"lease"`
	Status string         `json:"status"`
}

type preflightCatalog interface {
	valid() bool
	empty() bool
}

type preflightInput[C preflightCatalog] interface {
	valid() bool
	matches(C) bool
	matchesPlan(OperationPlan) bool
	matchesCatalogPlan(C, OperationPlan) bool
	preflightID() string
}

type connectorPreflights[C preflightCatalog, I preflightInput[C]] struct {
	table, catalog, events string
	renewable              bool
	checkInput             func(context.Context, *sql.Tx, identity.Scope, string, C, I) error
	claimAliases           func(C) map[string][]string
}

func (f connectorPreflights[C, I]) lifetimeSeconds() int {
	if f.renewable {
		return 2 * 60 * 60
	}
	return 3 * 60
}

func (r connectorPreflightReceipt) valid() bool {
	if !validConnectorPreflightLease(r.Lease) {
		return false
	}
	switch r.Status {
	case "ready":
		return r.Plan != nil && r.Plan.valid()
	case "ineligible", "unavailable":
		return r.Plan == nil
	default:
		return false
	}
}

func validConnectorPreflightLease(lease string) bool {
	return len(lease) >= 24 && validLabel.MatchString(lease)
}
