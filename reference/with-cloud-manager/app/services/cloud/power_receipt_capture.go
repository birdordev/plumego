package cloud

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

const maximumPowerCaptureEvents = 255

type PowerReceiptCaptureTarget struct {
	Tenant, Project, Operation, Case, PolicySHA256              string
	Provider, Account, Region, Action, AssetID, ProviderVersion string
	From, Until                                                 time.Time
}

type powerReceiptTrace struct {
	PolicySHA256       string                           `json:"policy_sha256"`
	Case               string                           `json:"case"`
	Operation          string                           `json:"operation_id"`
	Provider           string                           `json:"provider"`
	Account            string                           `json:"account"`
	Region             string                           `json:"region"`
	Action             string                           `json:"action"`
	AssetID            string                           `json:"asset_id"`
	ProviderAPIVersion string                           `json:"provider_api_version"`
	ObservedFrom       time.Time                        `json:"observed_from"`
	ObservedUntil      time.Time                        `json:"observed_until"`
	Events             []publiccloud.PowerExchangeEvent `json:"events"`
	Version            int                              `json:"version"`
}

type PowerReceiptCapture struct {
	target   PowerReceiptCaptureTarget
	started  time.Time
	mu       sync.Mutex
	events   []publiccloud.PowerExchangeEvent
	invalid  bool
	finished bool
}

func NewPowerReceiptCapture(target PowerReceiptCaptureTarget) (*PowerReceiptCapture, error) {
	started := time.Now().UTC()
	version := publiccloud.InstancePowerAPIVersion(target.Provider)
	if version == "" || version != target.ProviderVersion || (target.Action != "start" && target.Action != "stop") ||
		started.Before(target.From) || !started.Before(target.Until) || len(target.PolicySHA256) != 64 {
		return nil, errors.New("receipt capture requires a supported power API and an active approved window")
	}
	digest, err := hex.DecodeString(target.PolicySHA256)
	if err != nil || hex.EncodeToString(digest) != target.PolicySHA256 {
		return nil, errors.New("invalid receipt capture policy digest")
	}
	for _, part := range []string{target.Tenant, target.Project, target.Operation, target.Case, target.Account, target.Region, target.AssetID} {
		if len(part) > 128 || !models.ValidRequestSegment(part) {
			return nil, errors.New("invalid receipt capture scope")
		}
	}
	return &PowerReceiptCapture{target: target, started: started}, nil
}

func (c *PowerReceiptCapture) ObserveOperation(scope identity.Scope, op operations.Operation, vendor string, client provider.InstanceOperator) provider.InstanceOperator {
	target := c.target
	if scope.Tenant != target.Tenant || scope.Project != target.Project || op.ID != target.Operation || vendor != target.Provider ||
		op.Account != target.Account || op.Region != target.Region || op.AssetID != target.AssetID ||
		op.ResourceKind != provider.Instance || op.Action != target.Action {
		return client
	}
	if observer, ok := client.(interface {
		WithPowerExchangeObserver(string, string, string, func(publiccloud.PowerExchangeEvent) bool) provider.InstanceOperator
	}); ok {
		return observer.WithPowerExchangeObserver(target.Region, target.AssetID, target.Action, c.record)
	}
	return client
}

func (c *PowerReceiptCapture) record(event publiccloud.PowerExchangeEvent) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.finished || c.invalid {
		return false
	}
	if !event.At.Before(c.target.Until) || len(c.events) == maximumPowerCaptureEvents ||
		(event.Kind == publiccloud.PowerWriteRequested && len(c.events) != 0) {
		c.invalid = true
		return false
	}
	c.events = append(c.events, event)
	return event.Kind == publiccloud.PowerWriteAccepted && len(c.events) == 2 && c.events[0].Kind == publiccloud.PowerWriteRequested
}

func (c *PowerReceiptCapture) WriteTrace(output io.Writer) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	ended := time.Now().UTC()
	if c.finished || c.invalid || !ended.Before(c.target.Until) || len(c.events) < 5 || len(c.events)%2 == 0 ||
		c.events[0].Kind != publiccloud.PowerWriteRequested || c.events[1].Kind != publiccloud.PowerWriteAccepted ||
		c.events[2].Kind != publiccloud.PowerReplyDiscarded {
		return errors.New("receipt capture is incomplete or outside the approved window")
	}
	c.finished = true
	target := c.target
	trace := powerReceiptTrace{Version: 1, PolicySHA256: target.PolicySHA256, Case: target.Case, Operation: target.Operation,
		Provider: target.Provider, Account: target.Account, Region: target.Region, Action: target.Action, AssetID: target.AssetID,
		ProviderAPIVersion: target.ProviderVersion, ObservedFrom: c.started, ObservedUntil: ended, Events: c.events}
	return json.NewEncoder(output).Encode(trace)
}
