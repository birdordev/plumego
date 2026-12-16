package alerts

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
)

const DeliveryRetriesMigration = "0420_project_alert_delivery_retries"

var ErrDeliveryRetryConflict = errors.New("alert delivery failure changed or is no longer eligible for retry")

var deliverySinkID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

type AlertDeliveryQuery struct {
	Cursor    string
	Limit     int
	History   bool
	Reference string
	Sink      string
}

type AlertDeliveryPage struct {
	Items []AlertDeliveryFailure `json:"items"`
	Next  string                 `json:"next,omitempty"`
}

type AlertDeliveryFailure struct {
	Sink           string     `json:"sink"`
	ID             string     `json:"id"`
	AlertID        string     `json:"alert_id"`
	Topic          string     `json:"topic"`
	Channel        string     `json:"channel"`
	Rule           string     `json:"rule"`
	Attempts       int        `json:"attempts"`
	FailedAt       time.Time  `json:"failed_at"`
	Reason         string     `json:"reason"`
	HTTPStatus     *int       `json:"http_status,omitempty"`
	RetryAvailable bool       `json:"retry_available"`
	RequeuedAt     *time.Time `json:"requeued_at,omitempty"`
	DeliveryStatus string     `json:"delivery_status"`
}

type deliveryCursor struct {
	at       time.Time
	sink, id string
	failedAt time.Time
}

