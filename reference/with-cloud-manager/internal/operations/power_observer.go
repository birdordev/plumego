package operations

import (
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

type PowerOperationObserver func(identity.Scope, Operation, string, provider.InstanceOperator) provider.InstanceOperator

// WithPowerOperationObserver 在受控验收 Worker 上为已授权的实例开关机任务装配观察器。
func (s Store) WithPowerOperationObserver(observe PowerOperationObserver) Store {
	s.observePower = observe
	return s
}
