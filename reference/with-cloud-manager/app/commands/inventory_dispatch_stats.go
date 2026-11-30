package commands

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/controller"
)

const dispatchStatsUsage = `usage: cloud-manager governance inventory-dispatch-stats --from TIME --until TIME [--workload-watch [--schedule-id ID [--min-successful-rounds COUNT]]] [--expect TENANT/PROVIDER]... [--max-p95-ms MILLISECONDS] < controller.ndjson`

const maxDispatchStatsClaims = 250_000

type DispatchCohort struct {
	Tenant   string `json:"tenant"`
	Provider string `json:"provider"`
}

type dispatchStatsOptions struct {
	from, until       time.Time
	expected          map[DispatchCohort]bool
	maxP95            int64
	workloadWatch     bool
	scheduleID        int64
	minRounds         int
	strictClaimFields bool
}

func parseDispatchStatsOptions(args []string) (dispatchStatsOptions, error) {
	options := dispatchStatsOptions{expected: make(map[DispatchCohort]bool)}
	flags := flag.NewFlagSet("inventory-dispatch-stats", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	from := flags.String("from", "", "")
	until := flags.String("until", "", "")
	flags.Int64Var(&options.maxP95, "max-p95-ms", -1, "")
	flags.BoolVar(&options.workloadWatch, "workload-watch", false, "")
	flags.IntVar(&options.minRounds, "min-successful-rounds", 0, "")
	flags.Func("schedule-id", "", func(value string) error {
		id, err := controller.ParseScheduleID(value)
		options.scheduleID = id
		return err
	})
	flags.Func("expect", "", func(value string) error {
		tenant, cloud, found := strings.Cut(value, "/")
		cohort := DispatchCohort{Tenant: tenant, Provider: cloud}
		if !found || !validDispatchStatsLabel(tenant) || !validDispatchStatsLabel(cloud) || options.expected[cohort] {
			return errors.New("invalid or duplicate expected cohort")
		}
		options.expected[cohort] = true
		return nil
	})
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || options.maxP95 < -1 ||
		(options.scheduleID != 0 && !options.workloadWatch) || options.minRounds < 0 ||
		options.minRounds > maxDispatchStatsClaims || (options.minRounds != 0 && options.scheduleID == 0) {
		return options, errors.New(dispatchStatsUsage)
	}
	start, startErr := time.Parse(time.RFC3339Nano, *from)
	end, endErr := time.Parse(time.RFC3339Nano, *until)
	if startErr != nil || endErr != nil || !start.Before(end) {
		return options, errors.New(dispatchStatsUsage)
	}
	options.from, options.until = start.UTC(), end.UTC()
	return options, nil
}

func validDispatchStatsLabel(value string) bool {
	return models.ValidRequestSegment(value) && strings.TrimSpace(value) == value
}

type dispatchClaimKey struct {
	ScheduleID int64 `json:"schedule_id"`
	Fence      int64 `json:"fence"`
}

type dispatchClaim struct {
	dispatchClaimKey
	DispatchCohort
	Account             string    `json:"account"`
	Kind                string    `json:"kind"`
	Region              string    `json:"-"`
	HasRegion           bool      `json:"-"`
	ControllerRevision  string    `json:"controller_revision"`
	CredentialRevision  int64     `json:"credential_revision"`
	ScheduleActivatedAt time.Time `json:"schedule_activated_at"`
	DueAt               time.Time `json:"due_at"`
	ClaimedAt           time.Time `json:"claimed_at"`
}

type DispatchWaitStats struct {
	Claims int   `json:"claims"`
	P50    int64 `json:"p50_ms"`
	P95    int64 `json:"p95_ms"`
	Max    int64 `json:"max_ms"`
}

type DispatchCohortStats struct {
	DispatchCohort
	DispatchWaitStats
}

type DispatchStatsReport struct {
	From                time.Time                    `json:"from"`
	Until               time.Time                    `json:"until"`
	InputDigest         string                       `json:"input_sha256"`
	Claims              int                          `json:"claims"`
	Duplicates          int                          `json:"duplicates"`
	WorkloadWatch       bool                         `json:"workload_watch,omitempty"`
	ScheduleID          int64                        `json:"schedule_id,omitempty"`
	SuccessfulRounds    *int                         `json:"successful_rounds,omitempty"`
	MinSuccessfulRounds int                          `json:"min_successful_rounds,omitempty"`
	MaxP95              *int64                       `json:"max_p95_ms,omitempty"`
	Providers           map[string]DispatchWaitStats `json:"providers"`
	Tenants             map[string]DispatchWaitStats `json:"tenants"`
	Cohorts             []DispatchCohortStats        `json:"cohorts"`
	Missing             []DispatchCohort             `json:"missing_cohorts"`
	OverLimit           []DispatchCohort             `json:"over_limit_cohorts"`
	ThresholdMet        bool                         `json:"threshold_met"`
}

func RunDispatchStats(ctx context.Context, args []string, input io.Reader, output io.Writer) error {
	options, err := parseDispatchStatsOptions(args)
	if err != nil {
		return err
	}
	digest := sha256.New()
	var rounds map[dispatchClaimKey]dispatchWatchRound
	if options.workloadWatch {
		rounds = make(map[dispatchClaimKey]dispatchWatchRound)
	}
	claims, duplicates, err := readDispatchClaims(ctx, options, io.TeeReader(input, digest), rounds)
	if err != nil {
		return err
	}
	report := summarizeDispatchClaims(options, claims)
	if options.workloadWatch {
		counts, err := countMatchedWatchRounds(claims, rounds)
		if err != nil {
			return err
		}
		report.SuccessfulRounds, report.MinSuccessfulRounds = &counts.successful, options.minRounds
		report.ThresholdMet = report.ThresholdMet && counts.successful >= options.minRounds
	}
	report.Duplicates = duplicates
	report.InputDigest = hex.EncodeToString(digest.Sum(nil))
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return err
	}
	if !report.ThresholdMet {
		return errors.New("inventory dispatch evidence did not meet the requested threshold")
	}
	return nil
}

