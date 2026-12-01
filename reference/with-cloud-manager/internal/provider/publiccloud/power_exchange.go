package publiccloud

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"with-cloud-manager/internal/provider"
)

const (
	tencentInstancePowerVersion = "2017-03-12"
	alibabaInstancePowerVersion = "2014-05-26"
	huaweiInstancePowerVersion  = "v1"

	PowerWriteRequested = "write_requested"
	PowerWriteAccepted  = "write_accepted"
	PowerReplyDiscarded = "reply_discarded"
	PowerReadRequested  = "read_requested"
	PowerReadObserved   = "read_observed"
)

type PowerExchangeEvent struct {
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"`
	SHA256 string    `json:"sha256,omitempty"`
	State  string    `json:"power_state,omitempty"`
}

type powerExchangeObserver struct {
	record             func(PowerExchangeEvent) bool
	region, id, action string
}

type powerExchangeWire struct {
	record             func(PowerExchangeEvent) bool
	kind, name, digest string
	sent               bool
}

func InstancePowerAPIVersion(name string) string {
	switch name {
	case provider.TencentCVM:
		return tencentInstancePowerVersion
	case provider.AlibabaECS:
		return alibabaInstancePowerVersion
	case provider.HuaweiECS:
		return huaweiInstancePowerVersion
	default:
		return ""
	}
}

// WithPowerExchangeObserver 返回绑定到指定资源和动作的客户端。仅受理事件的回调结果可以丢弃回执。
func (c *Client) WithPowerExchangeObserver(region, id, action string, record func(PowerExchangeEvent) bool) provider.InstanceOperator {
	client := *c
	if (action == "start" || action == "stop") && record != nil {
		client.powerObserver = &powerExchangeObserver{record: record, region: region, id: id, action: action}
	}
	return client.InstanceOperator()
}

func (c *Client) observePowerWire(scope provider.Scope, id string) *Client {
	if watch := c.powerObserver; watch != nil && scope.Kind == provider.Instance && watch.region == scope.Region && watch.id == id {
		return c.withPowerWire(PowerReadRequested, "")
	}
	return c
}

func (c *Client) writePowerWire(region, id, action, api string, payload []byte) *Client {
	if watch := c.powerObserver; watch != nil && watch.region == region && watch.id == id && watch.action == action {
		fields := strings.Join([]string{c.name, region, InstancePowerAPIVersion(c.name), api, string(payload)}, "\n")
		return c.withPowerWire(PowerWriteRequested, powerDigest(fields))
	}
	return c
}

func (c *Client) withPowerWire(kind, digest string) *Client {
	client := *c
	client.powerWire = &powerExchangeWire{record: c.powerObserver.record, kind: kind, name: c.name, digest: digest}
	return &client
}

func (w *powerExchangeWire) recordRequest() {
	w.sent = true
	w.record(PowerExchangeEvent{Kind: w.kind, At: time.Now().UTC(), SHA256: w.digest})
}

func (w *powerExchangeWire) recordReadResult(status string) {
	state := "transitioning"
	switch {
	case status == "":
		state = "unknown"
	case status == provider.InstanceStoppedState(w.name):
		state = "stopped"
	case status == provider.InstanceRunningState(w.name):
		state = "running"
	}
	w.record(PowerExchangeEvent{Kind: PowerReadObserved, At: time.Now().UTC(), State: state})
}

func (c *Client) completePowerWrite(rawReceipt string) (string, error) {
	receipt, err := operationReceipt(rawReceipt)
	wire := c.powerWire
	if err != nil || wire == nil || !wire.sent {
		return receipt, err
	}
	if wire.record(PowerExchangeEvent{Kind: PowerWriteAccepted, At: time.Now().UTC(), SHA256: powerDigest(receipt)}) {
		wire.record(PowerExchangeEvent{Kind: PowerReplyDiscarded, At: time.Now().UTC()})
		return "", &provider.Failure{Kind: provider.OutcomeUnknown}
	}
	return receipt, nil
}

func powerDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
