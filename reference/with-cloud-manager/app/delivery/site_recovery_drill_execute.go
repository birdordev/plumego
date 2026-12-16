package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const recoveryDrillReportFile = "recovery-report.json"
const siteRecoveryTreeFormat = 2

// ErrSiteRecoveryFilesPending 表示已核验操作绑定的数据库，且文件目标尚未发布。
var ErrSiteRecoveryFilesPending = errors.New("site recovery database verified; file publication pending")

type SiteRecoveryDrillReport struct {
	Format           int       `json:"format_version"`
	OperationID      string    `json:"operation_id"`
	PlanSHA256       string    `json:"plan_sha256"`
	PointID          string    `json:"point_id"`
	PointSHA256      string    `json:"point_sha256"`
	Target           string    `json:"target"`
	TargetVersion    string    `json:"target_version"`
	DatabaseSHA256   string    `json:"database_restore_sha256"`
	FileSampleSHA256 string    `json:"file_sample_sha256"`
	TreeSHA256       string    `json:"tree_sha256,omitempty"`
	RowSampleSHA256  string    `json:"row_sample_sha256"`
	RecoveryPointAt  time.Time `json:"recovery_point_at"`
	FailureAt        time.Time `json:"failure_at"`
	ReadBackAt       time.Time `json:"read_back_at"`
	ObservedRPOMS    int64     `json:"observed_rpo_ms"`
	ObservedRTOMS    int64     `json:"observed_rto_ms"`
	MaxRPOMS         int64     `json:"max_rpo_ms"`
	MaxRTOMS         int64     `json:"max_rto_ms"`
	ObjectivesMet    bool      `json:"objectives_met"`
}

func (r SiteRecoveryDrillReport) ValidMeasurements() bool {
	if !((r.Format == 1 && r.TreeSHA256 == "") || (r.Format == siteRecoveryTreeFormat && hexDigestPattern.MatchString(r.TreeSHA256))) ||
		r.RecoveryPointAt.IsZero() || r.FailureAt.Before(r.RecoveryPointAt) ||
		!r.ReadBackAt.After(r.FailureAt) || r.MaxRPOMS < 0 || r.MaxRTOMS <= 0 {
		return false
	}
	rpo := recoveryMillis(r.FailureAt.Sub(r.RecoveryPointAt))
	rto := recoveryMillis(r.ReadBackAt.Sub(r.FailureAt))
	return r.ObservedRPOMS == rpo && r.ObservedRTOMS == rto &&
		r.ObjectivesMet == (rpo <= r.MaxRPOMS && rto <= r.MaxRTOMS)
}

func ExecuteSiteRecoveryDrill(ctx context.Context, profile, operation string, approved SiteRecoveryDrillPlan, execute bool,
	authorize func(context.Context) error) (SiteRecoveryDrillReport, bool, error) {
	return runSiteRecoveryDrill(ctx, profile, operation, approved, execute, false, authorize)
}

// PublishSiteRecoveryFiles 在已提交的 Compose 数据库恢复基础上发布文件和联合恢复报告。
func PublishSiteRecoveryFiles(ctx context.Context, profile, operation string, approved SiteRecoveryDrillPlan,
	authorize func(context.Context) error) (SiteRecoveryDrillReport, bool, error) {
	if authorize == nil {
		return SiteRecoveryDrillReport{}, false, errRecoveryDrill
	}
	return runSiteRecoveryDrill(ctx, profile, operation, approved, true, true, authorize)
}

func runSiteRecoveryDrill(ctx context.Context, profile, operation string, approved SiteRecoveryDrillPlan, execute, filesOnly bool,
	authorize func(context.Context) error) (SiteRecoveryDrillReport, bool, error) {
	if !identifier(operation) {
		return SiteRecoveryDrillReport{}, false, errRecoveryDrill
	}
	access := readRecoveryHistory
	if execute {
		access = activeRecoveryPoint
	}
	drill, err := loadSiteRecoveryDrill(ctx, profile, access)
	if err != nil {
		return SiteRecoveryDrillReport{}, false, restorePhase("plan", err)
	}
	actual, err := drill.approvedPlan(approved.Summary.CatalogGeneration != "", execute)
	if err != nil || actual != approved {
		return SiteRecoveryDrillReport{}, false, restorePhase("plan", errors.Join(errRecoveryDrill, err))
	}
	drill.approval = actual.RestoreIntent
	if execute && authorize != nil {
		gate := authorize
		protected := approved.Summary.ProtectUntil.IsZero()
		authorize = func(ctx context.Context) error {
			if approved.Summary.CatalogGeneration != "" {
				if err := checkSiteRecoveryEnrollment(profile, approved.ConsoleTarget()); err != nil {
					return restorePhase("profile", err)
				}
			}
			if err := gate(ctx); err != nil {
				return err
			}
			if !approved.Summary.ProtectionCurrent(time.Now()) {
				return restorePhase("recovery_protection", ErrRecoveryProtectionExpired)
			}
			// 原生恢复在最终发布时已持有仓库锁，首次写入时保存的保护直接沿用。
			if !protected {
				if err := drill.protectSource(ctx); err != nil {
					return restorePhase("recovery_protection", err)
				}
				protected = true
			}
			return nil
		}
	}
	if drill.profile.NativeMySQL != nil {
		if filesOnly {
			return SiteRecoveryDrillReport{}, false, errRecoveryDrill
		}
		return drill.runNative(ctx, operation, execute, authorize)
	}
	if _, err := os.Lstat(drill.profile.Destination); !errors.Is(err, os.ErrNotExist) {
		report, err := drill.review(ctx, operation)
		return report, false, err
	}
	if !execute || authorize == nil {
		return SiteRecoveryDrillReport{}, false, drill.reviewUnpublished(ctx, operation)
	}
	return drill.restore(ctx, operation, filesOnly, authorize)
}