func readDispatchClaims(ctx context.Context, options dispatchStatsOptions, input io.Reader,
	rounds map[dispatchClaimKey]dispatchWatchRound,
) (map[dispatchClaimKey]dispatchClaim, int, error) {
	scanner := bufio.NewScanner(input)
	claims := make(map[dispatchClaimKey]dispatchClaim)
	duplicates := 0
	message := controller.InventoryDispatchEvent
	if options.workloadWatch {
		message = controller.WorkloadWatchDispatchEvent
	}
	for line := 1; scanner.Scan(); line++ {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		var header *struct {
			Message string `json:"msg"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &header); err != nil || header == nil {
			return nil, 0, fmt.Errorf("inventory dispatch log line %d: invalid log object", line)
		}
		failedRound := header.Message == controller.WorkloadWatchRoundFailedEvent
		if rounds != nil && (header.Message == controller.WorkloadWatchRoundEvent || failedRound) {
			if err := collectWatchRound(scanner.Bytes(), options, rounds, failedRound); err != nil {
				return nil, 0, fmt.Errorf("inventory dispatch log line %d: %w", line, err)
			}
			continue
		}
		if header.Message != message {
			continue
		}
		record, included, err := decodeDispatchClaim(scanner.Bytes(), options)
		if err != nil {
			return nil, 0, fmt.Errorf("inventory dispatch log line %d: %w", line, err)
		}
		if !included {
			continue
		}
		if prior, exists := claims[record.dispatchClaimKey]; exists {
			if prior != record {
				return nil, 0, fmt.Errorf("inventory dispatch log line %d: conflicting claim for the same schedule and fence", line)
			}
			duplicates++
			continue
		}
		if len(claims) >= maxDispatchStatsClaims {
			return nil, 0, errors.New("inventory dispatch claim limit exceeded; use a shorter window")
		}
		claims[record.dispatchClaimKey] = record
	}
	if scanner.Err() != nil {
		return nil, 0, errors.New("inventory dispatch log could not be read or exceeds the per-line size limit")
	}
	return claims, duplicates, ctx.Err()
}

func decodeDispatchClaim(line []byte, options dispatchStatsOptions) (dispatchClaim, bool, error) {
	if options.strictClaimFields && !models.UniqueJSONFields(json.NewDecoder(bytes.NewReader(line)), true) {
		return dispatchClaim{}, false, errors.New("ambiguous dispatch claim fields")
	}
	var record struct {
		dispatchClaim
		Schema       int     `json:"schema_version"`
		Wait         *int64  `json:"due_wait_ms"`
		LoggedRegion *string `json:"region"`
	}
	if err := json.Unmarshal(line, &record); err != nil || record.Schema != 1 || record.ScheduleID < 1 || record.Fence < 1 ||
		!validDispatchStatsLabel(record.Tenant) || !validDispatchStatsLabel(record.Provider) ||
		!validDispatchStatsLabel(record.Account) || !validDispatchStatsLabel(record.Kind) ||
		(record.Kind == controller.WorkloadWatchScheduleKind) != options.workloadWatch ||
		(record.LoggedRegion != nil && *record.LoggedRegion != "" && !validDispatchStatsLabel(*record.LoggedRegion)) ||
		(record.ControllerRevision != "" && !models.ValidBuildRevision(record.ControllerRevision)) ||
		record.CredentialRevision < 0 || record.ScheduleActivatedAt.After(record.ClaimedAt) ||
		record.DueAt.IsZero() || record.ClaimedAt.IsZero() || record.ClaimedAt.Before(record.DueAt) ||
		record.Wait == nil || *record.Wait != record.ClaimedAt.Sub(record.DueAt).Milliseconds() {
		return dispatchClaim{}, false, errors.New("invalid dispatch claim")
	}
	if record.LoggedRegion != nil {
		record.Region, record.HasRegion = *record.LoggedRegion, true
	}
	record.DueAt, record.ClaimedAt = record.DueAt.UTC(), record.ClaimedAt.UTC()
	record.ScheduleActivatedAt = record.ScheduleActivatedAt.UTC()
	included := options.includes(record.ScheduleID, record.ClaimedAt)
	return record.dispatchClaim, included, nil
}

func (o dispatchStatsOptions) includes(scheduleID int64, at time.Time) bool {
	return !at.Before(o.from) && at.Before(o.until) && (o.scheduleID == 0 || scheduleID == o.scheduleID)
}

func summarizeDispatchClaims(options dispatchStatsOptions, claims map[dispatchClaimKey]dispatchClaim) DispatchStatsReport {
	cohortWaits := make(map[DispatchCohort][]int64, len(options.expected))
	for cohort := range options.expected {
		cohortWaits[cohort] = nil
	}
	providerWaits := make(map[string][]int64)
	tenantWaits := make(map[string][]int64)
	for _, claim := range claims {
		wait := claim.ClaimedAt.Sub(claim.DueAt).Milliseconds()
		cohortWaits[claim.DispatchCohort] = append(cohortWaits[claim.DispatchCohort], wait)
		providerWaits[claim.Provider] = append(providerWaits[claim.Provider], wait)
		tenantWaits[claim.Tenant] = append(tenantWaits[claim.Tenant], wait)
	}
	report := DispatchStatsReport{
		From: options.from, Until: options.until, Claims: len(claims),
		WorkloadWatch: options.workloadWatch, ScheduleID: options.scheduleID,
		Providers: make(map[string]DispatchWaitStats, len(providerWaits)), Tenants: make(map[string]DispatchWaitStats, len(tenantWaits)),
		Cohorts: make([]DispatchCohortStats, 0, len(cohortWaits)), Missing: []DispatchCohort{}, OverLimit: []DispatchCohort{},
	}
	if options.maxP95 >= 0 {
		report.MaxP95 = &options.maxP95
	}
	for cloud, waits := range providerWaits {
		report.Providers[cloud] = summarizeDispatchWaits(waits)
	}
	for tenant, waits := range tenantWaits {
		report.Tenants[tenant] = summarizeDispatchWaits(waits)
	}
	for cohort, waits := range cohortWaits {
		report.Cohorts = append(report.Cohorts, DispatchCohortStats{cohort, summarizeDispatchWaits(waits)})
	}
	slices.SortFunc(report.Cohorts, func(a, b DispatchCohortStats) int {
		return cmp.Or(strings.Compare(a.Tenant, b.Tenant), strings.Compare(a.Provider, b.Provider))
	})
	for _, cohort := range report.Cohorts {
		if cohort.Claims == 0 {
			report.Missing = append(report.Missing, cohort.DispatchCohort)
		} else if report.MaxP95 != nil && cohort.P95 > *report.MaxP95 {
			report.OverLimit = append(report.OverLimit, cohort.DispatchCohort)
		}
	}
	report.ThresholdMet = report.Claims > 0 && len(report.Missing) == 0 && len(report.OverLimit) == 0
	return report
}

func summarizeDispatchWaits(waits []int64) DispatchWaitStats {
	count := len(waits)
	if count == 0 {
		return DispatchWaitStats{}
	}
	slices.Sort(waits)
	return DispatchWaitStats{Claims: count, P50: waits[(count+1)/2-1], P95: waits[(count*95+99)/100-1], Max: waits[count-1]}
}
