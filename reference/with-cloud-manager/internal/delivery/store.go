package delivery

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/pgretry"
	"with-cloud-manager/migrations"
)

const maxAttempts = 10

var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
var publicID = regexp.MustCompile(`^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$`)

var ErrBinding = errors.New("event destination binding is unavailable or does not match")
var ErrNotFailed = errors.New("failed event is unavailable")

type Config struct {
	TencentSMS             *TencentSMSConfig `json:"tencent_sms,omitempty"`
	DingTalk               *DingTalkConfig   `json:"dingtalk,omitempty"`
	Feishu                 *FeishuConfig     `json:"feishu,omitempty"`
	WeCom                  *WeComConfig      `json:"wecom,omitempty"`
	ID                     string            `json:"id"`
	Tenant                 string            `json:"tenant"`
	Project                string            `json:"project"`
	Endpoint               string            `json:"endpoint"`
	Secret                 string            `json:"secret"`
	IncludeAlerts          bool              `json:"include_alerts,omitempty"`
	AlertGroup             string            `json:"alert_group,omitempty"`
	IncludeChangeTickets   bool              `json:"include_change_tickets,omitempty"`
	IncludeAdmissions      bool              `json:"include_admissions,omitempty"`
	AdmissionSchemaVersion int               `json:"admission_schema_version,omitempty"`
	SMTP                   *SMTPConfig       `json:"smtp,omitempty"`
}

type Destination struct {
	id, tenant, project    string
	endpoint, secret       string
	endpointHash           [32]byte
	includeAlerts          bool
	alertGroup             string
	includeChangeTickets   bool
	includeAdmissions      bool
	admissionSchemaVersion int
	mail                   *mailDestination
	wecomKey               string
	feishu                 *FeishuConfig
	dingTalk               *dingTalkDestination
	tencentSMS             *TencentSMSConfig
}

func NewDestination(cfg Config) (Destination, error) {
	if !identifier.MatchString(cfg.ID) || !identifier.MatchString(cfg.Tenant) || !identifier.MatchString(cfg.Project) {
		return Destination{}, ErrBinding
	}
	if cfg.TencentSMS != nil {
		dest, err := newTencentSMSDestination(cfg)
		if err != nil {
			return Destination{}, err
		}
		return groupedDestination(dest, cfg)
	}
	if cfg.DingTalk != nil {
		dest, err := newDingTalkDestination(cfg)
		if err != nil {
			return Destination{}, err
		}
		return groupedDestination(dest, cfg)
	}
	if cfg.Feishu != nil {
		dest, err := newFeishuDestination(cfg)
		if err != nil {
			return Destination{}, err
		}
		return groupedDestination(dest, cfg)
	}
	if cfg.WeCom != nil {
		dest, err := newWeComDestination(cfg)
		if err != nil {
			return Destination{}, err
		}
		return groupedDestination(dest, cfg)
	}
	if cfg.SMTP != nil {
		dest, err := newMailDestination(cfg)
		if err != nil {
			return Destination{}, err
		}
		return groupedDestination(dest, cfg)
	}
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.Fragment != "" ||
		u.RawQuery != "" || u.ForceQuery || strings.Contains(cfg.Endpoint, "#") || len(cfg.Endpoint) > 2048 ||
		len(cfg.Secret) < 32 || len(cfg.Secret) > 512 || strings.TrimSpace(cfg.Secret) != cfg.Secret ||
		cfg.AdmissionSchemaVersion < 0 || cfg.AdmissionSchemaVersion > 2 {
		return Destination{}, ErrBinding
	}
	d := Destination{id: cfg.ID, tenant: cfg.Tenant, project: cfg.Project, endpoint: u.String(), secret: cfg.Secret,
		includeAlerts: cfg.IncludeAlerts, includeChangeTickets: cfg.IncludeChangeTickets, includeAdmissions: cfg.IncludeAdmissions,
		admissionSchemaVersion: cfg.AdmissionSchemaVersion}
	d.endpointHash = sha256.Sum256([]byte(d.endpoint))
	return groupedDestination(d, cfg)
}

type Store struct{ db *sql.DB }

func NewStore(db *sql.DB) Store { return Store{db: db} }

