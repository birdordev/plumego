package commands

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"strconv"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/pgstandby"
)

const RecoveryReviewerKeyFile = "CLOUD_MANAGER_RECOVERY_REVIEWER_KEY_FILE"

const operationRecoveryUsage = "usage: cloud-manager operation-recovery status | freeze EVIDENCE_REF | preview --signature FILE [--after ID] [--limit COUNT] < proof.json | thaw GENERATION FREEZE_REF EVIDENCE_REF --signature FILE < proof.json"

var errRecoveryProof = errors.New("invalid operation recovery proof or signature")

func ValidOperationRecoveryCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "status":
		return len(args) == 1
	case "freeze":
		return len(args) == 2
	case "preview":
		return len(args) >= 3 && len(args) <= 7
	case "thaw":
		return len(args) == 6 && args[4] == "--signature" && args[5] != ""
	default:
		return false
	}
}

func RunOperationRecovery(ctx context.Context, store operations.Store, args []string, reviewerKeyPath string, input io.Reader, output io.Writer) error {
	if !ValidOperationRecoveryCommand(args) {
		return errors.New(operationRecoveryUsage)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var state operations.RecoveryFence
	var err error
	switch args[0] {
	case "status":
		state, err = store.RecoveryFenceStatus(ctx)
	case "freeze":
		state, err = store.FreezeRecoveryDispatch(ctx, args[1])
	case "preview":
		return runOperationRecoveryPreview(ctx, store, args[1:], reviewerKeyPath, input, output)
	case "thaw":
		generation, parseErr := strconv.ParseInt(args[1], 10, 64)
		if parseErr != nil || generation <= 0 {
			return errors.New(operationRecoveryUsage)
		}
		proof, digest, readErr := readOperationRecoveryProof(reviewerKeyPath, args[5], input)
		if readErr != nil {
			return readErr
		}
		if proof.Generation != generation || proof.FreezeEvidence != args[2] || proof.Evidence != args[3] {
			return errRecoveryProof
		}
		state, err = store.ThawRecoveryDispatch(ctx, proof, digest)
	}
	if err == nil {
		return json.NewEncoder(output).Encode(state)
	}
	return operationRecoveryError(err)
}

func operationRecoveryError(err error) error {
	switch {
	case errors.Is(err, pgstandby.ErrPrimaryRequired):
		return pgstandby.ErrPrimaryRequired
	case errors.Is(err, operations.ErrInvalid):
		return errRecoveryProof
	case errors.Is(err, operations.ErrConflict):
		return errors.New("operation recovery generation, state or evidence reference conflicts")
	case errors.Is(err, operations.ErrRecoveryUnresolved):
		return operations.ErrRecoveryUnresolved
	case errors.Is(err, operations.ErrRecoveryAdmissionMissing):
		return operations.ErrRecoveryAdmissionMissing
	case errors.Is(err, operations.ErrRecoveryAdmissionMismatch):
		return operations.ErrRecoveryAdmissionMismatch
	case errors.Is(err, operations.ErrRecoveryAdmissionUncovered):
		return operations.ErrRecoveryAdmissionUncovered
	default:
		return errors.New("operation recovery fence storage unavailable")
	}
}

func runOperationRecoveryPreview(ctx context.Context, store operations.Store, args []string, reviewerKeyPath string, input io.Reader, output io.Writer) error {
	flags := flag.NewFlagSet("operation-recovery preview", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	signaturePath := flags.String("signature", "", "")
	after := flags.String("after", "", "")
	limit := flags.Int("limit", 100, "")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *signaturePath == "" || *limit < 1 || *limit > operations.MaxRecoveryPreviewPageSize {
		return errors.New(operationRecoveryUsage)
	}
	proof, digest, err := readOperationRecoveryProof(reviewerKeyPath, *signaturePath, input)
	if err != nil {
		return err
	}
	report, err := store.PreviewRecoveryDispatch(ctx, proof, digest, *after, *limit)
	if err != nil {
		return operationRecoveryError(err)
	}
	return json.NewEncoder(output).Encode(report)
}

func readOperationRecoveryProof(reviewerKeyPath, signaturePath string, input io.Reader) (operations.RecoveryProof, [sha256.Size]byte, error) {
	var proof operations.RecoveryProof
	var digest [sha256.Size]byte
	encodedKey, err := readReleaseFile(reviewerKeyPath, 128)
	if err != nil {
		return proof, digest, errRecoveryProof
	}
	encodedKey = bytes.TrimSpace(encodedKey)
	key, err := hex.DecodeString(string(encodedKey))
	if err != nil || len(key) != ed25519.PublicKeySize {
		return proof, digest, errRecoveryProof
	}
	signature, err := readReleaseFile(signaturePath, ed25519.SignatureSize)
	if err != nil || input == nil {
		return proof, digest, errRecoveryProof
	}
	raw, err := io.ReadAll(io.LimitReader(input, maxReleaseArtifact+1))
	if err != nil || len(raw) == 0 || len(raw) > maxReleaseArtifact || !ed25519.Verify(ed25519.PublicKey(key), raw, signature) ||
		!models.DecodeUniqueJSONObject(raw, &proof, true) {
		return proof, digest, errRecoveryProof
	}
	return proof, sha256.Sum256(raw), nil
}
