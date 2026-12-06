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

type databaseRecoveryDataCapture struct {
	File       string    `json:"file"`
	CapturedAt time.Time `json:"captured_at"`
}

type databaseRecoveryDataRequest struct {
	Plan               models.DatabaseRecoveryDataPlan `json:"plan"`
	ControlPlane       string                          `json:"control_plane"`
	PostCutCommittedAt time.Time                       `json:"post_cut_committed_at"`
	Source             databaseRecoveryDataCapture     `json:"source"`
	Target             databaseRecoveryDataCapture     `json:"target"`
}

func ValidDatabaseRecoveryDataCommand(args []string) bool {
	return (len(args) == 2 && args[0] == "baseline") || (len(args) == 1 && args[0] == "attest")
}

func RunDatabaseRecoveryData(args []string, input io.Reader, output io.Writer) error {
	if !ValidDatabaseRecoveryDataCommand(args) {
		return errors.New("usage: database-recovery-data {baseline RUN_ID,attest}")
	}
	if args[0] == "baseline" {
		data, err := readDatabaseRecoveryDataInput(input, models.DatabaseRecoveryDataMaxSize)
		if err != nil {
			return err
		}
		baseline, err := models.CaptureDatabaseRecoveryDataBaseline(bytes.NewReader(data), args[1], time.Now())
		if err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(baseline)
	}
	data, err := readDatabaseRecoveryDataInput(input, 8<<10)
	if err != nil {
		return err
	}
	var request databaseRecoveryDataRequest
	if !models.DecodeUniqueJSONObject(data, &request, true) || !request.Plan.Valid() {
		return errors.New("invalid database recovery data capture request")
	}
	return attestDatabaseRecoveryData(request, output)
}

func attestDatabaseRecoveryData(input databaseRecoveryDataRequest, output io.Writer) error {
	raw, err := readReleaseFile(input.ControlPlane, 64<<10)
	if err != nil {
		return err
	}
	var control operations.DatabaseRecoveryEvidenceReport
	if !models.DecodeUniqueJSONObject(raw, &control, true) || control.Version != operations.DatabaseRecoveryEvidenceVersion ||
		!control.Passed || control.Failure != "" || !control.Lifecycle.Valid(control.Operation) || !models.ValidRequestSegment(control.Operation) ||
		!models.ValidRequestSegment(control.Intent.TargetID) || control.Intent.TargetID == control.AssetID ||
		!validReleaseHex(control.ReadbackFingerprint, 32) || control.CheckedAt.Before(control.Lifecycle.Complete.RecordedAt) {
		return errors.New("invalid successful database recovery control-plane evidence")
	}
	source, err := readReleaseFile(input.Source.File, models.DatabaseRecoveryDataMaxSize)
	if err != nil {
		return err
	}
	target, err := readReleaseFile(input.Target.File, models.DatabaseRecoveryDataMaxSize)
	if err != nil {
		return err
	}
	if err := models.VerifyDatabaseRecoveryDataSamples(bytes.NewReader(source), bytes.NewReader(target), input.Plan); err != nil {
		return err
	}
	report := models.DatabaseRecoveryDataEvidence{
		Version: models.DatabaseRecoveryDataVersion, OperationID: control.Operation, TargetID: control.Intent.TargetID,
		ControlPlaneSHA256: releaseSHA256(raw), Plan: input.Plan, PostCutCommittedAt: input.PostCutCommittedAt.UTC(),
		SourceCapturedAt: input.Source.CapturedAt.UTC(), TargetCapturedAt: input.Target.CapturedAt.UTC(), CheckedAt: time.Now().UTC(),
	}
	if !report.ValidTimeline(control.Lifecycle.Dispatch.RecordedAt, control.Lifecycle.Complete.RecordedAt) || report.CheckedAt.Before(control.CheckedAt) {
		return errors.New("invalid database recovery data capture timeline")
	}
	return json.NewEncoder(output).Encode(report)
}

func readDatabaseRecoveryDataInput(input io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(input, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errors.New("database recovery data input is unreadable or oversized")
	}
	return data, nil
}
