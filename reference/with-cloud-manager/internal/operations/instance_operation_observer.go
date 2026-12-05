package operations

import (
	"errors"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

type InstanceOperationObserver func(identity.Scope, Operation, string, provider.InstanceOperator) provider.InstanceOperator

type instanceOperationObservation struct {
	observe           InstanceOperationObserver
	operation, action string
}

// WithInstanceOperationObserver 将验收 Worker 的领取与采集限制在已批准的操作和动作。
func (s Store) WithInstanceOperationObserver(operation, action string, observe InstanceOperationObserver) (Store, error) {
	if s.workerTenant == "" || !operationKey.MatchString(operation) || observe == nil ||
		(action != "start" && action != "stop" && action != resizeInstance) {
		return Store{}, errors.New("operation observation requires an explicit worker tenant, operation, action and observer")
	}
	s.instanceObservation = &instanceOperationObservation{observe: observe, operation: operation, action: action}
	return s, nil
}
