package delivery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/provider"
)

const AdmissionTopic = "operation.admission.accepted"
const AdmissionBodyLimit = 8192
const maxArchiveExport = 50000
const admissionReceiverMigration = "0215_admission_archive_receiver"
const admissionConfirmationMigration = "0216_admission_archive_confirmation"
const admissionStandbyVerificationMigration = "0217_admission_archive_standby_verification"

var (
	ErrArchiveEvent    = errors.New("invalid operation admission event")
	ErrArchiveConflict = errors.New("operation admission conflicts with archived evidence")
	ErrArchiveWindow   = errors.New("invalid operation admission archive window")
	ErrArchiveLimit    = errors.New("operation admission archive window exceeds 50000 records")
)

var admissionField = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:/-]{0,127}$`)

type ArchiveBinding struct {
	Source  string `json:"source"`
	Sink    string `json:"sink"`
	Tenant  string `json:"tenant"`
	Project string `json:"project"`
	Secret  string `json:"secret"`
}

func (b ArchiveBinding) Valid() bool {
	return identifier.MatchString(b.Source) && identifier.MatchString(b.Sink) &&
		identifier.MatchString(b.Tenant) && identifier.MatchString(b.Project) &&
		len(b.Secret) >= 32 && len(b.Secret) <= 512 && strings.TrimSpace(b.Secret) == b.Secret
}

type AdmissionEvent struct {
	DeliveryID    string    `json:"id"`
	Sequence      string    `json:"sequence"`
	SchemaVersion int       `json:"schema_version"`
	Type          string    `json:"type"`
	OccurredAt    time.Time `json:"occurred_at"`
	AcceptedAt    time.Time `json:"accepted_at"`
	Tenant        string    `json:"tenant"`
	Project       string    `json:"project"`
	OperationID   string    `json:"operation_id"`
	AdmissionID   string    `json:"admission_id"`
	Account       string    `json:"account"`
	Region        string    `json:"region"`
	ResourceKind  string    `json:"resource_kind"`
	Action        string    `json:"action"`
	Status        string    `json:"status"`
	AssetID       *string   `json:"asset_id,omitempty"`
	VolumeID      *string   `json:"volume_id,omitempty"`
}

func (e AdmissionEvent) Valid() bool {
	sequence, err := strconv.ParseInt(e.Sequence, 10, 64)
	return publicID.MatchString(e.DeliveryID) && err == nil && sequence > 0 && strconv.FormatInt(sequence, 10) == e.Sequence &&
		e.validTargets() && e.Type == AdmissionTopic && identifier.MatchString(e.Tenant) && identifier.MatchString(e.Project) &&
		admissionField.MatchString(e.OperationID) && e.AdmissionID == "cmp-op-admission-v1:"+e.OperationID &&
		admissionField.MatchString(e.Account) && (e.Region == "" || admissionField.MatchString(e.Region)) &&
		identifier.MatchString(e.ResourceKind) && admissionField.MatchString(e.Action) &&
		archiveTimestamp(e.AcceptedAt) && archiveTimestamp(e.OccurredAt) && !e.OccurredAt.Before(e.AcceptedAt) &&
		(e.Status == "queued" || e.Status == "awaiting_approval")
}

func (e AdmissionEvent) validTargets() bool {
	switch e.SchemaVersion {
	case 1:
		return e.AssetID == nil && e.VolumeID == nil
	case 2:
		if e.AssetID == nil || e.VolumeID == nil || !validAdmissionTargetID(*e.AssetID) || !validAdmissionTargetID(*e.VolumeID) {
			return false
		}
		if e.Action == "attach-volume" || e.Action == "detach-volume" {
			return *e.AssetID != "" && *e.VolumeID != ""
		}
		return true
	default:
		return false
	}
}

func validAdmissionTargetID(value string) bool {
	return len(value) <= provider.MaxObjectIDSize && !strings.ContainsFunc(value, unicode.IsControl)
}

func archiveTimestamp(t time.Time) bool {
	return !t.IsZero() && t.Equal(t.Truncate(time.Microsecond))
}

type AdmissionArchive struct {
	db        *sql.DB
	standby   *sql.DB
	syncWaits *archiveSyncWaits
}

func NewAdmissionArchive(db *sql.DB) AdmissionArchive { return AdmissionArchive{db: db} }

func (a AdmissionArchive) Migrate(ctx context.Context) error {
	if err := dbschema.Apply(ctx, a.db, admissionReceiverMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, a.db, admissionConfirmationMigration); err != nil {
		return err
	}
	return dbschema.Apply(ctx, a.db, admissionStandbyVerificationMigration)
}

func (a AdmissionArchive) Ready(ctx context.Context) error {
	var ready bool
	err := a.db.QueryRowContext(ctx, `SELECT current_setting('transaction_read_only')='off'
		AND current_setting('fsync')='on'
		AND (NOT $4 OR current_setting('synchronous_standby_names')<>'')
		AND (SELECT count(*) FROM cmp_migrations WHERE version IN ($1,$2,$3))=3
		AND has_table_privilege('cmp_archived_admissions','INSERT')
		AND has_table_privilege('cmp_archived_admissions','SELECT')
		AND has_table_privilege('cmp_archived_admission_confirmations','SELECT')
		AND has_table_privilege('cmp_archived_admission_confirmations','INSERT')
		AND has_column_privilege('cmp_archived_admission_confirmations','confirmed_at','UPDATE')
		AND (NOT $4 OR has_column_privilege('cmp_archived_admission_confirmations','standby_verified_at','UPDATE'))`,
		admissionReceiverMigration, admissionConfirmationMigration, admissionStandbyVerificationMigration, a.standby != nil).Scan(&ready)
	if err != nil {
		return err
	}
	if !ready {
		return errors.New("operation admission archive is not ready for durable writes")
	}
	if a.standby == nil {
		return nil
	}
	return a.standbyReady(ctx)
}

type AdmissionExport struct {
	Version  int                 `json:"version"`
	Source   string              `json:"source"`
	From     time.Time           `json:"from"`
	Through  time.Time           `json:"through"`
	Receipts []ArchivedAdmission `json:"receipts"`
}

type ArchivedAdmission struct {
	AdmissionEvent
	BodySHA256        string     `json:"body_sha256"`
	ReceivedAt        time.Time  `json:"received_at"`
	ConfirmedAt       *time.Time `json:"confirmed_at,omitempty"`
	StandbyVerifiedAt *time.Time `json:"standby_verified_at,omitempty"`
}

func (a AdmissionArchive) Export(ctx context.Context, source string, from, through time.Time) (AdmissionExport, error) {
	return a.ExportForReview(ctx, source, from, through, nil)
}

func (a AdmissionArchive) ExportForReview(ctx context.Context, source string, from, through time.Time, reviewedIDs []string) (AdmissionExport, error) {
	if !identifier.MatchString(source) || !archiveTimestamp(from) || !archiveTimestamp(through) || through.Before(from) {
		return AdmissionExport{}, ErrArchiveWindow
	}
	if len(reviewedIDs) > maxArchiveExport {
		return AdmissionExport{}, ErrArchiveLimit
	}
	const columns = "operation_id,delivery_id,accepted_at,received_at,body,body_hash"
	rows, err := a.db.QueryContext(ctx, `WITH selected AS (
		SELECT `+columns+` FROM cmp_archived_admissions WHERE source_id=$1 AND accepted_at BETWEEN $2 AND $3
		UNION ALL
		SELECT `+columns+` FROM cmp_archived_admissions WHERE source_id=$1 AND accepted_at<$2 AND operation_id=ANY($4::text[])
	)
	SELECT selected.operation_id,delivery_id::text,accepted_at,received_at,body,body_hash,confirmation.confirmed_at,confirmation.standby_verified_at
	FROM selected LEFT JOIN cmp_archived_admission_confirmations AS confirmation
	  ON confirmation.source_id=$1 AND confirmation.operation_id=selected.operation_id
	ORDER BY accepted_at,selected.operation_id COLLATE "C" LIMIT $5`, source, from, through, reviewedIDs, maxArchiveExport+1)
	if err != nil {
		return AdmissionExport{}, err
	}
	receipts, err := readArchivedAdmissions(rows, maxArchiveExport)
	if err != nil {
		return AdmissionExport{}, err
	}
	return AdmissionExport{Version: 1, Source: source, From: from.UTC(), Through: through.UTC(), Receipts: receipts}, nil
}

func (a AdmissionArchive) Lookup(ctx context.Context, source string, ids []string) ([]ArchivedAdmission, error) {
	if !identifier.MatchString(source) {
		return nil, ErrBinding
	}
	rows, err := a.db.QueryContext(ctx, `SELECT admission.operation_id,delivery_id::text,accepted_at,received_at,body,body_hash,
		  confirmation.confirmed_at,confirmation.standby_verified_at
		FROM cmp_archived_admissions AS admission LEFT JOIN cmp_archived_admission_confirmations AS confirmation
		  USING (source_id,operation_id)
		WHERE admission.source_id=$1 AND admission.operation_id=ANY($2::text[])`, source, ids)
	if err != nil {
		return nil, err
	}
	return readArchivedAdmissions(rows, len(ids))
}

func readArchivedAdmissions(rows *sql.Rows, limit int) (_ []ArchivedAdmission, retErr error) {
	receipts := []ArchivedAdmission{}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	for rows.Next() {
		if len(receipts) == limit {
			return nil, ErrArchiveLimit
		}
		var operationID, deliveryID string
		var acceptedAt time.Time
		var confirmedAt, standbyVerifiedAt sql.NullTime
		var body, digest []byte
		var receipt ArchivedAdmission
		if err := rows.Scan(&operationID, &deliveryID, &acceptedAt, &receipt.ReceivedAt, &body, &digest, &confirmedAt, &standbyVerifiedAt); err != nil {
			return nil, err
		}
		actual := sha256.Sum256(body)
		if !bytes.Equal(actual[:], digest) {
			return nil, ErrArchiveConflict
		}
		if err := json.Unmarshal(body, &receipt.AdmissionEvent); err != nil {
			return nil, err
		}
		if !receipt.Valid() || receipt.OperationID != operationID || receipt.DeliveryID != deliveryID || !receipt.AcceptedAt.Equal(acceptedAt) {
			return nil, ErrArchiveConflict
		}
		receipt.BodySHA256 = hex.EncodeToString(digest)
		receipt.ReceivedAt = receipt.ReceivedAt.UTC()
		if confirmedAt.Valid {
			confirmed := confirmedAt.Time.UTC()
			if confirmed.Before(receipt.ReceivedAt) {
				return nil, ErrArchiveConflict
			}
			receipt.ConfirmedAt = &confirmed
		}
		if standbyVerifiedAt.Valid {
			verified := standbyVerifiedAt.Time.UTC()
			if receipt.ConfirmedAt == nil || verified.Before(*receipt.ConfirmedAt) {
				return nil, ErrArchiveConflict
			}
			receipt.StandbyVerifiedAt = &verified
		}
		receipts = append(receipts, receipt)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return receipts, nil
}