func VerifySiteRecoveryDrill(ctx context.Context, profile, operation, fingerprint string) (SiteRecoveryDrillReport, error) {
	if !identifier(operation) || !hexDigestPattern.MatchString(fingerprint) {
		return SiteRecoveryDrillReport{}, errRecoveryDrill
	}
	drill, err := loadSiteRecoveryDrill(ctx, profile, readRecoveryHistory)
	if err != nil {
		return SiteRecoveryDrillReport{}, err
	}
	if drill.approval.SHA256 != fingerprint {
		plan, err := drill.consolePlan()
		if err != nil || plan.SHA256 != fingerprint {
			return SiteRecoveryDrillReport{}, errors.Join(errRecoveryDrill, err)
		}
		drill.approval = plan.RestoreIntent
	}
	if drill.profile.NativeMySQL != nil {
		return drill.reviewNative(ctx, operation)
	}
	if _, err := os.Lstat(drill.profile.Destination); errors.Is(err, os.ErrNotExist) {
		return SiteRecoveryDrillReport{}, drill.reviewUnpublished(ctx, operation)
	}
	return drill.review(ctx, operation)
}

func (d siteRecoveryDrill) restore(ctx context.Context, operation string, filesOnly bool,
	authorize func(context.Context) error) (_ SiteRecoveryDrillReport, _ bool, retErr error) {
	p := d.profile
	if filesOnly {
		if err := d.reviewUnpublished(ctx, operation); !errors.Is(err, ErrSiteRecoveryFilesPending) {
			return SiteRecoveryDrillReport{}, false, restorePhase("database_readback", err)
		}
	}
	stage, err := os.MkdirTemp(filepath.Dir(p.Destination), ".site-recovery-")
	if err != nil {
		return SiteRecoveryDrillReport{}, false, err
	}
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(stage)) }()
	website := filepath.Join(stage, "website")
	expectedWebsite, err := d.stageWebsite(ctx, website)
	if err != nil {
		return SiteRecoveryDrillReport{}, false, err
	}
	guard := func(call context.Context) error {
		if !d.targetCurrent(call) {
			return errRecoveryDrill
		}
		if _, err := loadDrillRecoveryPoint(call, p, activeRecoveryPoint); err != nil {
			return err
		}
		return restorePhase("authorization", authorize(call))
	}
	dispatched := false
	if !filesOnly {
		restore := restorePostgresStream
		if d.point.Database.Manifest.Engine == "mysql" {
			restore = restoreMySQL
		}
		ready, sent, err := restore(ctx, p.DatabaseProfile, d.database, d.databaseWitness(operation), true, guard)
		dispatched = sent || ready
		if err != nil {
			return SiteRecoveryDrillReport{}, dispatched, err
		}
	}
	if err := guard(ctx); err != nil {
		return SiteRecoveryDrillReport{}, dispatched, restorePhase("file_authorization", err)
	}
	if err := d.verifyWebsite(ctx, website, expectedWebsite); err != nil {
		return SiteRecoveryDrillReport{}, dispatched, restorePhase("file_readback", err)
	}
	if !d.targetCurrent(ctx) || !d.databaseRestored(ctx, operation, false) || d.databaseReadback(ctx) == "" {
		return SiteRecoveryDrillReport{}, dispatched, restorePhase("database_readback", errRecoveryDrill)
	}
	report, err := d.report(operation, time.Now().UTC())
	if err != nil {
		return SiteRecoveryDrillReport{}, dispatched, err
	}
	report.Format, report.TreeSHA256 = siteRecoveryTreeFormat, expectedWebsite
	data, err := json.Marshal(report)
	if err != nil {
		return SiteRecoveryDrillReport{}, dispatched, err
	}
	root, err := os.OpenRoot(stage)
	if err != nil {
		return SiteRecoveryDrillReport{}, dispatched, err
	}
	if err := errors.Join(publishSiteContent(root, recoveryDrillReportFile, data), root.Close()); err != nil {
		return SiteRecoveryDrillReport{}, dispatched, err
	}
	if filesOnly {
		if err := d.reviewUnpublished(ctx, operation); !errors.Is(err, ErrSiteRecoveryFilesPending) {
			return SiteRecoveryDrillReport{}, dispatched, restorePhase("database_readback", err)
		}
	}
	if err := guard(ctx); err != nil {
		return SiteRecoveryDrillReport{}, dispatched, restorePhase("file_authorization", err)
	}
	if err := publishSnapshotDirectory(stage, p.Destination); err != nil {
		return SiteRecoveryDrillReport{}, true, err
	}
	return report, true, nil
}

