package provider

import "time"

// InventoryReadDeferred signals that local budget is insufficient and the request was not sent.
type InventoryReadDeferred struct {
	RetryAt time.Time
}

func (*InventoryReadDeferred) Error() string { return "inventory read deferred by local budget" }
