package provider

import "context"

// OperationWriteGuard binds the Worker authorization recheck to the write moment after the adapter completes its remote preflight.
type OperationWriteGuard interface {
	WithOperationWriteGuard(func(context.Context) error) InstanceOperator
}
