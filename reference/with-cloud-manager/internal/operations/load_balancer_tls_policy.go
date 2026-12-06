package operations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func MigrateLoadBalancerTLSPolicy(ctx context.Context, db *sql.DB) error {
	if err := dbschema.Apply(ctx, db, LoadBalancerTLSPolicyMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, HuaweiLoadBalancerTLSPolicyMigration); err != nil {
		return err
	}
	return dbschema.Apply(ctx, db, TencentLoadBalancerTLSPolicyMigration)
}

const (
	setLoadBalancerTLSPolicy              = "set-load-balancer-tls-policy"
	loadBalancerTLSPolicyTopic            = "cmp.load-balancer.tls-policy.v1"
	LoadBalancerTLSPolicyMigration        = "0369_load_balancer_tls_policy"
	huaweiLoadBalancerTLSPolicyTopic      = "cmp.load-balancer.huawei-tls-policy.v1"
	HuaweiLoadBalancerTLSPolicyMigration  = "0370_huawei_load_balancer_tls_policy"
	tencentLoadBalancerTLSPolicyTopic     = "cmp.load-balancer.tencent-tls-binding.v1"
	TencentLoadBalancerTLSPolicyMigration = "0371_tencent_load_balancer_tls_binding"
)

func loadBalancerTLSTaskTopic(product string) string {
	switch product {
	case "tencent-clb":
		return tencentLoadBalancerTLSPolicyTopic
	case "huawei-elb":
		return huaweiLoadBalancerTLSPolicyTopic
	default:
		return loadBalancerTLSPolicyTopic
	}
}

type LoadBalancerTLSPolicyInput struct {
	Account       string                          `json:"account"`
	Region        string                          `json:"region"`
	AssetID       string                          `json:"asset_id"`
	ListenerID    string                          `json:"listener_id"`
	CurrentPolicy string                          `json:"current_policy"`
	Policy        string                          `json:"policy"`
	TencentTLS    *provider.TencentCLBTLSSettings `json:"tencent_tls,omitempty"`
}

type LoadBalancerTLSPolicyView struct {
	ListenerID         string                          `json:"listener_id,omitempty"`
	Product            string                          `json:"product"`
	CurrentPolicy      string                          `json:"current_policy"`
	Policy             string                          `json:"policy"`
	TencentTLS         *provider.TencentCLBTLSSettings `json:"tencent_tls,omitempty"`
	OwnershipRevision  int64                           `json:"ownership_revision"`
	CredentialRevision int64                           `json:"credential_revision"`
}

func (s Store) SubmitLoadBalancerTLSPolicy(ctx context.Context, token string, scope identity.Scope, key string, revision int64, input LoadBalancerTLSPolicyInput) (Operation, error) {
	change := provider.LoadBalancerTLSPolicyChange{ID: input.AssetID, ListenerID: input.ListenerID, CurrentPolicy: input.CurrentPolicy, Policy: input.Policy}
	if input.TencentTLS != nil {
		canonical, ok := input.TencentTLS.Canonical()
		change.Product, change.TencentTLS = "tencent-clb", canonical
		if !ok || !change.ValidFor(provider.TencentCVM) {
			return Operation{}, ErrInvalid
		}
		input.TencentTLS = &canonical
	} else if !provider.ValidLoadBalancerListenerID(input.ListenerID) || !provider.ValidLoadBalancerPolicyID(input.CurrentPolicy) ||
		!provider.ValidLoadBalancerPolicyID(input.Policy) || input.CurrentPolicy == input.Policy {
		return Operation{}, ErrInvalid
	}
	encoded, err := json.Marshal(struct {
		LoadBalancerTLSPolicyInput
		Revision int64
	}{input, revision})
	if err != nil {
		return Operation{}, err
	}
	digest := sha256.Sum256(append([]byte(setLoadBalancerTLSPolicy+"\x00"), encoded...))
	return s.submitApprovedAssetChange(ctx, token, scope, key, revision, provider.LoadBalancer, input.Account, input.Region, input.AssetID,
		setLoadBalancerTLSPolicy, "", digest, func(ctx context.Context, tx *sql.Tx, _ identity.Scope, target inventory.MutationTarget) (func(string) error, error) {
			snapshot, err := inventory.LoadBalancerTLSPolicy(ctx, tx, target, change)
			if err != nil {
				return nil, err
			}
			change.Product = snapshot.Product
			if !change.ValidFor(target.Provider) {
				return nil, ErrInvalid
			}
			if snapshot.Policy != change.CurrentPolicy || !change.MatchesProtocol(snapshot.Protocol) || (change.Product == "huawei-elb" && !snapshot.Editable) {
				return nil, identity.ErrAccountStale
			}
			return func(id string) error {
				_, err := tx.ExecContext(ctx, `INSERT INTO cmp_load_balancer_tls_intents(operation_id,listener_id,product,current_policy,policy,tls_protocols,tls_ciphers)
     VALUES ($1,$2,$3,$4,$5,$6,$7)`, id, change.ListenerID, change.Product, change.CurrentPolicy, change.Policy, change.TencentTLS.Protocols, change.TencentTLS.Ciphers)
				return err
			}, nil
		})
}

