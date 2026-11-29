package delivery

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var errArchiveStandbyEvidence = errors.New("operation admission archive standby evidence is unavailable")

const archiveStandbyAvailable = "pg_is_in_recovery() AND current_setting('fsync')='on'"

func (a AdmissionArchive) standbyReady(ctx context.Context) error {
	var ready bool
	err := a.standby.QueryRowContext(ctx, `SELECT `+archiveStandbyAvailable+`
		AND has_table_privilege('cmp_archived_admissions','SELECT')
		AND has_table_privilege('cmp_archived_admission_confirmations','SELECT')`).Scan(&ready)
	if err != nil || !ready {
		return errors.Join(errArchiveStandbyEvidence, err)
	}
	return nil
}

type archiveConfirmation struct {
	at              sql.NullTime
	standbyVerified bool
}

func (a AdmissionArchive) verifyStandbyReceipt(ctx context.Context, source string, event AdmissionEvent, digest, body []byte,
	requireConfirmation bool,
) (archiveConfirmation, error) {
	const receipt = `FROM cmp_archived_admissions JOIN cmp_archived_admission_confirmations USING (source_id,operation_id)
		WHERE source_id=$1 AND operation_id=$2 AND delivery_id=$3 AND body_hash=$4 AND body=$5 AND accepted_at=$6`
	var received time.Time
	var confirmation archiveConfirmation
	if err := a.db.QueryRowContext(ctx, "SELECT received_at,confirmed_at,standby_verified_at IS NOT NULL "+receipt+
		" AND (NOT $7 OR confirmed_at>=received_at)", source, event.OperationID, event.DeliveryID, digest, body, event.AcceptedAt,
		requireConfirmation).Scan(&received, &confirmation.at, &confirmation.standbyVerified); err != nil {
		return archiveConfirmation{}, errors.Join(errArchiveStandbyEvidence, err)
	}
	var matches bool
	err := a.standby.QueryRowContext(ctx, "SELECT "+archiveStandbyAvailable+" AND EXISTS (SELECT 1 "+receipt+
		" AND received_at=$8 AND (NOT $7 OR confirmed_at=$9))",
		source, event.OperationID, event.DeliveryID, digest, body, event.AcceptedAt, requireConfirmation, received, confirmation.at).Scan(&matches)
	if err != nil || !matches {
		return archiveConfirmation{}, errors.Join(errArchiveStandbyEvidence, err)
	}
	return confirmation, nil
}

func (a AdmissionArchive) recordStandbyVerification(ctx context.Context, source, operationID string, confirmedAt time.Time) error {
	return a.durableTransaction(ctx, func(tx *sql.Tx) error {
		// Record the first verification only after the actual read-back; concurrent redelivery keeps the already-written timestamp.
		result, err := tx.ExecContext(ctx, `UPDATE cmp_archived_admission_confirmations
			SET standby_verified_at=COALESCE(standby_verified_at,GREATEST(clock_timestamp(),confirmed_at))
			WHERE (source_id,operation_id)=($1,$2) AND confirmed_at=$3`, source, operationID, confirmedAt)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err == nil && count != 1 {
			return errArchiveStandbyEvidence
		}
		return err
	})
}
