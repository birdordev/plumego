package inventory

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/migrations"
)

const FreshnessRepeatWindowBasis = "scan_started_and_completed_since_activation"

type FreshnessRepeatSummary struct {
	Since          time.Time `json:"since"`
	WindowBasis    string    `json:"window_basis"`
	CompletedTwice int64     `json:"completed_twice"`
	CompletedOnce  int64     `json:"completed_once"`
	Pending        int64     `json:"pending"`
}

func readFreshnessRepeat(ctx context.Context, tx *sql.Tx, args []any, since time.Time) (*FreshnessRepeatSummary, error) {
	summary := FreshnessRepeatSummary{Since: since, WindowBasis: FreshnessRepeatWindowBasis}
	err := tx.QueryRowContext(ctx, migrations.Freshness()+`, repeat_scopes AS (
		SELECT scope_id,completed_at,GREATEST($6::timestamptz,scheduled_at) AS eligible_since
		FROM freshness
	), completions AS (
		SELECT CASE WHEN f.completed_at=i.tracked_completed_at AND
			i.tracked_started_at>=f.eligible_since AND f.completed_at<=transaction_timestamp()
			THEN CASE WHEN i.previous_tracked_started_at>=f.eligible_since
				AND i.previous_tracked_completed_at<=i.tracked_started_at THEN 2 ELSE 1 END
			ELSE 0 END AS observed
		FROM repeat_scopes AS f LEFT JOIN cmp_inventory_scopes AS i USING (scope_id)
	)
	SELECT count(*) FILTER (WHERE observed=2), count(*) FILTER (WHERE observed=1), count(*) FILTER (WHERE observed=0)
	FROM completions`, append(args, since)...).Scan(&summary.CompletedTwice, &summary.CompletedOnce, &summary.Pending)
	if err != nil {
		return nil, err
	}
	return &summary, nil
}