func checkLoadBalancerTLSPolicy(ctx context.Context, tx *sql.Tx, w *work) error {
	var scopeID int64
	var observer creationObserver
	change := &w.tlsPolicy
	change.ID = w.AssetID
	if err := tx.QueryRowContext(ctx, `SELECT o.scope_id,i.listener_id,i.product,i.current_policy,i.policy,i.tls_protocols,i.tls_ciphers,
       i.observation_reviewer,i.observation_membership_revision,i.observation_credential_revision
       FROM cmp_load_balancer_tls_intents AS i JOIN cmp_instance_operations AS o USING(operation_id) WHERE operation_id=$1`, w.ID).
		Scan(&scopeID, &change.ListenerID, &change.Product, &change.CurrentPolicy, &change.Policy, &change.TencentTLS.Protocols, &change.TencentTLS.Ciphers,
			&observer.principal, &observer.membership, &observer.credential); err != nil {
		return err
	}
	if w.queueTopic != "" && w.queueTopic != loadBalancerTLSTaskTopic(change.Product) {
		return identity.ErrAccountStale
	}
	target, beforeWrite, err := resolveApprovedAssetChange(ctx, tx, w, scopeID, observer, provider.LoadBalancer)
	if err != nil {
		return err
	}
	snapshot, err := inventory.LoadBalancerTLSPolicy(ctx, tx, target, *change)
	if err != nil {
		return err
	}
	if snapshot.Product != change.Product || !change.ValidFor(target.Provider) || !change.MatchesProtocol(snapshot.Protocol) ||
		(change.Product == "huawei-elb" && !snapshot.Editable) ||
		(snapshot.Policy != change.CurrentPolicy && (beforeWrite || snapshot.Policy != change.Policy)) {
		return identity.ErrAccountStale
	}
	return nil
}

func (s Store) processLoadBalancerTLSPolicy(ctx context.Context, task mq.Task, w work, client provider.InstanceOperator, scope provider.Scope) (bool, error) {
	scope.Kind = provider.LoadBalancer
	if w.Status == "applying" {
		if err := s.transition(ctx, task, "applying", "observing", "submission_outcome_unknown", ""); err != nil {
			return false, err
		}
		w.Status = "observing"
	}
	operator, ok := client.(provider.LoadBalancerTLSPolicyOperator)
	if !ok {
		return false, s.endUnavailable(ctx, task, w)
	}
	if w.Status == "queued" {
		apply, err := operator.PrepareLoadBalancerTLSPolicy(ctx, scope, w.tlsPolicy)
		return s.dispatchSingleMutation(ctx, task, w, apply, err, "load_balancer_tls_policy")
	}
	status, err := operator.ObserveLoadBalancerTLSPolicy(ctx, scope, w.tlsPolicy, w.ProviderRequestID)
	if err == nil && status == provider.ActionSucceeded {
		return false, s.confirmLoadBalancerTLSPolicy(ctx, task, w)
	}
	if status == provider.ActionFailed || task.Attempts >= task.MaxAttempts || provider.IsFailure(err, provider.InvalidResponse) || provider.IsFailure(err, provider.Unauthorized) {
		return false, s.transition(ctx, task, w.Status, "needs_review", "load_balancer_tls_policy_requires_evidence", "")
	}
	return true, nil
}

func (s Store) confirmLoadBalancerTLSPolicy(ctx context.Context, task mq.Task, w work) error {
	const reason = LoadBalancerTLSPolicyObserved
	err := s.recordWorkerResult(ctx, task, workerResult{status: "succeeded", reason: reason}, func(ctx context.Context, tx *sql.Tx) error {
		scopeID, err := inventory.LockLoadBalancerScope(ctx, tx, w.actor.Tenant, w.Account, w.Region)
		if err != nil {
			return err
		}
		if err := checkLoadBalancerTLSPolicy(ctx, tx, &w); err != nil {
			return err
		}
		if err := inventory.RecordLoadBalancerTLSPolicy(ctx, tx, scopeID, w.tlsPolicy); err != nil {
			return err
		}
		return writeTransition(ctx, tx, w.ID, w.Status, "succeeded", reason, "")
	})
	if errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) || errors.Is(err, ErrConflict) {
		return s.endUnavailable(ctx, task, w)
	}
	return err
}
