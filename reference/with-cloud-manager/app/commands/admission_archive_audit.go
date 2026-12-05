package commands

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

var errInvalidAdmissionAudit = errors.New("invalid client operation admission report or audit cutoff")
var ErrAdmissionAuditIncomplete = errors.New("operation admission archive coverage was not demonstrated")

type admissionArchiveAudit struct {
	StandbyVerificationRequired    bool                  `json:"standby_verification_required,omitempty"`
	APIStandbyReceiptRequired      bool                  `json:"api_standby_receipt_required,omitempty"`
	ArchiveResourceBindingRequired bool                  `json:"archive_resource_binding_required,omitempty"`
	ClientReceiptBindingRequired   bool                  `json:"client_receipt_binding_required,omitempty"`
	Version                        int                   `json:"version"`
	Source                         string                `json:"source"`
	Tenant                         string                `json:"tenant"`
	Project                        string                `json:"project"`
	ReportSHA256                   string                `json:"client_report_sha256"`
	WorkloadSHA256                 string                `json:"workload_sha256"`
	From                           time.Time             `json:"from"`
	Until                          time.Time             `json:"until"`
	CutoffAt                       time.Time             `json:"cutoff_at"`
	ClientStopped                  bool                  `json:"client_interrupted"`
	Counts                         admissionAuditCounts  `json:"counts"`
	Findings                       []admissionAuditEntry `json:"findings"`
	Passed                         bool                  `json:"passed"`
	expectedAPIRevision            string
	clientReportObjectSHA256       string
}

type admissionAuditCounts struct {
	ClientReceiptsMatched int `json:"client_receipts_matched,omitempty"`
	ConfirmedBefore       int `json:"confirmed_by_cutoff"`
	ArchivedBefore        int `json:"archived_by_cutoff"`
	APIStandbyBefore      int `json:"api_standby_receipts_by_cutoff,omitempty"`
	APIStandbyUnverified  int `json:"api_standby_receipts_unverified,omitempty"`
	ArchivedLate          int `json:"archived_after_cutoff"`
	Unconfirmed           int `json:"archive_unconfirmed"`
	Missing               int `json:"archive_missing"`
	Conflicts             int `json:"archive_conflict"`
	ConfirmedAfter        int `json:"confirmed_after_cutoff"`
	Uncertain             int `json:"uncertain_requests"`
	Rejected              int `json:"rejected_requests"`
	NotAttempted          int `json:"not_attempted_requests"`
}

type admissionAuditEntry struct {
	Index             int        `json:"index"`
	State             string     `json:"state"`
	OperationID       string     `json:"operation_id,omitempty"`
	ReceivedAt        *time.Time `json:"archive_received_at,omitempty"`
	ConfirmedAt       *time.Time `json:"archive_confirmed_at,omitempty"`
	StandbyVerifiedAt *time.Time `json:"archive_standby_verified_at,omitempty"`
}

type observedAdmission struct {
	index        int
	position     int
	id           string
	clientDigest string
}

func RunAdmissionArchiveAudit(ctx context.Context, archive delivery.AdmissionArchive, source string, cutoff time.Time, in io.Reader, out io.Writer) error {
	report, digest, err := readClientAdmissionReport(in, cutoff)
	if err != nil {
		return err
	}
	result := newAdmissionArchiveAudit(report, source, digest, cutoff)
	expected, ids, err := result.collect(report)
	if err != nil {
		return err
	}
	saved, err := archive.Lookup(ctx, source, ids)
	if errors.Is(err, delivery.ErrBinding) || errors.Is(err, delivery.ErrArchiveConflict) {
		return err
	}
	if err != nil {
		return errors.New("operation admission archive is unavailable")
	}
	byID := make(map[string]delivery.ArchivedAdmission, len(saved))
	for _, receipt := range saved {
		byID[receipt.OperationID] = receipt
	}
	result.evaluate(expected, byID, true)
	if err := json.NewEncoder(out).Encode(result); err != nil {
		return err
	}
	if !result.Passed {
		return ErrAdmissionAuditIncomplete
	}
	return nil
}

func newAdmissionArchiveAudit(report operationAdmissionReport, source, digest string, cutoff time.Time) admissionArchiveAudit {
	return admissionArchiveAudit{Version: 1, Source: source, Tenant: report.Tenant, Project: report.Project, ReportSHA256: digest,
		WorkloadSHA256: report.ManifestSHA256, From: report.From.UTC(), Until: report.Until.UTC(), CutoffAt: cutoff.UTC(),
		ClientStopped: report.Interrupted, Findings: []admissionAuditEntry{}}
}

