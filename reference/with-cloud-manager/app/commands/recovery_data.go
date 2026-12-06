package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

type recoveryDataCapture struct {
	File       string    `json:"file"`
	CapturedAt time.Time `json:"captured_at"`
}

type recoveryDataRequest struct {
	Plan               models.RecoveryDataPlan `json:"plan"`
	ControlPlane       string                  `json:"control_plane"`
	PostCutCommittedAt time.Time               `json:"post_cut_committed_at"`
	Source             recoveryDataCapture     `json:"source"`
	Target             recoveryDataCapture     `json:"target"`
}

type recoveryDataControl struct {
	operation, source, target, readback string
	lifecycle                           operations.OperationEvidenceLifecycle
	checkedAt                           time.Time
}

func databaseRecoveryDataControl(report operations.DatabaseRecoveryEvidenceReport) recoveryDataControl {
	return recoveryDataControl{report.Operation, report.AssetID, report.Intent.TargetID, report.ReadbackFingerprint, report.Lifecycle, report.CheckedAt}
}

func cacheRecoveryDataControl(report operations.CacheRecoveryEvidenceReport) recoveryDataControl {
	return recoveryDataControl{report.Operation, report.AssetID, report.Intent.TargetID, report.ReadbackFingerprint, report.Lifecycle, report.CheckedAt}
}

func ValidDatabaseRecoveryDataCommand(args []string) bool {
	return (len(args) == 2 && args[0] == "baseline") || (len(args) == 1 && args[0] == "attest")
}

func RunDatabaseRecoveryData(args []string, input io.Reader, output io.Writer) error {
	if !ValidDatabaseRecoveryDataCommand(args) {
		return errors.New("usage: database-recovery-data {baseline RUN_ID,attest}")
	}
	return runRecoveryData(models.DatabaseRecoveryData, args, input, output)
}

func runRecoveryData(domain models.RecoveryDataDomain, args []string, input io.Reader, output io.Writer) error {
	if args[0] == "baseline" {
		data, err := readRecoveryDataInput(input, models.RecoveryDataMaxSize)
		if err != nil {
			return err
		}
		baseline, err := domain.CaptureBaseline(bytes.NewReader(data), args[1], time.Now())
		if err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(baseline)
	}
	data, err := readRecoveryDataInput(input, 8<<10)
	if err != nil {
		return err
	}
	var request recoveryDataRequest
	if !models.DecodeUniqueJSONObject(data, &request, true) || !request.Plan.Valid() {
		return errors.New("invalid recovery data capture request")
	}
	return attestRecoveryData(domain, request, output)
}

func attestRecoveryData(domain models.RecoveryDataDomain, input recoveryDataRequest, output io.Writer) error {
	raw, err := readReleaseFile(input.ControlPlane, 64<<10)
	if err != nil {
		return err
	}
	control, ok := decodeRecoveryDataControl(domain, raw)
	if !ok || !control.lifecycle.Valid(control.operation) || !models.ValidRequestSegment(control.operation) ||
		!models.ValidRequestSegment(control.target) || control.target == control.source || !validReleaseHex(control.readback, 32) ||
		control.checkedAt.Before(control.lifecycle.Complete.RecordedAt) {
		return errors.New("invalid successful recovery control-plane evidence")
	}
	source, err := readReleaseFile(input.Source.File, models.RecoveryDataMaxSize)
	if err != nil {
		return err
	}
	target, err := readReleaseFile(input.Target.File, models.RecoveryDataMaxSize)
	if err != nil {
		return err
	}
	if err := domain.VerifySamples(bytes.NewReader(source), bytes.NewReader(target), input.Plan); err != nil {
		return err
	}
	report := models.RecoveryDataEvidence{
		Version: models.RecoveryDataVersion, OperationID: control.operation, TargetID: control.target,
		ControlPlaneSHA256: releaseSHA256(raw), Plan: input.Plan, PostCutCommittedAt: input.PostCutCommittedAt.UTC(),
		SourceCapturedAt: input.Source.CapturedAt.UTC(), TargetCapturedAt: input.Target.CapturedAt.UTC(), CheckedAt: time.Now().UTC(),
	}
	if !report.ValidTimeline(control.lifecycle.Dispatch.RecordedAt, control.lifecycle.Complete.RecordedAt) || report.CheckedAt.Before(control.checkedAt) {
		return errors.New("invalid recovery data capture timeline")
	}
	return json.NewEncoder(output).Encode(report)
}

func decodeRecoveryDataControl(domain models.RecoveryDataDomain, raw []byte) (recoveryDataControl, bool) {
	if domain == models.CacheRecoveryData {
		var report operations.CacheRecoveryEvidenceReport
		ok := models.DecodeUniqueJSONObject(raw, &report, true) && report.Version == operations.CacheRecoveryEvidenceVersion && report.Passed && report.Failure == ""
		return cacheRecoveryDataControl(report), ok
	}
	var report operations.DatabaseRecoveryEvidenceReport
	ok := models.DecodeUniqueJSONObject(raw, &report, true) && report.Version == operations.DatabaseRecoveryEvidenceVersion && report.Passed && report.Failure == ""
	return databaseRecoveryDataControl(report), ok
}

func readRecoveryDataInput(input io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(input, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errors.New("recovery data input is unreadable or oversized")
	}
	return data, nil
}
