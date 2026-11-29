package cmdb

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"

	dbutil "github.com/birdordev/plumego/store/db"
)

const consumerRebasePrefix = "cmdb-consumer-rebase-v1:"

var (
	ErrConsumerRebaseUnneeded = errors.New("the consumer checkpoint belongs to this mirror; use the normal recovery path")
	ErrConsumerRebaseBaseline = errors.New("the recovery file must match the current mirror and have a newer capture time than the consumer checkpoint")
	ErrConsumerRebaseApproval = errors.New("the consumer rebase differs from the approved fingerprint")
)

type ConsumerRebase struct {
	Previous    ConsumerCheckpoint  `json:"previous"`
	Baseline    VerifiedExport      `json:"baseline"`
	Removals    int64               `json:"removals"`
	Fingerprint string              `json:"fingerprint"`
	Applied     *ConsumerCheckpoint `json:"applied,omitempty"`
}

func ValidConsumerRebaseFingerprint(value string) bool {
	digest, found := strings.CutPrefix(value, consumerRebasePrefix)
	return found && validDigest(digest)
}

func (s ConsumerStore) Rebase(ctx context.Context, mirror Store, key MirrorKey, input io.Reader, approval string) (ConsumerRebase, error) {
	if approval != "" && !ValidConsumerRebaseFingerprint(approval) {
		return ConsumerRebase{}, ErrConsumerRebaseApproval
	}
	scope := []any{key.Source, key.Scope.Tenant, key.Scope.Project}
	var plan ConsumerRebase
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		manifest, summary, err := stageSnapshot(ctx, tx, key.Scope, input, key.validBaseline)
		if err != nil {
			return err
		}
		current, err := scanConsumerCheckpoint(tx.QueryRowContext(ctx, consumerCheckpointSQL+` FOR UPDATE`, scope...), key)
		if err != nil {
			return err
		}
		if current.Generation == 0 {
			return ErrConsumerNeedsBaseline
		}
		next := baselineCheckpoint(key, manifest, summary)
		if err := verifyRecoveryBaseline(ctx, mirror, key, scope, current, next, summary); err != nil {
			return err
		}
		plan = ConsumerRebase{Previous: current, Baseline: VerifiedExport{Manifest: manifest, Summary: summary}}
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM cmp_cmdb_consumer_assets AS mirrored WHERE `+missingStagedAsset,
			scope...).Scan(&plan.Removals); err != nil {
			return err
		}
		evidence, err := json.Marshal(plan)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(append([]byte(consumerRebasePrefix), evidence...))
		plan.Fingerprint = consumerRebasePrefix + hex.EncodeToString(digest[:])
		if approval == "" {
			return nil
		}
		if approval != plan.Fingerprint {
			return ErrConsumerRebaseApproval
		}
		if _, err := replaceConsumerBaseline(ctx, tx, scope); err != nil {
			return err
		}
		if err := advanceConsumer(ctx, tx, &next, scope); err != nil {
			return err
		}
		plan.Applied = &next
		evidence, err = json.Marshal(plan)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO cmp_cmdb_consumer_rebases
			(source_url,tenant_id,project_id,fingerprint,evidence,applied_at) VALUES ($1,$2,$3,$4,$5,$6)`,
			append(scope, plan.Fingerprint, string(evidence), next.AppliedAt)...)
		return err
	})
	if err != nil {
		return ConsumerRebase{}, err
	}
	return plan, nil
}

func verifyRecoveryBaseline(ctx context.Context, mirror Store, key MirrorKey, scope []any, current, next ConsumerCheckpoint, summary Summary) error {
	return dbutil.WithTransaction(ctx, mirror.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		matches, err := checkpointOnMirror(ctx, tx, key.Scope, scope, current)
		if err != nil {
			return err
		}
		if matches {
			return ErrConsumerRebaseUnneeded
		}
		receipt, err := currentMirrorReceipt(ctx, tx, key.Scope, scope)
		if err != nil {
			return err
		}
		if !next.matchesReceipt(receipt) || !next.CapturedAt.After(current.CapturedAt) {
			return ErrConsumerRebaseBaseline
		}
		writer := NewSnapshotWriter(io.Discard, key.Scope)
		if err := writeMirrorBaseline(ctx, tx, key, scope, receipt, writer); err != nil {
			return err
		}
		if writer.summary() != summary {
			return ErrConsumerRebaseBaseline
		}
		return nil
	})
}
