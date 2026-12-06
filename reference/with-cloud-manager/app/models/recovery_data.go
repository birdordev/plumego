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

type RecoveryDataDomain string

const (
	DatabaseRecoveryData RecoveryDataDomain = "database"
	CacheRecoveryData    RecoveryDataDomain = "cache"

	RecoveryDataVersion = 1
	RecoveryDataMaxRows = 1024
	RecoveryDataMaxSize = 208 << 10
	maxRecoveryMarkers  = 256
	recoveryPostCutKey  = "post-cut"
)

var recoveryDataRowKey = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

type RecoveryDataBaseline struct {
	RunID      string    `json:"run_id"`
	SHA256     string    `json:"sha256"`
	Rows       int       `json:"rows"`
	CapturedAt time.Time `json:"captured_at"`
}

func (b RecoveryDataBaseline) Valid() bool {
	return validRecoveryDataHex(b.RunID, 16) && validRecoveryDataHex(b.SHA256, sha256.Size) &&
		b.Rows > 0 && b.Rows <= RecoveryDataMaxRows && !b.CapturedAt.IsZero()
}

type RecoveryDataPlan struct {
	Baseline      RecoveryDataBaseline `json:"baseline"`
	RecoveryPoint time.Time            `json:"recovery_point"`
	PostCutSHA256 string               `json:"post_cut_sha256"`
}

func (p RecoveryDataPlan) Valid() bool {
	return p.Baseline.Valid() && !p.RecoveryPoint.IsZero() && !p.RecoveryPoint.Before(p.Baseline.CapturedAt) &&
		validRecoveryDataHex(p.PostCutSHA256, sha256.Size)
}

func (p RecoveryDataPlan) Matches(other RecoveryDataPlan) bool {
	return p.Baseline.RunID == other.Baseline.RunID && p.Baseline.SHA256 == other.Baseline.SHA256 && p.Baseline.Rows == other.Baseline.Rows &&
		p.Baseline.CapturedAt.Equal(other.Baseline.CapturedAt) && p.RecoveryPoint.Equal(other.RecoveryPoint) && p.PostCutSHA256 == other.PostCutSHA256
}

type RecoveryDataEvidence struct {
	Version            int              `json:"version"`
	OperationID        string           `json:"operation_id"`
	TargetID           string           `json:"target_id"`
	ControlPlaneSHA256 string           `json:"control_plane_sha256"`
	Plan               RecoveryDataPlan `json:"plan"`
	PostCutCommittedAt time.Time        `json:"post_cut_committed_at"`
	SourceCapturedAt   time.Time        `json:"source_captured_at"`
	TargetCapturedAt   time.Time        `json:"target_captured_at"`
	CheckedAt          time.Time        `json:"checked_at"`
}

func (e RecoveryDataEvidence) ValidTimeline(dispatch, complete time.Time) bool {
	return e.Plan.Valid() && e.PostCutCommittedAt.After(e.Plan.RecoveryPoint) && e.PostCutCommittedAt.Before(dispatch) &&
		!e.SourceCapturedAt.Before(e.PostCutCommittedAt) && !complete.IsZero() && !e.TargetCapturedAt.Before(complete) &&
		!e.CheckedAt.Before(e.SourceCapturedAt) && !e.CheckedAt.Before(e.TargetCapturedAt)
}

func (d RecoveryDataDomain) CaptureBaseline(rows io.Reader, runID string, capturedAt time.Time) (RecoveryDataBaseline, error) {
	sample, err := d.readSample(rows, runID)
	if err != nil {
		return RecoveryDataBaseline{}, err
	}
	baseline := sample.baseline(d, capturedAt.UTC())
	if !sample.allMarkersMissing() || !baseline.Valid() {
		return RecoveryDataBaseline{}, errors.New("recovery baseline must contain pre-cut rows and no present post-cut marker")
	}
	return baseline, nil
}

