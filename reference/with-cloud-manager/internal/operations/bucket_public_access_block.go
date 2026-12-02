package operations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const BucketPublicAccessBlockEnableMigration = "0281_bucket_public_access_block_enable"
const enableBucketPublicAccessBlock = "enable-bucket-public-access-block"
const bucketPublicAccessBlockTopic = "cmp.bucket.public-access-block.v1"
const bucketPublicAccessBlockEvent = "bucket_public_access_block"

func MigrateBucketPublicAccessBlockEnable(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, BucketPublicAccessBlockEnableMigration)
}

type BucketPublicAccessBlockInput struct {
	Account string                           `json:"account"`
	AssetID string                           `json:"asset_id"`
	Current provider.BucketPublicAccessBlock `json:"current_state"`
}

type BucketPublicAccessBlockView struct {
	Location string                           `json:"location"`
	Current  provider.BucketPublicAccessBlock `json:"current_state"`
	Target   provider.BucketPublicAccessBlock `json:"target_state"`
}

func (s Store) SubmitBucketPublicAccessBlockEnable(ctx context.Context, token string, scope identity.Scope, key string, revision int64, input BucketPublicAccessBlockInput) (Operation, error) {
	if !provider.ValidBucketSettingAssetID(input.AssetID) || !input.Current.Valid() || input.Current == provider.BucketPublicAccessBlockEnabled {
		return Operation{}, ErrInvalid
	}
	data, err := json.Marshal(struct {
		BucketPublicAccessBlockInput
		Revision int64
	}{input, revision})
	if err != nil {
		return Operation{}, err
	}
	digest := sha256.Sum256(append([]byte(enableBucketPublicAccessBlock+"\x00"), data...))
	return s.submitApprovedAssetChange(ctx, token, scope, key, revision, provider.ObjectBucket, input.Account,
		provider.ObjectBucketGlobalScope, input.AssetID, enableBucketPublicAccessBlock, "", digest,
		func(ctx context.Context, tx *sql.Tx, _ identity.Scope, target inventory.MutationTarget) (func(string) error, error) {
			if !input.Current.CanEnable(target.Provider) {
				return nil, ErrInvalid
			}
			location, state, err := inventory.BucketPublicAccessBlockMutationTarget(ctx, tx, target, input.AssetID)
			if err != nil {
				return nil, err
			}
			if location == "" || state != input.Current {
				return nil, identity.ErrAccountStale
			}
			return func(id string) error {
				_, err := tx.ExecContext(ctx, `INSERT INTO cmp_bucket_public_access_block_intents(operation_id,location,current_state)
					VALUES ($1,$2,$3)`, id, location, input.Current)
				return err
			}, nil
		})
}

func checkBucketPublicAccessBlock(ctx context.Context, tx *sql.Tx, w *work) (inventory.MutationTarget, error) {
	var scopeID int64
	var observer creationObserver
	change := &w.bucketPublicAccessBlock
	change.Target = provider.BucketPublicAccessBlockEnabled
	err := tx.QueryRowContext(ctx, `SELECT o.scope_id,i.location,i.current_state,
		i.observation_reviewer,i.observation_membership_revision,i.observation_credential_revision
		FROM cmp_bucket_public_access_block_intents AS i JOIN cmp_instance_operations AS o USING(operation_id) WHERE operation_id=$1`, w.ID).
		Scan(&scopeID, &change.Location, &change.Current, &observer.principal, &observer.membership, &observer.credential)
	if err != nil {
		return inventory.MutationTarget{}, err
	}
	target, beforeWrite, err := resolveApprovedAssetChange(ctx, tx, w, scopeID, observer, provider.ObjectBucket)
	if err != nil {
		return target, err
	}
	location, state, err := inventory.BucketPublicAccessBlockMutationTarget(ctx, tx, target, w.AssetID)
	if err == nil && (!change.Current.CanEnable(target.Provider) || location != change.Location || (beforeWrite && state != change.Current)) {
		err = identity.ErrAccountStale
	}
	return target, err
}

func (s Store) processBucketPublicAccessBlock(ctx context.Context, task mq.Task, w work, client provider.InstanceOperator, scope provider.Scope) (bool, error) {
	operator, ok := client.(provider.BucketPublicAccessBlockOperator)
	if !ok {
		return false, s.endUnavailable(ctx, task, w)
	}
	scope.Kind = provider.ObjectBucket
	if w.Status == "queued" {
		apply, err := operator.PrepareBucketPublicAccessBlockEnable(ctx, scope, w.AssetID, w.bucketPublicAccessBlock.Location, w.bucketPublicAccessBlock.Current)
		return s.dispatchSingleMutation(ctx, task, w, apply, err, bucketPublicAccessBlockEvent)
	}
	return s.observeBucketSetting(ctx, task, w, bucketPublicAccessBlockEvent, func() (bool, error) {
		state, err := operator.ReadBucketPublicAccessBlock(ctx, scope, w.AssetID, w.bucketPublicAccessBlock.Location)
		return state == provider.BucketPublicAccessBlockEnabled, err
	}, func(observedWork work, started time.Time) error {
		return s.confirmBucketPublicAccessBlock(ctx, task, observedWork, started)
	})
}

func (s Store) confirmBucketPublicAccessBlock(ctx context.Context, task mq.Task, w work, started time.Time) error {
	const reason = bucketPublicAccessBlockEvent + "_observed"
	err := s.recordWorkerResult(ctx, task, workerResult{status: "succeeded", reason: reason}, func(ctx context.Context, tx *sql.Tx) error {
		target, err := checkBucketPublicAccessBlock(ctx, tx, &w)
		if err != nil {
			return err
		}
		if err := inventory.RecordObservedBucketPublicAccessBlock(ctx, tx, target, w.AssetID, w.bucketPublicAccessBlock.Location, started); err != nil {
			return err
		}
		return writeTransition(ctx, tx, w.ID, w.Status, "succeeded", reason, "")
	})
	if errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) || errors.Is(err, ErrConflict) {
		return s.endUnavailable(ctx, task, w)
	}
	return err
}

func readBucketPublicAccessBlockIntent(ctx context.Context, tx *sql.Tx, id string) (*BucketPublicAccessBlockView, error) {
	intent := BucketPublicAccessBlockView{Target: provider.BucketPublicAccessBlockEnabled}
	err := tx.QueryRowContext(ctx, `SELECT location,current_state FROM cmp_bucket_public_access_block_intents WHERE operation_id=$1`, id).
		Scan(&intent.Location, &intent.Current)
	return &intent, err
}
