package models

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	DatabaseRecoveryDataVersion = 1
	DatabaseRecoveryDataMaxRows = 1024
	DatabaseRecoveryDataMaxSize = 168 << 10
	databaseRecoveryPostCutKey  = "post-cut"
)

var databaseRecoveryDataRowKey = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

type DatabaseRecoveryDataBaseline struct {
	RunID      string    `json:"run_id"`
	SHA256     string    `json:"sha256"`
	Rows       int       `json:"rows"`
	CapturedAt time.Time `json:"captured_at"`
}

func (b DatabaseRecoveryDataBaseline) Valid() bool {
	return validRecoveryDataHex(b.RunID, 16) && validRecoveryDataHex(b.SHA256, sha256.Size) &&
		b.Rows > 0 && b.Rows <= DatabaseRecoveryDataMaxRows && !b.CapturedAt.IsZero()
}

type DatabaseRecoveryDataPlan struct {
	Baseline      DatabaseRecoveryDataBaseline `json:"baseline"`
	RecoveryPoint time.Time                    `json:"recovery_point"`
	PostCutSHA256 string                       `json:"post_cut_sha256"`
}

func (p DatabaseRecoveryDataPlan) Valid() bool {
	return p.Baseline.Valid() && !p.RecoveryPoint.IsZero() && !p.RecoveryPoint.Before(p.Baseline.CapturedAt) &&
		validRecoveryDataHex(p.PostCutSHA256, sha256.Size)
}

func (p DatabaseRecoveryDataPlan) Matches(other DatabaseRecoveryDataPlan) bool {
	return p.Baseline.RunID == other.Baseline.RunID && p.Baseline.SHA256 == other.Baseline.SHA256 && p.Baseline.Rows == other.Baseline.Rows &&
		p.Baseline.CapturedAt.Equal(other.Baseline.CapturedAt) && p.RecoveryPoint.Equal(other.RecoveryPoint) && p.PostCutSHA256 == other.PostCutSHA256
}

type DatabaseRecoveryDataEvidence struct {
	Version            int                      `json:"version"`
	OperationID        string                   `json:"operation_id"`
	TargetID           string                   `json:"target_id"`
	ControlPlaneSHA256 string                   `json:"control_plane_sha256"`
	Plan               DatabaseRecoveryDataPlan `json:"plan"`
	PostCutCommittedAt time.Time                `json:"post_cut_committed_at"`
	SourceCapturedAt   time.Time                `json:"source_captured_at"`
	TargetCapturedAt   time.Time                `json:"target_captured_at"`
	CheckedAt          time.Time                `json:"checked_at"`
}

func (e DatabaseRecoveryDataEvidence) ValidTimeline(dispatch, complete time.Time) bool {
	return e.Plan.Valid() && e.PostCutCommittedAt.After(e.Plan.RecoveryPoint) && e.PostCutCommittedAt.Before(dispatch) &&
		!e.SourceCapturedAt.Before(e.PostCutCommittedAt) && !complete.IsZero() && !e.TargetCapturedAt.Before(complete) &&
		!e.CheckedAt.Before(e.SourceCapturedAt) && !e.CheckedAt.Before(e.TargetCapturedAt)
}

func CaptureDatabaseRecoveryDataBaseline(rows io.Reader, runID string, capturedAt time.Time) (DatabaseRecoveryDataBaseline, error) {
	sample, err := readDatabaseRecoverySample(rows, runID)
	if err != nil {
		return DatabaseRecoveryDataBaseline{}, err
	}
	baseline := sample.baseline(capturedAt.UTC())
	if sample.postCut != "" || !baseline.Valid() {
		return DatabaseRecoveryDataBaseline{}, errors.New("database recovery baseline must contain only pre-cut rows")
	}
	return baseline, nil
}

func VerifyDatabaseRecoveryDataSamples(source, target io.Reader, plan DatabaseRecoveryDataPlan) error {
	if !plan.Valid() {
		return errors.New("invalid database recovery data plan")
	}
	for _, capture := range []struct {
		rows    io.Reader
		postCut string
	}{
		{source, plan.PostCutSHA256},
		{target, ""},
	} {
		sample, err := readDatabaseRecoverySample(capture.rows, plan.Baseline.RunID)
		if err != nil {
			return err
		}
		if sample.baseline(plan.Baseline.CapturedAt) != plan.Baseline {
			return errors.New("database recovery data differs from the approved baseline")
		}
		if sample.postCut != capture.postCut {
			return errors.New("database recovery post-cut marker is inconsistent with the capture scope")
		}
	}
	return nil
}

type databaseRecoverySample struct {
	runID   string
	postCut string
	rows    []string
}

func readDatabaseRecoverySample(input io.Reader, runID string) (databaseRecoverySample, error) {
	sample := databaseRecoverySample{runID: runID}
	if !validRecoveryDataHex(runID, 16) {
		return sample, errors.New("invalid database recovery data run ID")
	}
	limit := &io.LimitedReader{R: input, N: DatabaseRecoveryDataMaxSize + 1}
	scanner := bufio.NewScanner(limit)
	scanner.Buffer(make([]byte, 256), 256)
	keys := make(map[string]bool)
	for scanner.Scan() {
		line := scanner.Text()
		id, fields, _ := strings.Cut(line, "|")
		key, hash, _ := strings.Cut(fields, "|")
		if id != runID || !databaseRecoveryDataRowKey.MatchString(key) || !validRecoveryDataHex(hash, sha256.Size) || keys[key] {
			return sample, errors.New("invalid or duplicate database recovery data row")
		}
		keys[key] = true
		if key == databaseRecoveryPostCutKey {
			sample.postCut = hash
			continue
		}
		if len(sample.rows) == DatabaseRecoveryDataMaxRows {
			return sample, errors.New("database recovery data sample exceeds the row limit")
		}
		sample.rows = append(sample.rows, line)
	}
	if scanner.Err() != nil || limit.N == 0 || len(sample.rows) == 0 {
		return sample, errors.New("database recovery data sample is empty, unreadable, or oversized")
	}
	return sample, nil
}

func (s databaseRecoverySample) baseline(at time.Time) DatabaseRecoveryDataBaseline {
	slices.Sort(s.rows)
	digest := sha256.Sum256([]byte("cloud-manager/database-recovery-data/v1\n" + strings.Join(s.rows, "\n") + "\n"))
	return DatabaseRecoveryDataBaseline{RunID: s.runID, SHA256: hex.EncodeToString(digest[:]), Rows: len(s.rows), CapturedAt: at}
}

func validRecoveryDataHex(value string, size int) bool {
	if len(value) != 2*size || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