func (d siteRecoveryDrill) reviewUnpublished(ctx context.Context, operation string) error {
	if d.targetCurrent(ctx) && d.databaseRestored(ctx, operation, false) && d.databaseReadback(ctx) != "" && d.targetCurrent(ctx) {
		if _, err := os.Lstat(d.profile.Destination); errors.Is(err, os.ErrNotExist) {
			return ErrSiteRecoveryFilesPending
		}
	}
	return errRecoveryDrill
}

func (d siteRecoveryDrill) targetCurrent(ctx context.Context) bool {
	id, err := d.db.container(ctx)
	return err == nil && id == d.id && d.db.recoveryDatabaseOnly(ctx, id) &&
		d.db.isolatedRecoveryNetwork(ctx, id) && ctx.Err() == nil
}

func (d siteRecoveryDrill) review(ctx context.Context, operation string) (SiteRecoveryDrillReport, error) {
	p := d.profile
	var receipt SiteRecoveryDrillReport
	if !canonicalPrivateRecoveryDir(p.Destination) ||
		DecodeFile(filepath.Join(p.Destination, recoveryDrillReportFile), &receipt) != nil || !receipt.ValidMeasurements() {
		return receipt, errRecoveryDrill
	}
	confirmed, err := d.report(operation, receipt.ReadBackAt.UTC())
	if receipt.Format == siteRecoveryTreeFormat {
		confirmed.Format, confirmed.TreeSHA256 = siteRecoveryTreeFormat, receipt.TreeSHA256
	}
	website := filepath.Join(p.Destination, "website")
	if err != nil || confirmed != receipt || !canonicalPrivateRecoveryDir(website) || !d.targetCurrent(ctx) ||
		!d.databaseRestored(ctx, operation, receipt.Format == 1) || d.databaseReadback(ctx) == "" {
		return SiteRecoveryDrillReport{}, errRecoveryDrill
	}
	if receipt.Format == siteRecoveryTreeFormat {
		err = d.verifyWebsite(ctx, website, receipt.TreeSHA256)
	} else {
		_, err = d.fileReadback(ctx, website)
	}
	if err != nil || !d.targetCurrent(ctx) {
		return SiteRecoveryDrillReport{}, errors.Join(errRecoveryDrill, err)
	}
	return receipt, nil
}

func (d siteRecoveryDrill) report(operation string, readBack time.Time) (SiteRecoveryDrillReport, error) {
	p := d.profile
	if !readBack.After(p.FailureAt) || readBack.After(time.Now()) {
		return SiteRecoveryDrillReport{}, errRecoveryDrill
	}
	rpo := recoveryMillis(p.FailureAt.Sub(d.point.WindowStart))
	rto := recoveryMillis(readBack.Sub(p.FailureAt))
	return SiteRecoveryDrillReport{Format: 1, OperationID: operation, PlanSHA256: d.approval.SHA256, PointID: p.PointID, PointSHA256: p.PointSHA256,
		Target: p.Name, TargetVersion: p.Version, DatabaseSHA256: d.database.SHA256, FileSampleSHA256: p.FileSHA256, RowSampleSHA256: p.DatabaseSample.SHA256,
		RecoveryPointAt: d.point.WindowStart.UTC(), FailureAt: p.FailureAt, ReadBackAt: readBack,
		ObservedRPOMS: rpo, ObservedRTOMS: rto, MaxRPOMS: *p.MaxRPOMillis, MaxRTOMS: p.MaxRTOMillis,
		ObjectivesMet: rpo <= *p.MaxRPOMillis && rto <= p.MaxRTOMillis}, nil
}

func recoveryMillis(value time.Duration) int64 {
	millis := value.Milliseconds()
	if value%time.Millisecond != 0 {
		millis++
	}
	return millis
}
