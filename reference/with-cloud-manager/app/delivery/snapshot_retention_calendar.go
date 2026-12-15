package delivery

import "time"

type snapshotRetentionCalendar struct {
	weekStart, weekCutoff   time.Time
	monthStart, monthCutoff time.Time
	kept                    map[retentionCalendarBucket]bool
}

type retentionCalendarBucket struct {
	scope  restorePointScope
	start  time.Time
	weekly bool
}

func validRetentionCalendar(weekly, monthly int) bool {
	return weekly >= 0 && weekly <= 520 && monthly >= 0 && monthly <= 120
}

func newSnapshotRetentionCalendar(now time.Time, weekly, monthly int) snapshotRetentionCalendar {
	if weekly == 0 && monthly == 0 {
		return snapshotRetentionCalendar{}
	}
	now = now.UTC().Truncate(24 * time.Hour)
	week := retentionWeekStart(now)
	month := retentionMonthStart(now)
	return snapshotRetentionCalendar{
		weekStart: week, weekCutoff: week.AddDate(0, 0, -7*weekly),
		monthStart: month, monthCutoff: month.AddDate(0, -monthly, 0),
		kept: make(map[retentionCalendarBucket]bool),
	}
}

// 按从新到旧的顺序接收通过完整性校验的快照，同时为重叠日期登记周和月。
func (c snapshotRetentionCalendar) keep(meta SnapshotManifest) bool {
	if c.kept == nil {
		return false
	}
	date := meta.CreatedAt.UTC().Truncate(24 * time.Hour)
	scope := meta.retentionScope()
	weekly := c.mark(retentionCalendarBucket{scope: scope, start: retentionWeekStart(date), weekly: true}, c.weekCutoff, c.weekStart)
	monthly := c.mark(retentionCalendarBucket{scope: scope, start: retentionMonthStart(date)}, c.monthCutoff, c.monthStart)
	return weekly || monthly
}

func (c snapshotRetentionCalendar) mark(bucket retentionCalendarBucket, cutoff, current time.Time) bool {
	if bucket.start.Before(cutoff) || !bucket.start.Before(current) || c.kept[bucket] {
		return false
	}
	c.kept[bucket] = true
	return true
}

func retentionWeekStart(date time.Time) time.Time {
	daysSinceMonday := (int(date.Weekday()) + 6) % 7
	return date.AddDate(0, 0, -daysSinceMonday)
}

func retentionMonthStart(date time.Time) time.Time {
	return time.Date(date.Year(), date.Month(), 1, 0, 0, 0, 0, time.UTC)
}
