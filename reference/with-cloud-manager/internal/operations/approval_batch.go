package operations

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgretry"
	"with-cloud-manager/internal/pgstandby"
	"with-cloud-manager/internal/provider"
)

const ApprovalBatchMigration = "0311_operation_approval_batches"

var ErrApprovalSnapshotStale = errors.New("operation approval snapshot is stale")

type BatchApprovalItem struct {
	ID         string    `json:"id"`
	ObservedAt time.Time `json:"observed_at"`
}

type BatchApprovalInput struct {
	Decision string              `json:"decision"`
	Items    []BatchApprovalItem `json:"items"`
}

type BatchApprovalResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

type BatchApprovalReceipt struct {
	ID       string                `json:"id"`
	Decision string                `json:"decision"`
	Items    []BatchApprovalResult `json:"items"`
}

type BatchReviewer struct {
	store   Store
	standby AdmissionStandby
}

func NewBatchReviewer(store Store, standby AdmissionStandby) BatchReviewer {
	return BatchReviewer{store: store, standby: standby}
}

func (input BatchApprovalInput) normalized() (BatchApprovalInput, error) {
	if len(input.Items) == 0 || len(input.Items) > MaxBatchItems || (input.Decision != "approve" && input.Decision != "reject") {
		return BatchApprovalInput{}, ErrInvalid
	}
	input.Items = slices.Clone(input.Items)
	seen := make(map[string]struct{}, len(input.Items))
	for index, item := range input.Items {
		_, duplicate := seen[item.ID]
		if !operationKey.MatchString(item.ID) || item.ObservedAt.IsZero() || duplicate {
			return BatchApprovalInput{}, BatchItemError{Index: index, Cause: ErrInvalid}
		}
		seen[item.ID] = struct{}{}
		input.Items[index].ObservedAt = item.ObservedAt.UTC()
	}
	return input, nil
}

func checkBatchApprovalSnapshot(op Operation, expected time.Time) error {
	if op.ResourceKind != provider.Instance || !validBatchApprovalAction(op.Action) {
		return ErrInvalid
	}
	observed := op.CreatedAt
	if op.UpdatedAt != nil {
		observed = *op.UpdatedAt
	}
	if op.Status != "awaiting_approval" || !observed.Equal(expected) {
		return ErrApprovalSnapshotStale
	}
	return nil
}

func validBatchApprovalAction(name string) bool {
	switch name {
	case "start", "stop", "reboot", "delete", "attach-volume", "detach-volume":
		return true
	default:
		return false
	}
}

func (b BatchReviewer) ReviewBatch(ctx context.Context, token string, scope identity.Scope, key string, input BatchApprovalInput) (BatchApprovalReceipt, error) {
	if !ValidOperationIdempotencyKey(key) {
		return BatchApprovalReceipt{}, ErrInvalid
	}
	input, err := input.normalized()
	if err != nil {
		return BatchApprovalReceipt{}, err
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return BatchApprovalReceipt{}, err
	}
	digest := sha256.Sum256(raw)
	var receipt BatchApprovalReceipt
	var reviewer identity.Scope
	err = pgretry.Retry(ctx, func(ctx context.Context) error {
		return dbutil.WithTransaction(ctx, b.store.db, nil, func(tx *sql.Tx) error {
			var err error
			reviewer, err = operationActor(ctx, tx, token, scope, identity.Approve)
			if err != nil {
				return err
			}
			if _, err := lockProjectRole(ctx, tx, reviewer, reviewer.Principal, "approver"); err != nil {
				return err
			}
			args := []any{reviewer.Tenant, reviewer.Project, reviewer.Principal, key}
			if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(
				jsonb_build_array('operation-approval-batch',$1::text,$2::text,$3::text,$4::text)::text,0))`, args...); err != nil {
				return err
			}
			prior, priorHash, err := loadBatchApproval(ctx, tx, reviewer, key)
			if err == nil {
				if subtle.ConstantTimeCompare(digest[:], priorHash) != 1 {
					return ErrConflict
				}
				receipt = prior
				return nil
			}
			if !errors.Is(err, ErrAdmissionReceiptNotFound) {
				return err
			}
			receipt, err = b.store.applyBatchApproval(ctx, tx, reviewer, input)
			if err != nil {
				return err
			}
			encoded, err := json.Marshal(receipt)
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO cmp_operation_approval_batches
				(tenant_id,project_id,reviewer_id,idempotency_key,request_hash,receipt)
				VALUES ($1,$2,$3,$4,$5,$6::jsonb)`, append(args, digest[:], string(encoded))...)
			return err
		})
	})
	if err != nil {
		return BatchApprovalReceipt{}, err
	}
	if err := b.standby.verifyBatchApproval(ctx, reviewer, key, digest[:], receipt); err != nil {
		return BatchApprovalReceipt{}, err
	}
	return receipt, nil
}

func (s Store) applyBatchApproval(ctx context.Context, tx *sql.Tx, reviewer identity.Scope, input BatchApprovalInput) (BatchApprovalReceipt, error) {
	receipt := BatchApprovalReceipt{ID: rand.Text(), Decision: input.Decision, Items: make([]BatchApprovalResult, len(input.Items))}
	order := make([]int, len(input.Items))
	for index := range order {
		order[index] = index
	}
	slices.SortFunc(order, func(a, b int) int { return cmp.Compare(input.Items[a].ID, input.Items[b].ID) })
	for _, index := range order {
		item := input.Items[index]
		var op Operation
		if err := s.approveLocked(ctx, tx, reviewer, item.ID, Approval{Decision: input.Decision}, item.ObservedAt, &op); err != nil {
			return BatchApprovalReceipt{}, BatchItemError{Index: index, Cause: err}
		}
		receipt.Items[index] = BatchApprovalResult{ID: op.ID, Status: op.Status}
	}
	return receipt, nil
}

func (b BatchReviewer) ReviewBatchReceipt(ctx context.Context, token string, scope identity.Scope, key string) (BatchApprovalReceipt, error) {
	if !ValidOperationIdempotencyKey(key) {
		return BatchApprovalReceipt{}, ErrInvalidQuery
	}
	var receipt BatchApprovalReceipt
	var reviewer identity.Scope
	var digest []byte
	err := pgstandby.WithPrimaryRead(ctx, b.store.db, func(tx *sql.Tx) error {
		var err error
		reviewer, err = operationActor(ctx, tx, token, scope, identity.Approve)
		if err != nil {
			return err
		}
		receipt, digest, err = loadBatchApproval(ctx, tx, reviewer, key)
		return err
	})
	if err != nil {
		return BatchApprovalReceipt{}, err
	}
	if err := b.standby.verifyBatchApproval(ctx, reviewer, key, digest, receipt); err != nil {
		return BatchApprovalReceipt{}, err
	}
	return receipt, nil
}

func loadBatchApproval(ctx context.Context, tx *sql.Tx, reviewer identity.Scope, key string) (BatchApprovalReceipt, []byte, error) {
	var receipt BatchApprovalReceipt
	var hash, raw []byte
	err := tx.QueryRowContext(ctx, `SELECT request_hash,receipt FROM cmp_operation_approval_batches
		WHERE (tenant_id,project_id,reviewer_id,idempotency_key)=($1,$2,$3,$4)`,
		reviewer.Tenant, reviewer.Project, reviewer.Principal, key).Scan(&hash, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return receipt, nil, ErrAdmissionReceiptNotFound
	}
	if err != nil {
		return receipt, nil, err
	}
	err = json.Unmarshal(raw, &receipt)
	return receipt, hash, err
}
