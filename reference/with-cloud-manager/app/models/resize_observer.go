package models

import "time"

type ResizeObserverTrace struct {
	PolicySHA256       string                `json:"policy_sha256"`
	Case               string                `json:"case"`
	Operation          string                `json:"operation_id"`
	Provider           string                `json:"provider"`
	Account            string                `json:"account"`
	Region             string                `json:"region"`
	AssetID            string                `json:"asset_id"`
	ProviderAPIVersion string                `json:"provider_api_version"`
	CurrentType        string                `json:"current_type"`
	ObservedFrom       time.Time             `json:"observed_from"`
	ObservedUntil      time.Time             `json:"observed_until"`
	Writes             []ResizeObservedWrite `json:"writes"`
	Readback           ResizeObservedRead    `json:"readback"`
	Version            int                   `json:"version"`
}

type ResizeObservedWrite struct {
	TargetType    string    `json:"target_type"`
	ReceiptSHA256 string    `json:"provider_receipt_sha256"`
	RequestedAt   time.Time `json:"requested_at"`
	AcceptedAt    time.Time `json:"provider_accepted_at"`
}

type ResizeObservedRead struct {
	Type          string    `json:"instance_type"`
	State         string    `json:"power_state"`
	ReceiptSource string    `json:"receipt_source"`
	At            time.Time `json:"observed_at"`
}
