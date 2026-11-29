package cmdb

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"io"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/inventory"
)

type VerifiedExport struct {
	Manifest Manifest `json:"manifest"`
	Summary  Summary  `json:"summary"`
}

func (s Store) Export(ctx context.Context, key MirrorKey, out io.Writer) error {
	buffer := bufio.NewWriterSize(out, 64<<10)
	writer := NewSnapshotWriter(buffer, key.Scope)
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		args := []any{key.Source, key.Scope.Tenant, key.Scope.Project}
		receipt, err := currentMirrorReceipt(ctx, tx, key.Scope, args)
		if err != nil {
			return err
		}
		return writeMirrorBaseline(ctx, tx, key, args, receipt, writer)
	})
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := writer.Finish(); err != nil {
		return err
	}
	return buffer.Flush()
}

func currentMirrorReceipt(ctx context.Context, tx *sql.Tx, project Project, scope []any) (Receipt, error) {
	receipt, err := scanReceipt(tx.QueryRowContext(ctx, `SELECT `+receiptColumns+`
		FROM cmp_cmdb_reconciliations WHERE (source_url,tenant_id,project_id)=($1,$2,$3)
		AND generation=(SELECT published_generation FROM cmp_cmdb_mirrors
			WHERE (source_url,tenant_id,project_id)=($1,$2,$3))`, scope...), project)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNoReceipt
	}
	return receipt, err
}

func writeMirrorBaseline(ctx context.Context, tx *sql.Tx, key MirrorKey, scope []any, receipt Receipt, writer *SnapshotWriter) error {
	manifest := Manifest{Project: key.Scope, SchemaVersion: SchemaVersion, CapturedAt: receipt.CapturedAt.UTC(),
		Mirror: &MirrorBaseline{Source: key.Source, Generation: receipt.Generation, SourceSnapshotSHA256: receipt.SHA256}}
	if err := writer.start(manifest); err != nil {
		return err
	}
	if err := exportMirrorAssets(ctx, tx, scope, writer); err != nil {
		return err
	}
	if writer.count != receipt.Count {
		return ErrInvalidSnapshot
	}
	return nil
}

func exportMirrorAssets(ctx context.Context, tx *sql.Tx, scope []any, writer *SnapshotWriter) (retErr error) {
	rows, err := tx.QueryContext(ctx, `SELECT account_id,region,kind,asset_id,asset
		FROM cmp_cmdb_assets WHERE (source_url,tenant_id,project_id)=($1,$2,$3)
		ORDER BY account_id,region,kind,asset_id`, scope...)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	for rows.Next() {
		var key AssetKey
		var raw []byte
		if err := rows.Scan(&key.Account, &key.Region, &key.Kind, &key.ID, &raw); err != nil {
			return err
		}
		var asset inventory.CMDBAsset
		if err := json.Unmarshal(raw, &asset); err != nil || key != coordinate(asset) || !validAsset(asset) {
			return ErrInvalidSnapshot
		}
		if err := writer.Asset(asset); err != nil {
			return err
		}
	}
	return rows.Err()
}

func VerifyExport(ctx context.Context, key MirrorKey, input io.Reader) (VerifiedExport, error) {
	coordinates := make(map[[sha256.Size]byte]struct{})
	manifest, summary, err := readSnapshotEnvelope(input, key.Scope, key.validBaseline, func(asset inventory.CMDBAsset, _ int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Validated coordinate fields contain no NUL, so they can be used as field separators.
		digest := sha256.Sum256([]byte(asset.Account + "\x00" + asset.Region + "\x00" + string(asset.Kind) + "\x00" + asset.ID))
		if _, duplicate := coordinates[digest]; duplicate {
			return ErrInvalidSnapshot
		}
		coordinates[digest] = struct{}{}
		return nil
	})
	if err != nil {
		return VerifiedExport{}, err
	}
	if err := ctx.Err(); err != nil {
		return VerifiedExport{}, err
	}
	return VerifiedExport{Manifest: manifest, Summary: summary}, nil
}

func (key MirrorKey) validBaseline(m Manifest) bool {
	return m.Mirror != nil && m.Mirror.Source == key.Source && m.Mirror.Generation > 0 &&
		validDigest(m.Mirror.SourceSnapshotSHA256)
}

func coordinate(asset inventory.CMDBAsset) AssetKey {
	return AssetKey{Account: asset.Account, Region: asset.Region, Kind: string(asset.Kind), ID: asset.ID}
}
