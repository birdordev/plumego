package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/operations"
)

var (
	errInvalidAdmissionReview = errors.New("invalid operation recovery review")
	errDuplicateReview        = errors.New("operation recovery review contains a duplicate operation ID")
	errReviewMissingOutcome   = errors.New("an archived admission has no reviewed outcome")
	errReviewMissingAdmission = errors.New("a reviewed operation has no archived admission at the recovery cutoff")
	errReviewScopeMismatch    = errors.New("reviewed operation scope differs from the archived admission")
	errDraftTooLarge          = errors.New("operation recovery draft exceeds the verifier size limit")
)

type admissionReview struct {
	Version                       int               `json:"version"`
	Generation                    int64             `json:"generation"`
	FreezeEvidence                string            `json:"freeze_evidence_ref"`
	Evidence                      string            `json:"evidence_ref"`
	CutoffAt                      time.Time         `json:"cutoff_at"`
	CoverageFrom                  time.Time         `json:"coverage_from"`
	Outcomes                      []reviewedOutcome `json:"outcomes"`
	RequireArchiveResourceBinding bool              `json:"require_archive_resource_binding,omitempty"`
}

type reviewedOutcome struct {
	OperationID       string  `json:"operation_id"`
	Tenant            string  `json:"tenant"`
	Project           string  `json:"project"`
	Status            string  `json:"status"`
	ProviderRequestID *string `json:"provider_request_id,omitempty"`
}

func RunAdmissionArchiveProof(ctx context.Context, archive delivery.AdmissionArchive, source string, input io.Reader, out io.Writer) error {
	review, err := readAdmissionReview(input)
	if err != nil {
		return err
	}
	proof := operations.RecoveryProof{Version: operations.RecoveryProofResourceKindVersion, Generation: review.Generation, FreezeEvidence: review.FreezeEvidence,
		Evidence: review.Evidence, CutoffAt: review.CutoffAt.UTC(), CoverageFrom: review.CoverageFrom.UTC(),
		ExpectedOperations: []operations.RecoveryAdmission{}, RequireArchiveResourceBinding: review.RequireArchiveResourceBinding}
	if review.RequireArchiveResourceBinding {
		proof.Version = operations.RecoveryProofVersion
	}
	if proof.Validate() != nil {
		return errInvalidAdmissionReview
	}
	outcomes := make(map[string]reviewedOutcome, len(review.Outcomes))
	ids := make([]string, 0, len(review.Outcomes))
	for _, item := range review.Outcomes {
		if item.OperationID == "" || item.Tenant == "" || item.Project == "" || (item.Status != "succeeded" && item.Status != "failed") {
			return errInvalidAdmissionReview
		}
		if _, duplicate := outcomes[item.OperationID]; duplicate {
			return errDuplicateReview
		}
		outcomes[item.OperationID] = item
		ids = append(ids, item.OperationID)
	}
	receipts, err := archive.ExportForReview(ctx, source, proof.CoverageFrom, proof.CutoffAt, ids)
	if errors.Is(err, delivery.ErrArchiveWindow) || errors.Is(err, delivery.ErrArchiveLimit) || errors.Is(err, delivery.ErrArchiveConflict) {
		return err
	}
	if err != nil {
		return errors.New("operation admission archive is unavailable")
	}
	for _, receipt := range receipts.Receipts {
		outcome, ok := outcomes[receipt.OperationID]
		if !ok {
			return fmt.Errorf("%w: %s", errReviewMissingOutcome, receipt.OperationID)
		}
		if receipt.Tenant != outcome.Tenant || receipt.Project != outcome.Project {
			return fmt.Errorf("%w: %s", errReviewScopeMismatch, receipt.OperationID)
		}
		if receipt.AssetID != nil {
			proof.Version = operations.RecoveryProofVersion
		}
		proof.ExpectedOperations = append(proof.ExpectedOperations, operations.RecoveryAdmission{
			ID: receipt.OperationID, Tenant: receipt.Tenant, Project: receipt.Project, Account: receipt.Account,
			Region: receipt.Region, ResourceKind: receipt.ResourceKind, Action: receipt.Action, AcceptedAt: receipt.AcceptedAt.UTC(),
			Status: outcome.Status, ProviderRequestID: outcome.ProviderRequestID, AssetID: receipt.AssetID, VolumeID: receipt.VolumeID,
		})
		delete(outcomes, receipt.OperationID)
	}
	if len(outcomes) != 0 {
		return errReviewMissingAdmission
	}
	if proof.Validate() != nil {
		return errInvalidAdmissionReview
	}
	encoded, err := json.Marshal(proof)
	if err != nil {
		return err
	}
	if len(encoded) >= maxReleaseArtifact {
		return errDraftTooLarge
	}
	_, err = out.Write(append(encoded, '\n'))
	return err
}

func readAdmissionReview(input io.Reader) (admissionReview, error) {
	var review admissionReview
	if input == nil {
		return review, errInvalidAdmissionReview
	}
	raw, err := io.ReadAll(io.LimitReader(input, maxReleaseArtifact+1))
	if err != nil || len(raw) > maxReleaseArtifact || !models.DecodeUniqueJSONObject(raw, &review, true) || review.Version != 1 ||
		review.Outcomes == nil || len(review.Outcomes) > operations.MaxRecoveryProofOperations {
		return admissionReview{}, errInvalidAdmissionReview
	}
	return review, nil
}
