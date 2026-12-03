package inventory

import (
	"context"
	"errors"
	"time"

	"with-cloud-manager/internal/provider"
)

const (
	InventoryScanObservationEvent = "inventory_scan_observation"
	ScanCompleted                 = "completed"
	ScanCursorLoop                = "cursor_loop"
)

type ScanObservation struct {
	Tenant             string        `json:"tenant"`
	Account            string        `json:"account"`
	Provider           string        `json:"provider"`
	Region             string        `json:"region"`
	Kind               provider.Kind `json:"kind"`
	ScopeID            int64         `json:"scope_id"`
	Fence              int64         `json:"fence"`
	Generation         int64         `json:"generation"`
	CredentialRevision int64         `json:"credential_revision"`
	Outcome            string        `json:"outcome"`
	ObservedAt         time.Time     `json:"observed_at"`
	Continuation       bool          `json:"continuation"`
	CheckpointReset    bool          `json:"checkpoint_reset"`
	HTTPStatus         int           `json:"http_status,omitempty"`
}

// WithScanObserver 设置可选的只读盘点观测回调。并行扫描可能同时调用它。
func (s Store) WithScanObserver(observe func(ScanObservation)) Store {
	s.observeScan = observe
	return s
}

func (s Store) reportScanOutcome(ctx context.Context, claim Claim, done, reset bool, cause error) {
	if s.observeScan == nil {
		return
	}
	outcome := scanObservedOutcome(done, reset, cause)
	if outcome == "" {
		return
	}
	event := ScanObservation{ScopeID: claim.id, Fence: claim.fence, Generation: claim.generation,
		Outcome: outcome, Continuation: claim.cursor != "", CheckpointReset: reset}
	var failure *provider.Failure
	if errors.As(cause, &failure) {
		event.HTTPStatus = failure.HTTPStatus
	}
	read, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	// 只在主库仍能证明本次扫描的检查点或完成提交时输出证据。
	err := s.db.QueryRowContext(read, `SELECT s.tenant_id,s.account_id,a.provider,s.region,s.kind,s.credential_revision,clock_timestamp()
		FROM cmp_inventory_scopes AS s JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
		WHERE NOT pg_is_in_recovery() AND (s.scope_id,s.fence,s.generation)=($1,$2,$3)
			AND a.credential_revision=s.credential_revision AND a.mode IN ('read_only','write_enabled')
			AND CASE WHEN $4='completed' THEN NOT s.running AND s.completed_at IS NOT NULL AND s.completed_credential_revision=s.credential_revision
				WHEN $5 THEN NOT s.running AND s.cursor=''
				ELSE s.running AND s.cursor=$6 END`, claim.id, claim.fence, claim.generation, outcome, reset, claim.cursor).
		Scan(&event.Tenant, &event.Account, &event.Provider, &event.Region, &event.Kind, &event.CredentialRevision, &event.ObservedAt)
	if err == nil {
		event.ObservedAt = event.ObservedAt.UTC()
		s.observeScan(event)
	}
}

func scanObservedOutcome(done, reset bool, cause error) string {
	switch {
	case done && cause == nil:
		return ScanCompleted
	case reset && errors.Is(cause, provider.ErrInventoryCursorLoop):
		return ScanCursorLoop
	case reset && provider.IsFailure(cause, provider.ExpiredCursor):
		return string(provider.ExpiredCursor)
	case reset && provider.IsRemoteAuthorizationDenial(cause):
		return string(provider.Unauthorized)
	case !reset && provider.IsFailure(cause, provider.Throttled):
		return string(provider.Throttled)
	case !reset && provider.IsFailure(cause, provider.Transient):
		return string(provider.Transient)
	default:
		return ""
	}
}
