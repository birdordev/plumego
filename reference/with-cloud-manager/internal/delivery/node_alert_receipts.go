package delivery

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/pgstandby"
	"with-cloud-manager/internal/provider"
)

var ErrNodeAlertManifest = errors.New("invalid node alert receipt manifest")

type NodeAlertManifest struct {
	Sink           string           `json:"sink"`
	Tenant         string           `json:"tenant"`
	Project        string           `json:"project"`
	Account        string           `json:"account"`
	Site           string           `json:"site"`
	ClusterID      string           `json:"cluster_id"`
	AlertID        string           `json:"alert_id"`
	Deadline       time.Time        `json:"deadline"`
	MaximumDelayMS int64            `json:"maximum_delay_ms"`
	Opened         NodeAlertReceipt `json:"opened"`
	Resolved       NodeAlertReceipt `json:"resolved"`
}

type NodeAlertReceipt struct {
	DeliveryID string    `json:"delivery_id"`
	BodySHA256 string    `json:"body_sha256"`
	ReceivedAt time.Time `json:"received_at"`
}

type NodeAlertWindow struct {
	NodeUID     string
	BaselineAt  time.Time
	FailureAt   time.Time
	RecoveredAt time.Time
}

type NodeAlertReport struct {
	Sink      string               `json:"sink"`
	AlertID   string               `json:"alert_id"`
	NodeUID   string               `json:"node_uid"`
	CheckedAt time.Time            `json:"checked_at"`
	Passed    bool                 `json:"passed"`
	Issue     string               `json:"issue,omitempty"`
	Opened    *NodeAlertSettlement `json:"opened,omitempty"`
	Resolved  *NodeAlertSettlement `json:"resolved,omitempty"`
}

type NodeAlertSettlement struct {
	NodeAlertReceipt
	OccurredAt time.Time `json:"occurred_at"`
	SettledAt  time.Time `json:"settled_at"`
	Revision   int64     `json:"revision"`
	Attempts   int       `json:"attempts"`
	HTTPStatus int       `json:"http_status"`
}

func (m NodeAlertManifest) validate(dest Destination, window NodeAlertWindow) error {
	if dest.mail != nil || m.Sink != dest.id || m.Tenant != dest.tenant || m.Project != dest.project {
		return ErrBinding
	}
	if !identifier.MatchString(m.Account) || !identifier.MatchString(m.Site) ||
		!provider.ValidWorkloadUID(m.ClusterID) || !provider.ValidWorkloadUID(window.NodeUID) || !publicID.MatchString(m.AlertID) ||
		m.MaximumDelayMS <= 0 || m.Opened.DeliveryID == m.Resolved.DeliveryID ||
		window.BaselineAt.IsZero() || !window.BaselineAt.Before(window.FailureAt) ||
		!window.FailureAt.Before(window.RecoveredAt) || window.RecoveredAt.After(m.Deadline) {
		return ErrNodeAlertManifest
	}
	for _, receipt := range []NodeAlertReceipt{m.Opened, m.Resolved} {
		hash, err := hex.DecodeString(receipt.BodySHA256)
		if err != nil || len(hash) != sha256.Size || hex.EncodeToString(hash) != receipt.BodySHA256 ||
			!publicID.MatchString(receipt.DeliveryID) || receipt.ReceivedAt.IsZero() || receipt.ReceivedAt.After(m.Deadline) {
			return ErrNodeAlertManifest
		}
	}
	return nil
}

type nodeAlertLedger struct {
	rule, subject, kind, cluster, account, site, status, reason string
	opened, resolved                                            time.Time
	revision                                                    int64
}

// VerifyNodeAlertDelivery 从主库读取同一个告警的开启、恢复和两次投递结算。
func (s Store) VerifyNodeAlertDelivery(ctx context.Context, dest Destination, manifest NodeAlertManifest, window NodeAlertWindow) (NodeAlertReport, error) {
	if err := manifest.validate(dest, window); err != nil {
		return NodeAlertReport{}, err
	}
	report := NodeAlertReport{Sink: dest.id, AlertID: manifest.AlertID, NodeUID: window.NodeUID}
	err := pgstandby.WithPrimaryRead(ctx, s.db, func(tx *sql.Tx) error {
		if err := checkDestinationBinding(ctx, tx, dest); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, "SELECT transaction_timestamp()").Scan(&report.CheckedAt); err != nil {
			return err
		}
		report.CheckedAt = report.CheckedAt.UTC()
		if manifest.Deadline.After(report.CheckedAt) {
			return ErrNodeAlertManifest
		}
		return report.verify(ctx, tx, manifest, window)
	})
	if err != nil {
		return NodeAlertReport{}, err
	}
	return report, nil
}

