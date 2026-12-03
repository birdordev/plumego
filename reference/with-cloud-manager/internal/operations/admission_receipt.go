package operations

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgstandby"
)

var ErrAdmissionReceiptNotFound = errors.New("operation admission receipt not found")

type AdmissionReceipt struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

func ValidOperationIdempotencyKey(key string) bool {
	return len(key) <= 128 && operationKey.MatchString(key)
}

func (s Store) AdmissionReceipt(ctx context.Context, token string, scope identity.Scope, key string) (AdmissionReceipt, error) {
	if !ValidOperationIdempotencyKey(key) {
		return AdmissionReceipt{}, ErrInvalidQuery
	}
	var receipt AdmissionReceipt
	err := pgstandby.WithPrimaryRead(ctx, s.db, func(tx *sql.Tx) error {
		actor, err := operationActor(ctx, tx, token, scope, identity.View)
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `SELECT operation_id,status,created_at FROM cmp_instance_operations
			WHERE (tenant_id,project_id,principal_id,idempotency_key)=($1,$2,$3,$4)`,
			actor.Tenant, actor.Project, actor.Principal, key).Scan(&receipt.ID, &receipt.Status, &receipt.CreatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrAdmissionReceiptNotFound
		}
		return err
	})
	if err != nil {
		return AdmissionReceipt{}, err
	}
	return receipt, nil
}
