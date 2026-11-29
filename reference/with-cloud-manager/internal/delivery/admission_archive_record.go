package delivery

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"sync/atomic"

	dbutil "github.com/birdordev/plumego/store/db"
)

var errArchiveDurability = errors.New("operation admission archive requires PostgreSQL fsync")
var errArchiveConfirmation = errors.New("operation admission durability confirmation is unavailable")
var errArchiveCommitWarning = errors.New("operation admission archive transaction received a PostgreSQL warning")
var errArchiveStandby = errors.New("operation admission archive synchronous standby configuration is unavailable or changed")

func (a AdmissionArchive) Record(ctx context.Context, b ArchiveBinding, e AdmissionEvent, verifiedBody []byte) error {
	if !e.Valid() || e.Tenant != b.Tenant || e.Project != b.Project {
		return ErrArchiveEvent
	}
	digest := sha256.Sum256(verifiedBody)
	if err := a.record(ctx, b.Source, e, digest, verifiedBody); err != nil || a.standby == nil {
		return err
	}
	confirmation, err := a.verifyStandbyReceipt(ctx, b.Source, e, digest[:], verifiedBody, true)
	if err != nil || confirmation.standbyVerified {
		return err
	}
	return a.recordStandbyVerification(ctx, b.Source, e.OperationID, confirmation.at.Time)
}

func (a AdmissionArchive) record(ctx context.Context, source string, e AdmissionEvent, digest [sha256.Size]byte, verifiedBody []byte) error {
	var confirm bool
	err := a.durableTransaction(ctx, func(tx *sql.Tx) error {
		if err := recordAdmission(ctx, tx, source, e, digest, verifiedBody); err != nil {
			return err
		}
		// A WAL-producing update also fences receipts written by older, asynchronous receivers.
		result, err := tx.ExecContext(ctx, `INSERT INTO cmp_archived_admission_confirmations AS confirmation (source_id,operation_id)
			VALUES ($1,$2) ON CONFLICT (source_id,operation_id) DO UPDATE SET confirmed_at=NULL
			WHERE confirmation.confirmed_at IS NULL`, source, e.OperationID)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		confirm = count == 1
		return err
	})
	if err != nil || !confirm {
		return err
	}
	if a.standby != nil {
		if _, err := a.verifyStandbyReceipt(ctx, source, e, digest[:], verifiedBody, false); err != nil {
			return err
		}
	}
	// This timestamp is sampled after PostgreSQL has acknowledged the first durable transaction.
	return a.durableTransaction(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE cmp_archived_admission_confirmations AS confirmation
			SET confirmed_at=GREATEST(clock_timestamp(),admission.received_at)
			FROM cmp_archived_admissions AS admission
			WHERE (confirmation.source_id,confirmation.operation_id)=(admission.source_id,admission.operation_id)
			  AND (confirmation.source_id,confirmation.operation_id)=($1,$2) AND confirmation.confirmed_at IS NULL`, source, e.OperationID)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil || count == 1 {
			return err
		}
		var confirmed bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM cmp_archived_admission_confirmations
			WHERE (source_id,operation_id)=($1,$2) AND confirmed_at IS NOT NULL)`, source, e.OperationID).Scan(&confirmed)
		if err == nil && !confirmed {
			return errArchiveConfirmation
		}
		return err
	})
}

func recordAdmission(ctx context.Context, tx *sql.Tx, source string, e AdmissionEvent, digest [sha256.Size]byte, verifiedBody []byte) error {
	result, err := tx.ExecContext(ctx, `INSERT INTO cmp_archived_admissions
		(source_id,operation_id,delivery_id,accepted_at,body_hash,body) VALUES ($1,$2,$3,$4,$5,$6)
		ON CONFLICT DO NOTHING`, source, e.OperationID, e.DeliveryID, e.AcceptedAt, digest[:], verifiedBody)
	if err != nil {
		return err
	}
	inserted, err := result.RowsAffected()
	if err != nil || inserted == 1 {
		return err
	}
	var matches bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM cmp_archived_admissions
		WHERE (source_id,operation_id,delivery_id,body_hash,body)=($1,$2,$3::uuid,$4,$5))`,
		source, e.OperationID, e.DeliveryID, digest[:], verifiedBody).Scan(&matches)
	if err == nil && !matches {
		return ErrArchiveConflict
	}
	return err
}

func (a AdmissionArchive) durableTransaction(ctx context.Context, apply func(*sql.Tx) error) (retErr error) {
	var connection dbutil.DB = a.db
	var interrupted atomic.Bool
	if a.syncWaits != nil {
		conn, err := a.db.Conn(ctx)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, conn.Close()) }()
		unwatch, err := a.syncWaits.watch(conn, &interrupted)
		if err != nil {
			return err
		}
		defer unwatch()
		connection = conn
	}
	var configLoadedAt sql.NullTime
	err := dbutil.WithTransaction(ctx, connection, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		var synchronous sql.NullString
		var messages string
		if err := tx.QueryRowContext(ctx, `SELECT set_config('client_min_messages','warning',true), CASE
			WHEN current_setting('fsync')<>'on' THEN NULL
			WHEN $1 THEN set_config('synchronous_commit','remote_apply',true)
			WHEN current_setting('synchronous_commit') IN ('off','local','remote_write') THEN set_config('synchronous_commit','on',true)
			ELSE current_setting('synchronous_commit') END,
			CASE WHEN $1 AND current_setting('synchronous_standby_names')<>'' THEN pg_conf_load_time() END`,
			a.standby != nil).Scan(&messages, &synchronous, &configLoadedAt); err != nil {
			return err
		}
		if !synchronous.Valid {
			return errArchiveDurability
		}
		if a.standby != nil && !configLoadedAt.Valid {
			return errArchiveStandby
		}
		return apply(tx)
	})
	if interrupted.Load() {
		return errors.Join(errArchiveCommitWarning, err)
	}
	if err != nil || !configLoadedAt.Valid {
		return err
	}
	// 清空同步组会放行等待中的提交。用同一连接检查配置重载，避免把降级提交确认为成功。
	var unchanged bool
	if err := connection.QueryRowContext(ctx, `SELECT current_setting('synchronous_standby_names')<>''
		AND pg_conf_load_time()=$1`, configLoadedAt.Time).Scan(&unchanged); err != nil {
		return err
	}
	if !unchanged {
		return errArchiveStandby
	}
	return nil
}