func (r *admissionArchiveAudit) evaluate(expected []observedAdmission, byID map[string]delivery.ArchivedAdmission, compareClientReceipts bool) {
	for _, item := range expected {
		receipt, found := byID[item.id]
		r.compare(item, receipt, found, compareClientReceipts)
	}
	r.Passed = !r.ClientStopped && r.Counts.ConfirmedBefore > 0 &&
		r.Counts.ConfirmedBefore == r.Counts.ArchivedBefore && r.Counts.Uncertain == 0 && r.Counts.APIStandbyUnverified == 0
}

func readClientAdmissionReport(in io.Reader, cutoff time.Time) (operationAdmissionReport, string, error) {
	var report operationAdmissionReport
	if in == nil || cutoff.IsZero() {
		return report, "", errInvalidAdmissionAudit
	}
	raw, err := io.ReadAll(io.LimitReader(in, maxReleaseArtifact+1))
	if err != nil || len(raw) > maxReleaseArtifact || !models.DecodeUniqueJSONObject(raw, &report, true) || report.Version != 1 ||
		!releaseIdentifier(report.Tenant) || !releaseIdentifier(report.Project) || !validReleaseHex(report.ManifestSHA256, 32) ||
		report.From.IsZero() || !report.From.Before(report.Until) || cutoff.Before(report.From) ||
		report.Until.Sub(report.From) > 10*time.Minute || report.FinishedAt.IsZero() ||
		len(report.Samples) == 0 || len(report.Samples) > operations.LatencyLimit {
		return operationAdmissionReport{}, "", errInvalidAdmissionAudit
	}
	if _, err := projecthttp.BaseURL(report.APIBase); err != nil {
		return operationAdmissionReport{}, "", errInvalidAdmissionAudit
	}
	return report, releaseSHA256(raw), nil
}

func (r *admissionArchiveAudit) collect(report operationAdmissionReport) ([]observedAdmission, []string, error) {
	var expected []observedAdmission
	var ids []string
	seen := make(map[string]bool)
	for i, sample := range report.Samples {
		observedAt, valid := observedAdmissionResponse(report, i, sample)
		if !valid {
			return nil, nil, errInvalidAdmissionAudit
		}
		switch sample.State {
		case "accepted":
			for position, id := range sample.OperationIDs {
				if !releaseIdentifier(id) || seen[id] {
					return nil, nil, errInvalidAdmissionAudit
				}
				seen[id] = true
				if observedAt.After(r.CutoffAt) {
					r.Counts.ConfirmedAfter++
					continue
				}
				r.Counts.ConfirmedBefore++
				r.recordAPIStandbyReceipt(sample, id)
				item := observedAdmission{index: sample.Index, position: position, id: id}
				if len(sample.ReceiptSHA256) != 0 {
					item.clientDigest = sample.ReceiptSHA256[position]
				}
				expected = append(expected, item)
				ids = append(ids, id)
			}
		case "unknown", "invalid_receipt", "duplicate_receipt":
			if !sample.SentAt.After(r.CutoffAt) {
				r.Counts.Uncertain++
				r.Findings = append(r.Findings, admissionAuditEntry{Index: sample.Index, State: sample.State})
			}
		case "rejected":
			r.Counts.Rejected++
		case "not_sent", "dropped":
			r.Counts.NotAttempted++
		}
	}
	return expected, ids, nil
}

func (r *admissionArchiveAudit) recordAPIStandbyReceipt(sample operationAdmissionSample, operationID string) {
	if !r.APIStandbyReceiptRequired {
		return
	}
	var issue string
	switch {
	case !sample.APIStandbyReceipt:
		issue = "api_standby_receipt_unverified"
	case r.expectedAPIRevision != "" && r.expectedAPIRevision != sample.APIRevision:
		issue = "api_standby_receipt_revision_unverified"
	default:
		r.Counts.APIStandbyBefore++
		return
	}
	r.Counts.APIStandbyUnverified++
	r.Findings = append(r.Findings, admissionAuditEntry{Index: sample.Index, OperationID: operationID, State: issue})
}

