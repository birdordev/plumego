package inventory

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/migrations"
)

type FreshnessRepeatSummary struct {
	Since          time.Time `json:"since"`
	CompletedTwice int64     `json:"completed_twice"`
	CompletedOnce  int64     `json:"completed_once"`
	Pending        int64     `json:"pending"`
}

func readFreshnessRepeat(ctx context.Context, tx *sql.Tx, args []any, since time.Time) (*FreshnessRepeatSummary, error) {
	summary := FreshnessRepeatSummary{Since: since}
	err := tx.QueryRowContext(ctx, migrations.Freshness()+`, completions AS (
		SELECT CASE WHEN f.completed_at=i.tracked_completed_at AND
			f.completed_at BETWEEN $6 AND transaction_timestamp()
			THEN CASE WHEN i.previous_tracked_completed_at >= $6 THEN 2 ELSE 1 END
			ELSE 0 END AS observed
		FROM freshness AS f LEFT JOIN cmp_inventory_scopes AS i USING (scope_id)
	)
	SELECT count(*) FILTER (WHERE observed=2), count(*) FILTER (WHERE observed=1), count(*) FILTER (WHERE observed=0)
	FROM completions`, append(args, since)...).Scan(&summary.CompletedTwice, &summary.CompletedOnce, &summary.Pending)
	if err != nil {
		return nil, err
	}
	return &summary, nil
}