func (d RecoveryDataDomain) VerifySamples(source, target io.Reader, plan RecoveryDataPlan) error {
	if !plan.Valid() {
		return errors.New("invalid recovery data plan")
	}
	sourceSample, err := d.readSample(source, plan.Baseline.RunID)
	if err != nil {
		return err
	}
	targetSample, err := d.readSample(target, plan.Baseline.RunID)
	if err != nil {
		return err
	}
	if sourceSample.baseline(d, plan.Baseline.CapturedAt) != plan.Baseline || targetSample.baseline(d, plan.Baseline.CapturedAt) != plan.Baseline {
		return errors.New("recovery data differs from the approved baseline")
	}
	if d == DatabaseRecoveryData {
		if sourceSample.markers[recoveryPostCutKey] != plan.PostCutSHA256 || len(targetSample.markers) != 0 {
			return errors.New("recovery post-cut marker is inconsistent with the capture scope")
		}
		return nil
	}
	if sourceSample.cacheMarkerDigest() != plan.PostCutSHA256 || !targetSample.allMarkersMissing() ||
		len(sourceSample.markers) != len(targetSample.markers) {
		return errors.New("cache recovery post-cut markers are inconsistent with the capture scope")
	}
	for key := range sourceSample.markers {
		if _, seen := targetSample.markers[key]; !seen {
			return errors.New("cache recovery target did not observe every approved post-cut marker")
		}
	}
	return nil
}

type recoveryDataSample struct {
	runID   string
	markers map[string]string
	rows    []string
}

func (d RecoveryDataDomain) readSample(input io.Reader, runID string) (recoveryDataSample, error) {
	sample := recoveryDataSample{runID: runID, markers: make(map[string]string)}
	if (d != DatabaseRecoveryData && d != CacheRecoveryData) || !validRecoveryDataHex(runID, 16) {
		return sample, errors.New("invalid recovery data domain or run ID")
	}
	limit := &io.LimitedReader{R: input, N: RecoveryDataMaxSize + 1}
	scanner := bufio.NewScanner(limit)
	scanner.Buffer(make([]byte, 256), 256)
	keys := make(map[string]bool)
	for scanner.Scan() {
		line := scanner.Text()
		id, fields, _ := strings.Cut(line, "|")
		key, hash, _ := strings.Cut(fields, "|")
		marker := d.isMarker(key)
		missing := d == CacheRecoveryData && marker && hash == "missing"
		if id != runID || !recoveryDataRowKey.MatchString(key) || (!missing && !validRecoveryDataHex(hash, sha256.Size)) || keys[key] {
			return sample, errors.New("invalid or duplicate recovery data row")
		}
		keys[key] = true
		if marker {
			if len(sample.markers) == maxRecoveryMarkers {
				return sample, errors.New("recovery data exceeds the marker limit")
			}
			if missing {
				hash = ""
			}
			sample.markers[key] = hash
			continue
		}
		if len(sample.rows) == RecoveryDataMaxRows {
			return sample, errors.New("recovery data sample exceeds the row limit")
		}
		sample.rows = append(sample.rows, line)
	}
	if scanner.Err() != nil || limit.N == 0 || len(keys) == 0 {
		return sample, errors.New("recovery data sample is empty, unreadable, or oversized")
	}
	return sample, nil
}

func (d RecoveryDataDomain) isMarker(key string) bool {
	return key == recoveryPostCutKey || (d == CacheRecoveryData && strings.HasPrefix(key, recoveryPostCutKey+"-") && len(key) > len(recoveryPostCutKey)+1)
}

func (s recoveryDataSample) baseline(domain RecoveryDataDomain, at time.Time) RecoveryDataBaseline {
	return RecoveryDataBaseline{RunID: s.runID, SHA256: recoverySampleDigest(string(domain)+"-recovery-data", s.rows), Rows: len(s.rows), CapturedAt: at}
}

func (s recoveryDataSample) allMarkersMissing() bool {
	for _, hash := range s.markers {
		if hash != "" {
			return false
		}
	}
	return true
}

func recoverySampleDigest(kind string, rows []string) string {
	slices.Sort(rows)
	digest := sha256.Sum256([]byte("cloud-manager/" + kind + "/v1\n" + strings.Join(rows, "\n") + "\n"))
	return hex.EncodeToString(digest[:])
}

func validRecoveryDataHex(value string, size int) bool {
	if len(value) != 2*size || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