func (q AlertDeliveryQuery) position() (deliveryCursor, error) {
	if q.Limit < 1 || q.Limit > 100 || len(q.Cursor) > 512 ||
		q.Reference != "" && !alertReference.MatchString(q.Reference) || q.Sink != "" && !deliverySinkID.MatchString(q.Sink) {
		return deliveryCursor{}, ErrInvalid
	}
	if q.Cursor == "" {
		return deliveryCursor{}, nil
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(q.Cursor)
	parts := strings.Split(string(raw), "|")
	if err != nil || (len(parts) != 5 && len(parts) != 7) || strings.Join(parts[5:], "|") != q.selection() ||
		parts[0] != q.view() || !deliverySinkID.MatchString(parts[2]) || !alertID.MatchString(parts[3]) {
		return deliveryCursor{}, ErrInvalid
	}
	at, err := time.Parse(time.RFC3339Nano, parts[1])
	failed, failureErr := time.Parse(time.RFC3339Nano, parts[4])
	if err != nil || failureErr != nil || !validDeliveryTime(at) || !validDeliveryTime(failed) || !q.History && !at.Equal(failed) {
		return deliveryCursor{}, ErrInvalid
	}
	return deliveryCursor{at: at.UTC(), sink: parts[2], id: parts[3], failedAt: failed.UTC()}, nil
}

func (q AlertDeliveryQuery) view() string {
	if q.History {
		return "history"
	}
	return "failed"
}

func (q AlertDeliveryQuery) cursor(last AlertDeliveryFailure) string {
	at := last.FailedAt
	if q.History {
		at = *last.RequeuedAt
	}
	raw := strings.Join([]string{q.view(), at.Format(time.RFC3339Nano), last.Sink, last.ID, last.FailedAt.Format(time.RFC3339Nano)}, "|")
	if selection := q.selection(); selection != "" {
		raw += "|" + selection
	}
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func (q AlertDeliveryQuery) selection() string {
	if q.Reference == "" && q.Sink == "" {
		return ""
	}
	return q.Reference + "|" + q.Sink
}

func validDeliveryTime(at time.Time) bool {
	// PostgreSQL 保存微秒级时间。拒绝四舍五入后可能匹配另一失败记录的输入。
	return !at.IsZero() && at.Year() >= 1 && at.Year() <= 9999 && at.Nanosecond()%1000 == 0
}

const ChatDeliveryMigration = "0430_project_alert_chat_delivery"
const FeishuDeliveryMigration = "0431_project_alert_feishu_delivery"
const DingTalkDeliveryMigration = "0432_project_alert_dingtalk_delivery"
const TencentSMSDeliveryMigration = "0455_project_alert_tencent_sms"

const deliveryFailureColumns = `o.sink_id,o.public_id::text,o.alert_id::text,o.event_type,
	COALESCE(s.alert_chat_channel,CASE WHEN s.alert_mail_only THEN 'smtp' ELSE 'webhook' END),a.rule,o.attempts,o.failed_at,
	CASE WHEN ` + smsDispatchUnconfirmed + ` THEN 'sms_unconfirmed' ELSE o.failure END,o.http_status`

const smsDispatchUnconfirmed = `(s.alert_chat_channel IS NOT DISTINCT FROM 'tencent_sms' AND EXISTS (
	SELECT 1 FROM cmp_sms_dispatch_guards sms WHERE (sms.sink_id,sms.event_id)=(o.sink_id,o.public_id)))`

const deliveryRetryEligible = `(s.enabled AND s.include_alerts AND o.delivered_at IS NULL AND o.lease_token IS NULL AND o.lease_until IS NULL
	AND o.failure IS DISTINCT FROM 'sms_unconfirmed' AND NOT ` + smsDispatchUnconfirmed + ` AND (
	(o.event_type='project.alert.opened' AND a.resolved_at IS NULL AND (
		s.alert_group_id IS NULL OR EXISTS (SELECT FROM cmp_project_alert_groups g
			WHERE (g.tenant_id,g.project_id,g.group_id)=(s.tenant_id,s.project_id,s.alert_group_id)
			  AND g.enabled AND (g.rules=ARRAY['*'] OR a.rule=ANY(g.rules)))))
	OR (o.event_type='project.alert.resolved' AND EXISTS (SELECT FROM cmp_operation_event_outbox opening
		WHERE (opening.sink_id,opening.alert_id)=(s.sink_id,a.alert_id)
		  AND opening.event_type='project.alert.opened' AND opening.delivered_at IS NOT NULL))))`

const deliveryFailurePageSQL = `SELECT ` + deliveryFailureColumns + `,` + deliveryRetryEligible + `,NULL::timestamptz,'failed'
	FROM cmp_operation_event_sinks s
	CROSS JOIN LATERAL (SELECT * FROM cmp_operation_event_outbox candidate
		WHERE candidate.sink_id=s.sink_id AND candidate.alert_id IS NOT NULL AND candidate.failed_at IS NOT NULL
		AND ($8='' OR right(candidate.alert_id::text,6)=$8)
		AND ($3::timestamptz IS NULL OR (candidate.failed_at,candidate.sink_id,candidate.public_id)<($3,$4,$5::uuid))
		ORDER BY candidate.failed_at DESC,candidate.public_id DESC LIMIT $6) o
	JOIN cmp_project_alerts a ON (a.alert_id,a.tenant_id,a.project_id)=(o.alert_id,s.tenant_id,s.project_id)
	WHERE (s.tenant_id,s.project_id)=($1,$2) AND ($7='' OR s.sink_id=$7)
	ORDER BY o.failed_at DESC,o.sink_id DESC,o.public_id DESC LIMIT $6`

const deliveryRetryHistorySQL = `SELECT h.sink_id,h.event_id::text,h.alert_id::text,h.topic,h.channel,h.rule,h.attempts,h.failed_at,h.reason,
	h.http_status,false,h.requeued_at,CASE WHEN o.public_id IS NULL THEN 'unavailable' WHEN o.delivered_at IS NOT NULL THEN 'delivered'
		WHEN o.failed_at IS NOT NULL THEN 'failed' ELSE 'pending' END
	FROM cmp_project_alert_delivery_retries h
	LEFT JOIN cmp_operation_event_outbox o ON (o.sink_id,o.public_id)=(h.sink_id,h.event_id) AND o.alert_id=h.alert_id
	WHERE (h.tenant_id,h.project_id)=($1,$2)
	  AND ($8='' OR h.sink_id=$8) AND ($9='' OR right(h.alert_id::text,6)=$9)
	  AND ($3::timestamptz IS NULL OR (h.requeued_at,h.sink_id,h.event_id,h.failed_at)<($3,$4,$5::uuid,$6))
	ORDER BY h.requeued_at DESC,h.sink_id DESC,h.event_id DESC,h.failed_at DESC LIMIT $7`

func scanDeliveryFailure(row interface{ Scan(...any) error }) (AlertDeliveryFailure, error) {
	var item AlertDeliveryFailure
	var reason sql.NullString
	if err := row.Scan(&item.Sink, &item.ID, &item.AlertID, &item.Topic, &item.Channel, &item.Rule, &item.Attempts,
		&item.FailedAt, &reason, &item.HTTPStatus, &item.RetryAvailable, &item.RequeuedAt, &item.DeliveryStatus); err != nil {
		return item, err
	}
	item.FailedAt = item.FailedAt.UTC()
	if item.RequeuedAt != nil {
		at := item.RequeuedAt.UTC()
		item.RequeuedAt = &at
	}
	item.Reason = safeDeliveryReason(reason.String)
	return item, nil
}

func safeDeliveryReason(reason string) string {
	switch reason {
	case "network_error", "service_unavailable", "server_error", "rate_limited", "timeout", "receiver_rejected",
		"invalid_destination", "invalid_http_status", "lease_exhausted", "invalid_alert_mail", "smtp_tls_identity",
		"smtp_rejected", "smtp_unavailable", "sms_unconfirmed":
		return reason
	default:
		return "unknown"
	}
}

func (s Store) AlertDeliveryFailures(ctx context.Context, token string, scope identity.Scope, query AlertDeliveryQuery) (AlertDeliveryPage, error) {
	result := AlertDeliveryPage{Items: []AlertDeliveryFailure{}}
	cursor, err := query.position()
	if err != nil {
		return result, err
	}
	var at, event, failed any
	if !cursor.at.IsZero() {
		at, event, failed = cursor.at, cursor.id, cursor.failedAt
	}
	err = dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true}, func(tx *sql.Tx) (retErr error) {
		if _, _, err := authorize(ctx, tx, token, scope, identity.Manage); err != nil {
			return err
		}
		stmt := deliveryFailurePageSQL
		args := []any{scope.Tenant, scope.Project, at, cursor.sink, event}
		if query.History {
			stmt = deliveryRetryHistorySQL
			args = append(args, failed)
		}
		rows, err := tx.QueryContext(ctx, stmt, append(args, query.Limit+1, query.Sink, query.Reference)...)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			if len(result.Items) == query.Limit {
				result.Next = query.cursor(result.Items[query.Limit-1])
				break
			}
			item, err := scanDeliveryFailure(rows)
			if err != nil {
				return err
			}
			result.Items = append(result.Items, item)
		}
		return rows.Err()
	})
	return result, err
}

func MigrateDeliveryRetries(ctx context.Context, db *sql.DB) error {
	if err := dbschema.Apply(ctx, db, DeliveryRetriesMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, ChatDeliveryMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, FeishuDeliveryMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, DingTalkDeliveryMigration); err != nil {
		return err
	}
	return dbschema.Apply(ctx, db, TencentSMSDeliveryMigration)
}
