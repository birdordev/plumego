package operations

import (
	"context"
	"database/sql"

	"github.com/birdordev/plumego/x/messaging/mq"
)

const ConsecutiveEvidenceMigration = "0237_operation_consecutive_evidence"

type observationEvidence uint8

const (
	resourceAbsenceEvidence observationEvidence = iota
	elasticIPBindingEvidence
	backendAbsenceEvidence
)

// recordConsecutiveEvidence 将证据绑定到已持有租约的尝试号。旧版未标注的计数从新一轮重新累计。
func recordConsecutiveEvidence(ctx context.Context, tx *sql.Tx, task mq.Task, evidence observationEvidence, confirmed bool) (int16, error) {
	table, column := "cmp_network_intents", "absence_observations"
	switch evidence {
	case resourceAbsenceEvidence:
	case elasticIPBindingEvidence:
		column = "binding_observations"
	case backendAbsenceEvidence:
		table = "cmp_load_balancer_backend_detach_intents"
	default:
		return 0, ErrInvalid
	}
	var count int16
	err := tx.QueryRowContext(ctx, `UPDATE `+table+` SET `+column+`=CASE
		WHEN NOT $2::bool THEN 0
		WHEN last_confirmation_attempt=$3::integer THEN `+column+`
		WHEN last_confirmation_attempt>0 AND last_confirmation_attempt=$3::integer-1 THEN LEAST(`+column+`+1,2)
		ELSE 1 END,
		last_confirmation_attempt=CASE WHEN $2::bool THEN $3::integer ELSE 0 END
		WHERE operation_id=$1 RETURNING `+column, task.ID, confirmed, task.Attempts).Scan(&count)
	return count, err
}
