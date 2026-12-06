package operations

import (
	"context"
	"database/sql"
)

const (
	alibabaClassicListenerRenameTopic    = "cmp.load-balancer.alibaba-classic-listener-rename.v1"
	alibabaClassicTargetGroupRenameTopic = "cmp.load-balancer.alibaba-classic-target-group-rename.v1"
	alibabaClassicBackendWeightTopic     = "cmp.load-balancer.alibaba-classic-backend-weight.v1"
	alibabaClassicBackendDetachTopic     = "cmp.load-balancer.alibaba-classic-backend-detach.v1"
	alibabaClassicBackendAttachTopic     = "cmp.load-balancer.alibaba-classic-backend-attach.v1"
)

func loadBalancerTaskTopic(action, product string) string {
	if product == "alibaba-clb" {
		switch action {
		case renameLoadBalancerListener:
			return alibabaClassicListenerRenameTopic
		case renameLoadBalancerTargetGroup:
			return alibabaClassicTargetGroupRenameTopic
		case setLoadBalancerBackendWeight:
			return alibabaClassicBackendWeightTopic
		case detachLoadBalancerBackend:
			return alibabaClassicBackendDetachTopic
		case attachLoadBalancerBackend:
			return alibabaClassicBackendAttachTopic
		}
	}
	return topic
}

func loadBalancerEnqueueTopic(ctx context.Context, tx *sql.Tx, op Operation) (string, error) {
	if op.Action == setLoadBalancerTLSPolicy {
		var product string
		if err := tx.QueryRowContext(ctx, "SELECT product FROM cmp_load_balancer_tls_intents WHERE operation_id=$1", op.ID).Scan(&product); err != nil {
			return "", err
		}
		return loadBalancerTLSTaskTopic(product), nil
	}
	var query string
	switch op.Action {
	case renameLoadBalancerListener, renameLoadBalancerTargetGroup:
		query = "SELECT product FROM cmp_load_balancer_rename_intents WHERE operation_id=$1"
	case setLoadBalancerBackendWeight:
		query = "SELECT product FROM cmp_load_balancer_backend_weight_intents WHERE operation_id=$1"
	case detachLoadBalancerBackend:
		query = "SELECT product FROM cmp_load_balancer_backend_detach_intents WHERE operation_id=$1"
	case attachLoadBalancerBackend:
		query = "SELECT product FROM cmp_load_balancer_backend_attach_intents WHERE operation_id=$1"
	default:
		return topic, nil
	}
	var product string
	if err := tx.QueryRowContext(ctx, query, op.ID).Scan(&product); err != nil {
		return "", err
	}
	return loadBalancerTaskTopic(op.Action, product), nil
}
