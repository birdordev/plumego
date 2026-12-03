package commands

import (
	"crypto/sha256"
	"time"
)

const maxReleaseReceiptLossTrace = 64 << 10

type releaseReceiptLossTrace struct {
	PolicySHA256       string                         `json:"policy_sha256"`
	Case               string                         `json:"case"`
	Operation          string                         `json:"operation_id"`
	Provider           string                         `json:"provider"`
	Account            string                         `json:"account"`
	Region             string                         `json:"region"`
	Action             string                         `json:"action"`
	AssetID            string                         `json:"asset_id"`
	ProviderAPIVersion string                         `json:"provider_api_version"`
	ObservedFrom       time.Time                      `json:"observed_from"`
	ObservedUntil      time.Time                      `json:"observed_until"`
	Events             []releaseReceiptLossTraceEvent `json:"events"`
	Version            int                            `json:"version"`
}

type releaseReceiptLossTraceEvent struct {
	Kind       string    `json:"kind"`
	At         time.Time `json:"at"`
	SHA256     string    `json:"sha256,omitempty"`
	PowerState string    `json:"power_state,omitempty"`
}

func (t releaseReceiptLossTrace) matches(digest string, policy operationReleasePolicy, c operationReleaseCase) bool {
	return t.Version == 1 && t.PolicySHA256 == digest && t.Case == c.Name && releaseIdentifier(t.Operation) &&
		t.Provider == c.Provider && t.Account == c.Account && t.Region == c.Region && t.Action == c.Action &&
		releaseIdentifier(t.AssetID) && (c.Target == nil || t.AssetID == c.Target.AssetID) && t.ProviderAPIVersion == c.ProviderAPIVersion &&
		!t.ObservedFrom.Before(policy.From) && !t.ObservedUntil.After(policy.Until) && t.ObservedFrom.Before(t.ObservedUntil)
}

func (t releaseReceiptLossTrace) witness() (releaseReceiptLossWitness, []releaseReceiptLossRead, bool) {
	var witness releaseReceiptLossWitness
	if len(t.Events) < 5 || len(t.Events)%2 == 0 || !t.orderedEvents() {
		return witness, nil, false
	}
	request, accepted, discarded := t.Events[0], t.Events[1], t.Events[2]
	if request.Kind != "write_requested" || !validReleaseHex(request.SHA256, sha256.Size) || request.PowerState != "" ||
		accepted.Kind != "write_accepted" || !validReleaseHex(accepted.SHA256, sha256.Size) || accepted.PowerState != "" ||
		discarded.Kind != "reply_discarded" || discarded.SHA256 != "" || discarded.PowerState != "" {
		return witness, nil, false
	}
	reads := make([]releaseReceiptLossRead, 0, (len(t.Events)-3)/2)
	for i := 3; i < len(t.Events); i += 2 {
		requested, observed := t.Events[i], t.Events[i+1]
		if requested.Kind != "read_requested" || requested.SHA256 != "" || requested.PowerState != "" ||
			observed.Kind != "read_observed" || observed.SHA256 != "" || !validReceiptLossTraceState(observed.PowerState) {
			return witness, nil, false
		}
		reads = append(reads, releaseReceiptLossRead{RequestAt: requested.At.UTC(), ObservedAt: observed.At.UTC(), State: observed.PowerState})
	}
	witness = releaseReceiptLossWitness{Version: 1, PolicySHA256: t.PolicySHA256, Case: t.Case, Operation: t.Operation,
		Provider: t.Provider, Account: t.Account, Region: t.Region, Action: t.Action, AssetID: t.AssetID, ProviderAPIVersion: t.ProviderAPIVersion,
		ObservedFrom: t.ObservedFrom.UTC(), ObservedUntil: t.ObservedUntil.UTC(),
		Writes: []releaseReceiptLossWrite{{RequestSHA256: request.SHA256, ReceiptSHA256: accepted.SHA256,
			RequestAt: request.At.UTC(), AcceptedAt: accepted.At.UTC(), ReplyDiscardedAt: discarded.At.UTC()}}}
	return witness, reads, true
}

func (t releaseReceiptLossTrace) orderedEvents() bool {
	last := t.ObservedFrom
	for _, event := range t.Events {
		if event.At.IsZero() || event.At.Before(last) || event.At.After(t.ObservedUntil) {
			return false
		}
		last = event.At
	}
	return true
}

func validReceiptLossTraceState(state string) bool {
	switch state {
	case "running", "stopped", "transitioning", "unknown":
		return true
	default:
		return false
	}
}
