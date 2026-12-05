package cloud

import (
	"crypto/sha256"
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

type ResizeReceiptCaptureTarget struct {
	Change                                                    provider.InstanceResize
	Tenant, Project, Operation, Case, PolicySHA256            string
	Provider, Account, Region, ProviderVersion, ReceiptSource string
	From, Until                                               time.Time
}

type ResizeReceiptCapture struct {
	target   ResizeReceiptCaptureTarget
	started  time.Time
	mu       sync.Mutex
	write    models.ResizeObservedWrite
	read     models.ResizeObservedRead
	invalid  bool
	finished bool
}

func NewResizeReceiptCapture(target ResizeReceiptCaptureTarget) (*ResizeReceiptCapture, error) {
	started := time.Now().UTC()
	if version := publiccloud.InstanceResizeAPIVersion(target.Provider); version == "" || version != target.ProviderVersion ||
		!target.Change.ValidFor(target.Provider) || (target.ReceiptSource != "native" && target.ReceiptSource != "audit") ||
		started.Before(target.From) || !started.Before(target.Until) {
		return nil, errors.New("resize capture requires a supported API, approved change and active window")
	}
	digest, err := hex.DecodeString(target.PolicySHA256)
	if err != nil || len(digest) != sha256.Size || hex.EncodeToString(digest) != target.PolicySHA256 {
		return nil, errors.New("invalid resize capture policy digest")
	}
	for _, part := range []string{target.Tenant, target.Project, target.Operation, target.Case, target.Account, target.Region, target.Change.ID} {
		if len(part) > 128 || !models.ValidRequestSegment(part) {
			return nil, errors.New("invalid resize capture scope")
		}
	}
	return &ResizeReceiptCapture{target: target, started: started}, nil
}

func (c *ResizeReceiptCapture) matchesOperation(op operations.Operation) bool {
	target := c.target
	return op.ID == target.Operation && op.Account == target.Account && op.Region == target.Region &&
		op.AssetID == target.Change.ID && op.ResourceKind == provider.Instance && op.Action == "resize-instance" && op.VolumeID == ""
}

func (c *ResizeReceiptCapture) MatchesQueued(op operations.Operation) bool {
	target, intent := c.target, op.InstanceResizeIntent
	return c.matchesOperation(op) && op.Status == "queued" && op.ProviderRequestID == "" && !op.DispatchReplayed &&
		!op.CreatedAt.Before(target.From) && op.CreatedAt.Before(target.Until) && intent != nil && intent.OwnershipRevision > 0 &&
		intent.CurrentType == target.Change.CurrentType && intent.TargetType == target.Change.TargetType &&
		intent.AcceptAutoStart == target.Change.AcceptAutoStart
}

func (c *ResizeReceiptCapture) ObserveOperation(scope identity.Scope, op operations.Operation, vendor string, client provider.InstanceOperator) provider.InstanceOperator {
	target := c.target
	if scope.Tenant != target.Tenant || scope.Project != target.Project || vendor != target.Provider || !c.matchesOperation(op) {
		return nil
	}
	observer, ok := client.(interface {
		WithResizeExchangeObserver(string, provider.InstanceResize, bool, func(publiccloud.ResizeExchangeEvent)) provider.InstanceOperator
	})
	if !ok {
		return nil
	}
	return observer.WithResizeExchangeObserver(target.Region, target.Change, target.ReceiptSource == "audit", c.record)
}

func (c *ResizeReceiptCapture) record(event publiccloud.ResizeExchangeEvent) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.invalid || c.finished {
		return
	}
	if event.At.Before(c.started) || !event.At.Before(c.target.Until) {
		c.invalid = true
		return
	}
	switch event.Kind {
	case publiccloud.ResizeWriteRequested:
		if !c.write.RequestedAt.IsZero() {
			c.invalid = true
			return
		}
		c.write.RequestedAt = event.At
		c.write.TargetType = c.target.Change.TargetType
	case publiccloud.ResizeWriteAccepted:
		if c.write.RequestedAt.IsZero() || !c.write.AcceptedAt.IsZero() || event.At.Before(c.write.RequestedAt) || event.ReceiptSHA256 == "" {
			c.invalid = true
			return
		}
		c.write.AcceptedAt, c.write.ReceiptSHA256 = event.At, event.ReceiptSHA256
	case publiccloud.ResizeReadObserved:
		power := "stopped"
		if c.target.Change.AcceptAutoStart {
			power = "running"
		}
		if c.write.AcceptedAt.IsZero() || event.ReceiptSHA256 != c.write.ReceiptSHA256 || event.PowerState != power ||
			event.At.Before(c.write.AcceptedAt) || event.At.Before(c.read.At) || event.FromAudit != (c.target.ReceiptSource == "audit") {
			c.invalid = true
			return
		}
		c.read = models.ResizeObservedRead{Type: c.target.Change.TargetType, State: event.PowerState, ReceiptSource: c.target.ReceiptSource, At: event.At}
	default:
		c.invalid = true
	}
}

func (c *ResizeReceiptCapture) WriteTrace(op operations.Operation, output io.Writer) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	ended, target := time.Now().UTC(), c.target
	reason := operations.InstanceTypeObserved
	if target.ReceiptSource == "audit" {
		reason = operations.InstanceTypeObservedFromAudit
	}
	receipt := sha256.Sum256([]byte(op.ProviderRequestID))
	if c.finished || c.invalid || c.read.At.IsZero() || !ended.Before(target.Until) || !c.matchesOperation(op) ||
		op.Status != "succeeded" || op.OutcomeReason != reason || op.ProviderRequestID == "" ||
		hex.EncodeToString(receipt[:]) != c.write.ReceiptSHA256 || op.UpdatedAt == nil ||
		op.UpdatedAt.Before(c.read.At) || op.UpdatedAt.After(ended) {
		return errors.New("resize capture is incomplete or does not match the settled operation")
	}
	c.finished = true
	return json.NewEncoder(output).Encode(models.ResizeObserverTrace{Version: 1, PolicySHA256: target.PolicySHA256,
		Case: target.Case, Operation: target.Operation, Provider: target.Provider, Account: target.Account, Region: target.Region,
		AssetID: target.Change.ID, ProviderAPIVersion: target.ProviderVersion, CurrentType: target.Change.CurrentType,
		ObservedFrom: c.started, ObservedUntil: ended, Writes: []models.ResizeObservedWrite{c.write}, Readback: c.read})
}