func observedAdmissionResponse(report operationAdmissionReport, i int, sample operationAdmissionSample) (time.Time, bool) {
	if sample.Index != i+1 || !releaseIdentifier(sample.Case) {
		return time.Time{}, false
	}
	if (sample.APIStandbyReceipt || sample.APIRevision != "") && sample.State != "accepted" && sample.State != "duplicate_receipt" {
		return time.Time{}, false
	}
	if sample.APIRevision != "" && !models.ValidBuildRevision(sample.APIRevision) {
		return time.Time{}, false
	}
	if len(sample.ReceiptSHA256) > 0 && len(sample.ReceiptSHA256) != len(sample.OperationIDs) {
		return time.Time{}, false
	}
	for _, digest := range sample.ReceiptSHA256 {
		if !validReleaseHex(digest, sha256.Size) {
			return time.Time{}, false
		}
	}
	if sample.State == "not_sent" || sample.State == "dropped" {
		return time.Time{}, sample.SentAt == nil && sample.HTTPStatus == 0 && sample.RTTMS == 0 && len(sample.OperationIDs) == 0
	}
	if sample.SentAt == nil || sample.SentAt.Before(report.From) || !sample.SentAt.Before(report.Until) ||
		sample.RTTMS <= 0 || sample.RTTMS > durationMS(time.Hour) {
		return time.Time{}, false
	}
	observedAt := sample.observedAt()
	if observedAt.After(report.FinishedAt) {
		return time.Time{}, false
	}
	switch sample.State {
	case "accepted", "duplicate_receipt":
		validIDs := (sample.BatchID == "" && len(sample.OperationIDs) == 1) ||
			(releaseIdentifier(sample.BatchID) && len(sample.OperationIDs) > 0 && len(sample.OperationIDs) <= operations.MaxBatchItems)
		return observedAt, sample.HTTPStatus == http.StatusAccepted && validIDs
	case "invalid_receipt":
		return observedAt, sample.HTTPStatus == http.StatusAccepted && len(sample.OperationIDs) == 0
	case "rejected":
		return observedAt, sample.HTTPStatus >= 400 && sample.HTTPStatus < 500 && sample.HTTPStatus != http.StatusRequestTimeout && len(sample.OperationIDs) == 0
	case "unknown":
		return observedAt, sample.HTTPStatus != http.StatusAccepted && len(sample.OperationIDs) == 0
	}
	return time.Time{}, false
}

func (r *admissionArchiveAudit) compare(item observedAdmission, receipt delivery.ArchivedAdmission, found, compareClientReceipts bool) {
	finding := admissionAuditEntry{Index: item.index, OperationID: item.id}
	switch {
	case !found:
		r.Counts.Missing++
		finding.State = "archive_missing"
	case receipt.Tenant != r.Tenant || receipt.Project != r.Project || receipt.AcceptedAt.Before(r.From) ||
		!receipt.AcceptedAt.Before(r.Until) || receipt.AcceptedAt.After(r.CutoffAt):
		r.Counts.Conflicts++
		finding.State = "archive_conflict"
	case receipt.ConfirmedAt == nil:
		r.Counts.Unconfirmed++
		finding.State, finding.ReceivedAt = "archive_unconfirmed", &receipt.ReceivedAt
	case receipt.ConfirmedAt.After(r.CutoffAt):
		r.Counts.ArchivedLate++
		finding.State, finding.ReceivedAt, finding.ConfirmedAt = "archived_after_cutoff", &receipt.ReceivedAt, receipt.ConfirmedAt
	case r.StandbyVerificationRequired && receipt.StandbyVerifiedAt == nil:
		r.Counts.Unconfirmed++
		finding.State, finding.ReceivedAt, finding.ConfirmedAt = "archive_standby_unverified", &receipt.ReceivedAt, receipt.ConfirmedAt
	case r.StandbyVerificationRequired && receipt.StandbyVerifiedAt.After(r.CutoffAt):
		r.Counts.ArchivedLate++
		finding.State, finding.ReceivedAt, finding.ConfirmedAt = "archive_standby_after_cutoff", &receipt.ReceivedAt, receipt.ConfirmedAt
		finding.StandbyVerifiedAt = receipt.StandbyVerifiedAt
	case compareClientReceipts && r.ClientReceiptBindingRequired && (item.clientDigest == "" || receipt.AssetID == nil):
		r.Counts.Conflicts++
		finding.State = "archive_client_receipt_unverified"
	default:
		if compareClientReceipts && item.clientDigest != "" && receipt.AssetID != nil {
			if archivedOperationReceipt(receipt.AdmissionEvent).digest() != item.clientDigest {
				r.Counts.Conflicts++
				finding.State = "archive_client_receipt_mismatch"
				break
			}
			r.Counts.ClientReceiptsMatched++
		}
		r.Counts.ArchivedBefore++
		return
	}
	r.Findings = append(r.Findings, finding)
}

func archivedOperationReceipt(event delivery.AdmissionEvent) operationAdmissionReceipt {
	return operationAdmissionReceipt{ID: event.OperationID, CreatedAt: event.AcceptedAt,
		operationAdmissionScope: operationAdmissionScope{Account: event.Account, Region: event.Region, Action: event.Action,
			ResourceKind: provider.Kind(event.ResourceKind), AssetID: *event.AssetID, VolumeID: *event.VolumeID}}
}
