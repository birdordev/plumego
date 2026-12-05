package publiccloud

import (
	"time"

	"with-cloud-manager/internal/provider"
)

type ResizeExchangeKind uint8

const (
	ResizeWriteRequested ResizeExchangeKind = iota + 1
	ResizeWriteAccepted
	ResizeReadObserved
)

type ResizeExchangeEvent struct {
	At            time.Time
	Kind          ResizeExchangeKind
	ReceiptSHA256 string
	PowerState    string
	FromAudit     bool
}

type resizeExchangeObserver struct {
	record         func(ResizeExchangeEvent)
	change         provider.InstanceResize
	region         string
	discardReceipt bool
}

const tencentInstanceResizeVersion = "2017-03-12"
const alibabaInstanceResizeVersion = "2014-05-26"
const huaweiInstanceResizeVersion = "v1"

func InstanceResizeAPIVersion(name string) string {
	switch name {
	case provider.TencentCVM:
		return tencentInstanceResizeVersion
	case provider.AlibabaECS:
		return alibabaInstanceResizeVersion
	case provider.HuaweiECS:
		return huaweiInstanceResizeVersion
	default:
		return ""
	}
}

func (c *Client) WithResizeExchangeObserver(region string, change provider.InstanceResize, discardReceipt bool,
	record func(ResizeExchangeEvent)) provider.InstanceOperator {
	client := *c
	if record != nil {
		client.resizeObserver = &resizeExchangeObserver{region: region, change: change, discardReceipt: discardReceipt, record: record}
	}
	return client.InstanceOperator()
}

func (c *Client) resizeObserverMatches(region string, change provider.InstanceResize) bool {
	watch := c.resizeObserver
	return watch == nil || (watch.region == region && watch.change == change)
}

func (c *Client) resizeWriteClient() *Client {
	if c.resizeObserver == nil {
		return c
	}
	client := *c
	client.resizeWrite = true
	return &client
}

func (c *Client) finishResizeWrite(requestID, gatewayID string) (provider.InstanceResizeDispatchReceipt, error) {
	if !c.resizeWrite {
		return provider.InstanceResizeDispatchReceipt{RequestID: requestID}, nil
	}
	c.resizeObserver.record(ResizeExchangeEvent{Kind: ResizeWriteAccepted, At: time.Now().UTC(), ReceiptSHA256: sha([]byte(requestID))})
	if !c.resizeObserver.discardReceipt {
		return provider.InstanceResizeDispatchReceipt{RequestID: requestID}, nil
	}
	if gatewayID != "" {
		return provider.InstanceResizeDispatchReceipt{TraceRequestID: gatewayID}, nil
	}
	return provider.InstanceResizeDispatchReceipt{}, &provider.Failure{Kind: provider.OutcomeUnknown}
}

func (c *Client) recordResizeRead(observation provider.InstanceResizeObservation) {
	if c.resizeObserver == nil || observation.Result != provider.ActionSucceeded || !resourceID.MatchString(observation.RequestID) {
		return
	}
	var state string
	switch observation.State {
	case provider.InstanceRunningState(c.name):
		state = "running"
	case provider.InstanceStoppedState(c.name):
		state = "stopped"
	default:
		return
	}
	c.resizeObserver.record(ResizeExchangeEvent{Kind: ResizeReadObserved, At: time.Now().UTC(),
		ReceiptSHA256: sha([]byte(observation.RequestID)), PowerState: state, FromAudit: observation.RecoveredFromAudit})
}