func (r *NodeAlertReport) verify(ctx context.Context, tx *sql.Tx, m NodeAlertManifest, window NodeAlertWindow) error {
	var ledger nodeAlertLedger
	var resolved sql.NullTime
	err := tx.QueryRowContext(ctx, `SELECT rule,subject_id,resource_kind,COALESCE(asset_id,''),account_id,region,source_status,
		COALESCE(resolution_reason,''),opened_at,resolved_at,revision
		FROM cmp_project_alerts WHERE (tenant_id,project_id,alert_id)=($1,$2,$3::uuid)`, m.Tenant, m.Project, m.AlertID).Scan(
		&ledger.rule, &ledger.subject, &ledger.kind, &ledger.cluster, &ledger.account, &ledger.site, &ledger.status,
		&ledger.reason, &ledger.opened, &resolved, &ledger.revision)
	if errors.Is(err, sql.ErrNoRows) {
		r.Issue = "alert_missing"
		return nil
	}
	if err != nil {
		return err
	}
	ledger.opened = ledger.opened.UTC()
	ledger.resolved = resolved.Time.UTC()
	scope, target, _ := strings.Cut(ledger.subject, "/")
	if scope == "" || target != m.ClusterID+"/"+window.NodeUID ||
		ledger.rule != alerts.KubernetesNodeNotReadyRule || ledger.kind != "kubernetes-cluster" ||
		ledger.cluster != m.ClusterID || ledger.account != m.Account || ledger.site != m.Site || ledger.status != "not_ready" {
		r.Issue = "alert_target_mismatch"
		return nil
	}
	if !resolved.Valid || ledger.reason != "aligned" {
		r.Issue = "node_recovery_unconfirmed"
		return nil
	}
	const clockSkew = 30 * time.Second
	if ledger.opened.Before(window.BaselineAt) || ledger.opened.After(window.RecoveredAt.Add(clockSkew)) ||
		ledger.resolved.Before(window.FailureAt.Add(-clockSkew)) || ledger.resolved.Before(ledger.opened) ||
		ledger.resolved.After(m.Deadline) {
		r.Issue = "alert_outside_drill_window"
		return nil
	}

	open, issue, err := readNodeAlertSettlement(ctx, tx, m, ledger, "project.alert.opened", "", ledger.opened, m.Opened)
	if err != nil {
		return err
	}
	r.Opened = open
	if issue != "" {
		r.Issue = "opened_" + issue
		return nil
	}
	recovery, issue, err := readNodeAlertSettlement(ctx, tx, m, ledger, "project.alert.resolved", ledger.reason, ledger.resolved, m.Resolved)
	if err != nil {
		return err
	}
	r.Resolved = recovery
	if issue != "" {
		r.Issue = "resolved_" + issue
		return nil
	}
	if recovery.Revision <= open.Revision || recovery.Revision > ledger.revision {
		r.Issue = "alert_revision_mismatch"
		return nil
	}
	r.Passed = true
	return nil
}

type nodeAlertEvent struct {
	ID               string    `json:"id"`
	Version          int       `json:"schema_version"`
	Type             string    `json:"type"`
	OccurredAt       time.Time `json:"occurred_at"`
	Tenant           string    `json:"tenant"`
	Project          string    `json:"project"`
	AlertID          string    `json:"alert_id"`
	Revision         int64     `json:"revision"`
	Rule             string    `json:"rule"`
	Subject          string    `json:"subject_id"`
	Kind             string    `json:"resource_kind"`
	Account          string    `json:"account"`
	Site             string    `json:"region"`
	Status           string    `json:"source_status"`
	Cluster          string    `json:"asset_id"`
	ResolutionReason string    `json:"resolution_reason"`
}

func readNodeAlertSettlement(ctx context.Context, tx *sql.Tx, m NodeAlertManifest, ledger nodeAlertLedger, eventType, reason string,
	occurred time.Time, receipt NodeAlertReceipt) (*NodeAlertSettlement, string, error) {
	var body []byte
	var attempts, httpStatus int
	var settled sql.NullTime
	err := tx.QueryRowContext(ctx, `SELECT body,delivered_at,attempts,COALESCE(http_status,0)
		FROM cmp_operation_event_outbox WHERE (sink_id,public_id,alert_id,event_type)=($1,$2::uuid,$3::uuid,$4)`,
		m.Sink, receipt.DeliveryID, m.AlertID, eventType).Scan(&body, &settled, &attempts, &httpStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "delivery_missing", nil
	}
	if err != nil {
		return nil, "", err
	}
	if !settled.Valid || attempts < 1 || httpStatus < 200 || httpStatus >= 300 {
		return nil, "delivery_unconfirmed", nil
	}
	digest := sha256.Sum256(body)
	if hex.EncodeToString(digest[:]) != receipt.BodySHA256 {
		return nil, "body_digest_mismatch", nil
	}
	var event nodeAlertEvent
	if err := json.Unmarshal(body, &event); err != nil {
		return nil, "", err
	}
	if event.ID != receipt.DeliveryID || event.Version != 1 || event.Type != eventType ||
		!event.OccurredAt.Equal(occurred) || event.Tenant != m.Tenant || event.Project != m.Project ||
		event.AlertID != m.AlertID || event.Revision <= 0 || event.Rule != ledger.rule || event.Subject != ledger.subject ||
		event.Kind != ledger.kind || event.Account != ledger.account || event.Site != ledger.site ||
		event.Status != ledger.status || event.Cluster != ledger.cluster || event.ResolutionReason != reason {
		return nil, "event_mismatch", nil
	}
	const clockSkew = 30 * time.Second
	if settled.Time.Before(occurred) || settled.Time.After(m.Deadline) || settled.Time.Sub(occurred).Milliseconds() > m.MaximumDelayMS ||
		receipt.ReceivedAt.Before(occurred.Add(-clockSkew)) || receipt.ReceivedAt.After(settled.Time.Add(clockSkew)) {
		return nil, "delivery_outside_window", nil
	}
	receipt.ReceivedAt = receipt.ReceivedAt.UTC()
	return &NodeAlertSettlement{NodeAlertReceipt: receipt, OccurredAt: occurred, SettledAt: settled.Time.UTC(),
		Revision: event.Revision, Attempts: attempts, HTTPStatus: httpStatus}, "", nil
}
