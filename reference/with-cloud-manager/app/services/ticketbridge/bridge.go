package ticketbridge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"with-cloud-manager/internal/operations"
)

var (
	ErrConfig   = errors.New("invalid change ticket bridge configuration")
	ErrInvalid  = errors.New("invalid change ticket notification or scope")
	ErrConflict = errors.New("change ticket binding or revision conflicts with the platform")
	ErrUpstream = errors.New("change ticket upstream request failed")
)

var segmentPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
var deliveryIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

const RequestTopic = "change.ticket.requested"
const processingLimit = 25 * time.Second

type Scope struct {
	Tenant  string `json:"tenant"`
	Project string `json:"project"`
}

type Identity struct {
	Scope
	OperationID string `json:"operation_id"`
}

type Request struct {
	Identity
	PolicyRevision int64  `json:"policy_revision,string"`
	Action         string `json:"action"`
	ResourceKind   string `json:"resource_kind"`
	Account        string `json:"account"`
	Region         string `json:"region"`
	AssetID        string `json:"asset_id,omitempty"`
}

type Event struct {
	Request
	ID            string    `json:"id"`
	Sequence      int64     `json:"sequence,string"`
	SchemaVersion int       `json:"schema_version"`
	Type          string    `json:"type"`
	OccurredAt    time.Time `json:"occurred_at"`
}

type DecisionNotice struct {
	Identity
	TicketID string `json:"ticket_id"`
}

type Ticket struct {
	Identity
	PolicyRevision int64 `json:"policy_revision,string"`
	operations.TicketEvidenceInput
}

type Config struct {
	Scope
	PlatformURL   string `json:"platform_url"`
	PlatformToken string `json:"platform_token"`
	ITSMURL       string `json:"itsm_url"`
	ITSMToken     string `json:"itsm_token"`
}

type Bridge struct {
	scope          Scope
	platform, itsm endpoint
}

func New(config Config, transport http.RoundTripper) (Bridge, error) {
	platform, err := newEndpoint(config.PlatformURL, config.PlatformToken, transport)
	if err != nil {
		return Bridge{}, err
	}
	itsm, err := newEndpoint(config.ITSMURL, config.ITSMToken, transport)
	if err != nil || !segmentPattern.MatchString(config.Tenant) || !segmentPattern.MatchString(config.Project) {
		return Bridge{}, ErrConfig
	}
	return Bridge{scope: config.Scope, platform: platform, itsm: itsm}, nil
}

func (b Bridge) Receive(ctx context.Context, event Event, deliveryID string) error {
	if !b.matches(event.Identity) || event.Type != RequestTopic || event.SchemaVersion != 1 || event.Sequence < 1 ||
		event.PolicyRevision < 1 || event.OccurredAt.IsZero() || event.ID != deliveryID || !deliveryIDPattern.MatchString(event.ID) {
		return ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, processingLimit)
	defer cancel()
	project := b.projectURL()
	var op operations.Operation
	if err := b.platform.call(ctx, http.MethodGet, project.JoinPath("operations", event.OperationID), nil, &op); err != nil {
		return err
	}
	if op.ID != event.OperationID || op.TicketPolicyRevision != event.PolicyRevision {
		return ErrConflict
	}
	if op.Status != "awaiting_approval" {
		return nil
	}
	if op.Action != event.Action || string(op.ResourceKind) != event.ResourceKind || op.Account != event.Account ||
		op.Region != event.Region || op.AssetID != event.AssetID {
		return ErrConflict
	}
	var current operations.ChangeTicket
	if err := b.platform.call(ctx, http.MethodGet, b.platformTicket(event.OperationID), nil, &current); err != nil {
		return err
	}
	if current.PolicyRevision != event.PolicyRevision {
		return ErrConflict
	}
	if current.Evidence != nil {
		return nil
	}
	body, err := json.Marshal(event.Request)
	if err != nil {
		return ErrInvalid
	}
	var ticket Ticket
	if err := b.itsm.call(ctx, http.MethodPut, b.itsmTicket(event.OperationID), body, &ticket); err != nil {
		return err
	}
	if ticket.Identity != event.Identity || ticket.PolicyRevision != event.PolicyRevision || !segmentPattern.MatchString(ticket.TicketID) {
		return ErrConflict
	}
	return nil
}

func (b Bridge) ReportDecision(ctx context.Context, notice DecisionNotice) error {
	if !b.matches(notice.Identity) || !segmentPattern.MatchString(notice.TicketID) {
		return ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, processingLimit)
	defer cancel()
	var ticket Ticket
	if err := b.itsm.call(ctx, http.MethodGet, b.itsmTicket(notice.OperationID), nil, &ticket); err != nil {
		return err
	}
	if ticket.Identity != notice.Identity || ticket.TicketID != notice.TicketID || ticket.PolicyRevision < 1 {
		return ErrConflict
	}
	if ticket.Decision == "pending" && ticket.SourceRevision == 0 && ticket.ValidUntil == nil {
		return nil
	}
	approved := ticket.Decision == "approved" && ticket.ValidUntil != nil
	revoked := ticket.Decision == "revoked" && ticket.ValidUntil == nil
	if ticket.SourceRevision < 1 || (!approved && !revoked) {
		return ErrUpstream
	}
	target := b.platformTicket(notice.OperationID)
	var current operations.ChangeTicket
	if err := b.platform.call(ctx, http.MethodGet, target, nil, &current); err != nil {
		return err
	}
	if current.PolicyRevision != ticket.PolicyRevision || (current.Evidence != nil && current.Evidence.TicketID != ticket.TicketID) {
		return ErrConflict
	}
	if current.Evidence != nil && current.Evidence.SourceRevision > ticket.SourceRevision {
		return nil
	}
	body, err := json.Marshal(ticket.TicketEvidenceInput)
	if err != nil {
		return ErrUpstream
	}
	err = b.platform.call(ctx, http.MethodPost, target, body, nil)
	if !errors.Is(err, ErrConflict) {
		return err
	}
	// A concurrent notification may advance the platform receipt between the read and the commit.
	if readErr := b.platform.call(ctx, http.MethodGet, target, nil, &current); readErr == nil &&
		current.PolicyRevision == ticket.PolicyRevision &&
		current.Evidence != nil && current.Evidence.TicketID == ticket.TicketID &&
		current.Evidence.SourceRevision > ticket.SourceRevision {
		return nil
	}
	return err
}

func (b Bridge) AcceptsScope(scope Scope) bool {
	return scope == b.scope
}

func (b Bridge) matches(id Identity) bool {
	return b.AcceptsScope(id.Scope) && segmentPattern.MatchString(id.OperationID)
}

func (b Bridge) projectURL() *url.URL {
	return b.platform.base.JoinPath("v1", "tenants", b.scope.Tenant, "projects", b.scope.Project)
}

func (b Bridge) platformTicket(id string) *url.URL {
	return b.projectURL().JoinPath("governance", "change-tickets", id)
}

func (b Bridge) itsmTicket(id string) *url.URL {
	return b.itsm.base.JoinPath("tenants", b.scope.Tenant, "projects", b.scope.Project, "change-tickets", id)
}