func (s Store) Register(ctx context.Context, dest Destination) error {
	if dest.tencentSMS != nil {
		return s.registerAlertOnly(ctx, dest, "tencent_sms")
	}
	if dest.mail != nil {
		return s.registerAlertOnly(ctx, dest, "")
	}
	if dest.dingTalk != nil {
		return s.registerAlertOnly(ctx, dest, "dingtalk")
	}
	if dest.feishu != nil {
		return s.registerAlertOnly(ctx, dest, "feishu")
	}
	if dest.wecomKey != "" {
		return s.registerAlertOnly(ctx, dest, "wecom")
	}
	args := []any{dest.id, dest.tenant, dest.project, dest.endpointHash[:], dest.includeAlerts,
		dest.includeChangeTickets, dest.includeAdmissions, dbschema.OperationAdmissionArchiveMigration}
	var column, value, assignment string
	if dest.admissionSchemaVersion != 0 {
		var applied bool
		if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM cmp_migrations WHERE version=$1)`,
			dbschema.OperationAdmissionTargetsMigration).Scan(&applied); err != nil {
			return err
		}
		if !applied {
			return ErrBinding
		}
		column, value, assignment = ",admission_schema_version", ",$9", ",admission_schema_version=EXCLUDED.admission_schema_version"
		args = append(args, dest.admissionSchemaVersion)
	}
	groupCondition := ""
	if dest.alertGroup != "" {
		parameter := fmt.Sprintf("$%d", len(args)+1)
		column += ",alert_group_id"
		value += "," + parameter
		groupCondition = " AND EXISTS (SELECT FROM cmp_project_alert_groups WHERE (tenant_id,project_id,group_id)=($2,$3," + parameter + "))"
		args = append(args, dest.alertGroup)
	}
	var id string
	err := s.db.QueryRowContext(ctx, `INSERT INTO cmp_operation_event_sinks AS existing
		(sink_id,tenant_id,project_id,endpoint_hash,include_alerts,include_change_tickets,include_admissions`+column+`)
		SELECT $1,tenant_id,project_id,$4,$5,$6,$7`+value+` FROM cmp_projects WHERE (tenant_id,project_id)=($2,$3)
		  AND (NOT $7::boolean OR EXISTS (SELECT 1 FROM cmp_migrations WHERE version=$8))`+groupCondition+`
		ON CONFLICT (sink_id) DO UPDATE SET enabled=true,include_alerts=EXCLUDED.include_alerts,
		    include_change_tickets=EXCLUDED.include_change_tickets,include_admissions=EXCLUDED.include_admissions`+assignment+`
		WHERE (existing.tenant_id,existing.project_id,existing.endpoint_hash)=(EXCLUDED.tenant_id,EXCLUDED.project_id,EXCLUDED.endpoint_hash)
		RETURNING sink_id`, args...).Scan(&id)
	return bindingError(err)
}

func (s Store) checkBinding(ctx context.Context, dest Destination) error {
	return checkDestinationBinding(ctx, s.db, dest)
}

type deliveryBindingQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func checkDestinationBinding(ctx context.Context, db deliveryBindingQuery, dest Destination) error {
	var id string
	err := db.QueryRowContext(ctx, `SELECT sink_id FROM cmp_operation_event_sinks
		WHERE (sink_id,tenant_id,project_id,endpoint_hash)=($1,$2,$3,$4)`, dest.id, dest.tenant, dest.project, dest.endpointHash[:]).Scan(&id)
	return bindingError(err)
}

func (s Store) Disable(ctx context.Context, dest Destination) error {
	var id string
	err := s.db.QueryRowContext(ctx, `UPDATE cmp_operation_event_sinks SET enabled=false
		WHERE (sink_id,tenant_id,project_id,endpoint_hash)=($1,$2,$3,$4) RETURNING sink_id`, dest.id, dest.tenant, dest.project, dest.endpointHash[:]).Scan(&id)
	return bindingError(err)
}

func bindingError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrBinding
	}
	return err
}

type claim struct {
	id, sink, token, tenant, project string
	eventType                        string
	attempts                         int
	body, endpointHash               []byte
	exhausted                        bool
}

func (c claim) matches(d Destination) bool {
	return c.sink == d.id && c.tenant == d.tenant && c.project == d.project && bytes.Equal(c.endpointHash, d.endpointHash[:])
}

func (s Store) claim(ctx context.Context, sinks []string, lane PublisherLane) (claim, error) {
	c := claim{token: rand.Text()}
	backfill := lane == PublisherBackfill
	var preparedToCommit bool
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, migrations.EventDeliveryClaim(), sinks, maxAttempts, c.token, backfill).
			Scan(&c.id, &c.sink, &c.body, &c.eventType, &c.attempts, &c.tenant, &c.project, &c.endpointHash, &c.exhausted)
		preparedToCommit = err == nil
		return err
	})
	if err == nil {
		return c, nil
	}
	if !preparedToCommit || c.exhausted || !pgretry.Retryable(err) {
		return claim{}, err
	}
	// 用主键核对原事件和接收端租约，避免在积压中查找或重新领取。
	var active bool
	verifyErr := pgretry.Retry(ctx, func(ctx context.Context) error {
		return s.db.QueryRowContext(ctx, `SELECT NOT pg_is_in_recovery() AND EXISTS (
			SELECT 1 FROM cmp_operation_event_outbox AS o
			JOIN cmp_event_receiver_turns AS turn USING (sink_id,is_terminal_backfill)
			JOIN cmp_operation_event_sinks AS sink USING (sink_id)
			WHERE (o.sink_id,o.public_id,o.lease_token)=($1,$2::uuid,$3)
			  AND o.is_terminal_backfill=$4 AND o.lease_until>clock_timestamp()
			  AND (turn.lease_token,turn.lease_until)=(o.lease_token,o.lease_until)
			  AND sink.enabled AND (sink.tenant_id,sink.project_id,sink.endpoint_hash)=($5,$6,$7)
			  AND o.delivered_at IS NULL AND o.failed_at IS NULL
		)`, c.sink, c.id, c.token, backfill, c.tenant, c.project, c.endpointHash).Scan(&active)
	})
	if verifyErr != nil || !active {
		return claim{}, errors.Join(err, verifyErr)
	}
	return c, nil
}

type settlement struct {
	state, reason string
	retryDelay    time.Duration
	httpStatus    int
}

func (s Store) settle(ctx context.Context, c claim, result settlement) (bool, error) {
	var deliveredID string
	err := s.db.QueryRowContext(ctx, migrations.EventDeliverySettle(),
		c.sink, c.id, c.token, result.state, result.retryDelay.Milliseconds(), result.reason, result.httpStatus).Scan(&deliveredID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

type FailedEvent struct {
	ID         string    `json:"id"`
	Attempts   int       `json:"attempts"`
	FailedAt   time.Time `json:"failed_at"`
	Reason     string    `json:"reason"`
	HTTPStatus *int      `json:"http_status,omitempty"`
}

func (s Store) Failures(ctx context.Context, dest Destination) (result []FailedEvent, retErr error) {
	if err := s.checkBinding(ctx, dest); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT o.public_id::text,o.attempts,o.failed_at,COALESCE(o.failure,'unknown'),o.http_status
		FROM cmp_operation_event_outbox AS o JOIN cmp_operation_event_sinks AS s USING (sink_id)
		WHERE (s.sink_id,s.tenant_id,s.project_id,s.endpoint_hash)=($1,$2,$3,$4) AND o.failed_at IS NOT NULL
		ORDER BY o.failed_at DESC,o.sequence DESC NULLS LAST,o.public_id DESC LIMIT 100`, dest.id, dest.tenant, dest.project, dest.endpointHash[:])
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	result = []FailedEvent{}
	for rows.Next() {
		var e FailedEvent
		if err := rows.Scan(&e.ID, &e.Attempts, &e.FailedAt, &e.Reason, &e.HTTPStatus); err != nil {
			return nil, err
		}
		result = append(result, e)
	}
	return result, rows.Err()
}

func (s Store) Retry(ctx context.Context, dest Destination, eventID string) error {
	if !publicID.MatchString(eventID) {
		return ErrNotFailed
	}
	guard := ""
	if dest.tencentSMS != nil {
		guard = ` AND o.failure IS DISTINCT FROM 'sms_unconfirmed'
			AND NOT EXISTS (SELECT 1 FROM cmp_sms_dispatch_guards g WHERE (g.sink_id,g.event_id)=(o.sink_id,o.public_id))`
	}
	var retriedID string
	err := s.db.QueryRowContext(ctx, `UPDATE cmp_operation_event_outbox AS o SET attempts=0,available_at=clock_timestamp(),failed_at=NULL,failure=NULL,http_status=NULL
		FROM cmp_operation_event_sinks AS s WHERE o.sink_id=s.sink_id AND s.enabled
		AND (s.sink_id,s.tenant_id,s.project_id,s.endpoint_hash)=($1,$2,$3,$4) AND o.public_id=$5::uuid
		AND o.failed_at IS NOT NULL`+guard+` RETURNING o.public_id::text`, dest.id, dest.tenant, dest.project, dest.endpointHash[:], eventID).Scan(&retriedID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFailed
	}
	return err
}
