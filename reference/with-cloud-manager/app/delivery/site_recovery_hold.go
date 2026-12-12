package delivery

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"time"
)

const recoveryPointHoldPrefix = ".hold-"

var ErrRecoveryPointHeld = errors.New("site recovery point is protected until its approved deadline")

type recoveryPointHold struct {
	RecoverySHA256 string    `json:"recovery_sha256"`
	ProtectUntil   time.Time `json:"protect_until"`
}

func readRecoveryPointHold(root *os.Root, id, fingerprint string) (time.Time, error) {
	raw, err := readSiteDestination(root, recoveryPointHoldPrefix+id+".json")
	if errors.Is(err, os.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	var hold recoveryPointHold
	if err := decodeSiteJSON(raw, &hold); err != nil {
		return time.Time{}, errors.Join(errSiteRecoveryPoint, err)
	}
	if hold.RecoverySHA256 != fingerprint || !validRecoveryProtectionDeadline(hold.ProtectUntil) {
		return time.Time{}, errSiteRecoveryPoint
	}
	hold.ProtectUntil = hold.ProtectUntil.UTC()
	canonical, err := json.Marshal(hold)
	if err != nil {
		return time.Time{}, err
	}
	if string(raw) != string(canonical) {
		return time.Time{}, errSiteRecoveryPoint
	}
	return hold.ProtectUntil, nil
}

func validRecoveryProtectionDeadline(value time.Time) bool {
	_, offset := value.Zone()
	return value.Year() >= 1970 && value.Year() <= 9999 && value.Nanosecond() == 0 && offset == 0
}

func (r *snapshotRepository) recoveryProtection(id, fingerprint string) (_ time.Time, retErr error) {
	root, err := r.recoveryPointRoot(false)
	if err != nil {
		return time.Time{}, err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	return readRecoveryPointHold(root, id, fingerprint)
}

func (r *snapshotRepository) holdRecoveryPoint(ctx context.Context, id, fingerprint string, until time.Time) (retErr error) {
	if !namePattern.MatchString(id) || !hexDigestPattern.MatchString(fingerprint) || !validRecoveryProtectionDeadline(until) ||
		!until.After(time.Now()) {
		return errSiteRecoveryPoint
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := r.recoveryPointRoot(false)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	current, err := readRecoveryPointHold(root, id, fingerprint)
	if err != nil {
		return err
	}
	if !until.After(current) {
		return syncWorkspaceFolder(root)
	}
	point, err := readRecoveryPoint(root, id+".json", id)
	if err != nil || point.SHA256 != fingerprint {
		return errors.Join(errSiteRecoveryPoint, err)
	}
	raw, err := json.Marshal(recoveryPointHold{RecoverySHA256: fingerprint, ProtectUntil: until.UTC()})
	if err != nil {
		return err
	}
	staged := ".hold-stage-" + rand.Text()
	if err := publishSiteContent(root, staged, raw); err != nil {
		return errors.Join(err, removeRecoveryHoldStage(root, staged))
	}
	if err := ctx.Err(); err != nil {
		return errors.Join(err, removeRecoveryHoldStage(root, staged))
	}
	if err := root.Rename(staged, recoveryPointHoldPrefix+id+".json"); err != nil {
		return errors.Join(err, removeRecoveryHoldStage(root, staged))
	}
	return syncWorkspaceFolder(root)
}

func removeRecoveryHoldStage(root *os.Root, staged string) error {
	err := root.Remove(staged)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
