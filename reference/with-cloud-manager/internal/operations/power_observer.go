package operations

import (
	"errors"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

type PowerOperationObserver func(identity.Scope, Operation, string, provider.InstanceOperator) provider.InstanceOperator

type powerOperationObservation struct {
	observe   PowerOperationObserver
	operation string
}

// WithPowerOperationObserver 将验收 Worker 的领取与采集限制在已批准的操作。
func (s Store) WithPowerOperationObserver(operation string, observe PowerOperationObserver) (Store, error) {
	if s.workerTenant == "" || operation == "" || observe == nil {
		return Store{}, errors.New("operation observation requires an explicit worker tenant, operation and observer")
	}
	s.powerObservation = &powerOperationObservation{observe: observe, operation: operation}
	return s, nil
}
