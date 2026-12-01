package inventory

import (
	"context"
	"database/sql"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
)

const LargeExportMaxRows = 200_000
const largeExportPageSize = 1_000

type inventoryExportAccess struct {
	viewer     inventoryViewer
	visibility string
}

// BuildAssetExport 在单个快照内逐页写入暂存目标，并在完成后重新校验可见性。
// 获得项目权限和数据库租户名额后才调用 admit。stage 为空时只检查权限。
// 调用者只能在成功返回后发布暂存内容。
func (s Store) BuildAssetExport(ctx context.Context, token string, q Query, admit func() error, stage func([]Asset) error) (int, error) {
	if q.Cursor != "" {
		return 0, ErrInvalidQuery
	}
	start, err := queryPosition(q)
	if err != nil {
		return 0, err
	}
	q.Limit = largeExportPageSize
	var initial inventoryExportAccess
	count := 0
	opts := &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}
	err = dbutil.WithTransaction(ctx, s.db, opts, func(tx *sql.Tx) error {
		if stage == nil {
			_, err := readInventoryViewer(ctx, tx, token, q)
			return err
		}
		var err error
		initial, err = readInventoryExportAccess(ctx, tx, token, q)
		if err != nil {
			return err
		}
		if err := admitSnapshotExport(ctx, tx, q.Tenant); err != nil {
			return err
		}
		if admit != nil {
			if err := admit(); err != nil {
				return err
			}
		}
		page := Assets{Items: make([]Asset, 0, q.Limit)}
		for {
			if err := listAssets(ctx, tx, q, start, &page); err != nil {
				return err
			}
			count += len(page.Items)
			if count > LargeExportMaxRows || (count == LargeExportMaxRows && page.Next != "") {
				return ErrExportTooLarge
			}
			if err := stage(page.Items); err != nil || page.Next == "" {
				return err
			}
			last := page.Items[len(page.Items)-1]
			start = position{start.Filter, last.Account, last.Region, last.Kind, last.ID}
			page.Items, page.Next = page.Items[:0], ""
		}
	})
	if err != nil || stage == nil {
		return 0, err
	}
	err = dbutil.WithTransaction(ctx, s.db, opts, func(tx *sql.Tx) error {
		current, err := readInventoryExportAccess(ctx, tx, token, q)
		if err == nil && initial != current {
			return identity.ErrForbidden
		}
		return err
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}

func readInventoryExportAccess(ctx context.Context, tx *sql.Tx, token string, q Query) (inventoryExportAccess, error) {
	viewer, err := readInventoryViewer(ctx, tx, token, q)
	if err != nil {
		return inventoryExportAccess{}, err
	}
	visibility, err := readInventoryVisibilityRevision(ctx, tx, q.Tenant, q.Account)
	return inventoryExportAccess{viewer: viewer, visibility: visibility}, err
}
