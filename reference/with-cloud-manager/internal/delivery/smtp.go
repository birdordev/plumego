package delivery

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/internal/dbschema"
)

type SMTPConfig struct {
	Address  string   `json:"address"`
	TLSMode  string   `json:"tls_mode"`
	CAFile   string   `json:"ca_file,omitempty"`
	From     string   `json:"from"`
	To       []string `json:"to"`
	Username string   `json:"username,omitempty"`
	Password string   `json:"password,omitempty"`
}

type mailDestination struct {
	config SMTPConfig
	host   string
	tls    *tls.Config
}

func MigrateSMTP(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, "0390_alert_smtp_destinations")
}

func newMailDestination(cfg Config) (Destination, error) {
	c := *cfg.SMTP
	host, port, err := net.SplitHostPort(c.Address)
	number, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || host == "" || portErr != nil || number == 0 ||
		(c.TLSMode != "starttls" && c.TLSMode != "implicit") ||
		cfg.Endpoint != "" || cfg.Secret != "" || !cfg.IncludeAlerts || cfg.IncludeChangeTickets ||
		cfg.IncludeAdmissions || cfg.AdmissionSchemaVersion != 0 ||
		!mailbox(c.From) || len(c.To) == 0 || len(c.To) > 10 ||
		(c.Username == "") != (c.Password == "") || len(c.Username) > 254 || len(c.Password) > 512 ||
		strings.ContainsAny(c.Username+c.Password, "\x00\r\n") {
		return Destination{}, ErrBinding
	}
	c.To = slices.Clone(c.To)
	slices.Sort(c.To)
	for i, addr := range c.To {
		if !mailbox(addr) || (i > 0 && c.To[i-1] == addr) {
			return Destination{}, ErrBinding
		}
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host}
	if c.CAFile != "" {
		roots := x509.NewCertPool()
		cert, err := readMailCA(c.CAFile)
		if err != nil || !roots.AppendCertsFromPEM(cert) {
			return Destination{}, ErrBinding
		}
		tlsConfig.RootCAs = roots
	}
	parts := append([]string{"smtp", c.TLSMode, c.Address, c.From}, c.To...)
	binding := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return Destination{id: cfg.ID, tenant: cfg.Tenant, project: cfg.Project, endpointHash: binding, includeAlerts: true,
		mail: &mailDestination{config: c, host: host, tls: tlsConfig}}, nil
}

func readMailCA(path string) ([]byte, error) {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
		return nil, ErrBinding
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, 1<<20))
	return data, err
}

func mailbox(value string) bool {
	if len(value) == 0 || len(value) > 254 {
		return false
	}
	for _, ch := range value {
		if ch < 33 || ch > 126 {
			return false
		}
	}
	parsed, err := mail.ParseAddress(value)
	return err == nil && parsed.Name == "" && parsed.Address == value
}

func (s Store) registerMail(ctx context.Context, dest Destination) error {
	args := []any{dest.id, dest.tenant, dest.project, dest.endpointHash[:]}
	var column, value, groupCondition string
	if dest.alertGroup != "" {
		column, value = ",alert_group_id", ",$5"
		groupCondition = " AND EXISTS (SELECT FROM cmp_project_alert_groups WHERE (tenant_id,project_id,group_id)=($2,$3,$5))"
		args = append(args, dest.alertGroup)
	}
	var id string
	err := s.db.QueryRowContext(ctx, `INSERT INTO cmp_operation_event_sinks AS existing
		(sink_id,tenant_id,project_id,endpoint_hash,include_alerts,alert_mail_only`+column+`)
		SELECT $1,tenant_id,project_id,$4,true,true`+value+` FROM cmp_projects WHERE (tenant_id,project_id)=($2,$3)`+groupCondition+`
		ON CONFLICT (sink_id) DO UPDATE SET enabled=true
		WHERE existing.alert_mail_only AND
		    (existing.tenant_id,existing.project_id,existing.endpoint_hash)=(EXCLUDED.tenant_id,EXCLUDED.project_id,EXCLUDED.endpoint_hash)
		RETURNING sink_id`, args...).Scan(&id)
	return bindingError(err)
}

func (m *mailDestination) send(ctx context.Context, c claim) settlement {
	var alert struct {
		ID         string    `json:"id"`
		Type       string    `json:"type"`
		Tenant     string    `json:"tenant"`
		Project    string    `json:"project"`
		AlertID    string    `json:"alert_id"`
		Rule       string    `json:"rule"`
		Revision   int64     `json:"revision"`
		OccurredAt time.Time `json:"occurred_at"`
	}
	if len(c.body) > 64<<10 || json.Unmarshal(c.body, &alert) != nil || !publicID.MatchString(alert.ID) ||
		!publicID.MatchString(alert.AlertID) || alert.ID != c.id || alert.Type != c.eventType ||
		(alert.Type != "project.alert.opened" && alert.Type != "project.alert.resolved") ||
		alert.Tenant != c.tenant || alert.Project != c.project || !identifier.MatchString(alert.Rule) ||
		alert.Revision <= 0 || alert.OccurredAt.IsZero() {
		return settlement{state: "failed", reason: "invalid_alert_mail"}
	}
	subject := "Alert opened"
	if alert.Type == "project.alert.resolved" {
		subject = "Alert resolved"
	}
	message := fmt.Sprintf("From: %s\r\nTo: %s\r\nDate: %s\r\nMessage-ID: <%s@%s>\r\n"+
		"Subject: [Cloud Manager] %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=us-ascii\r\n\r\n"+
		"Project: %s/%s\r\nAlert: %s (revision %d)\r\nRule: %s\r\n",
		m.config.From, strings.Join(m.config.To, ",\r\n "), alert.OccurredAt.UTC().Format(time.RFC1123Z),
		alert.ID, "cloud-manager.invalid", subject, alert.Tenant, alert.Project, alert.AlertID, alert.Revision, alert.Rule)
	err := m.deliver(ctx, message)
	if err == nil {
		return settlement{state: "delivered"}
	}
	var server *textproto.Error
	var verify *tls.CertificateVerificationError
	if errors.As(err, &verify) {
		return settlement{state: "failed", reason: "smtp_tls_identity"}
	}
	if c.attempts >= maxAttempts || (errors.As(err, &server) && server.Code >= 500) {
		return settlement{state: "failed", reason: "smtp_rejected"}
	}
	return settlement{state: "retry", reason: "smtp_unavailable",
		retryDelay: publisherDatabaseDelay(c.attempts, time.Second, 2*time.Minute)}
}

func (m *mailDestination) deliver(ctx context.Context, message string) error {
	c := m.config
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", c.Address)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return err
		}
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	stream := conn
	if c.TLSMode == "implicit" {
		stream = tls.Client(conn, m.tls)
	}
	client, err := smtp.NewClient(stream, m.host)
	if err != nil {
		return err
	}
	if c.TLSMode == "starttls" {
		if err := client.StartTLS(m.tls); err != nil {
			return err
		}
	}
	if c.Username != "" {
		if err := client.Auth(smtp.PlainAuth("", c.Username, c.Password, m.host)); err != nil {
			return err
		}
	}
	if err := client.Mail(c.From); err != nil {
		return err
	}
	for _, addr := range c.To {
		if err := client.Rcpt(addr); err != nil {
			return err
		}
	}
	body, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := io.WriteString(body, message); err != nil {
		return err
	}
	return body.Close()
}
