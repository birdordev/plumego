package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/internal/inventory"
)

const inventorySamplePercent = 95

type inventorySampleConfig struct {
	query       url.Values
	expected    int64
	manifest    bool
	fingerprint string
	samples     int
	interval    time.Duration
	repeatSince time.Time
}

func InventorySampleOptions(args []string) (inventorySampleConfig, bool) {
	var options inventorySampleConfig
	flags := flag.NewFlagSet("inventory-sample", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Int64Var(&options.expected, "expected-scopes", 0, "")
	flags.BoolVar(&options.manifest, "scope-manifest", false, "")
	flags.IntVar(&options.samples, "samples", 31, "")
	flags.DurationVar(&options.interval, "interval", 30*time.Second, "")
	cloud := flags.String("provider", "", "")
	account := flags.String("account", "", "")
	flags.Func("repeat-since", "", func(value string) error {
		stamp, err := time.Parse(time.RFC3339Nano, value)
		if err != nil || stamp.IsZero() || stamp.Nanosecond()%1000 != 0 {
			return errors.New("expected an RFC 3339 timestamp with microsecond precision")
		}
		options.repeatSince = stamp.UTC()
		return nil
	})
	if flags.Parse(args) != nil || flags.NArg() != 0 || options.expected < 0 || options.expected > 1_000_000_000 ||
		(!options.manifest && (options.expected == 0 || !options.repeatSince.IsZero())) ||
		options.samples < 1 || options.samples > 1440 || options.interval < time.Second || options.interval > time.Hour ||
		time.Duration(options.samples-1)*options.interval > 24*time.Hour {
		return inventorySampleConfig{}, false
	}
	options.query = url.Values{"limit": {"1"}, "window_seconds": {strconv.Itoa(inventory.DefaultFreshnessWindow)}}
	options.setRepeatQuery()
	if *cloud != "" {
		options.query.Set("provider", *cloud)
	}
	if *account != "" {
		options.query.Set("account", *account)
	}
	return options, true
}

func (o inventorySampleConfig) setRepeatQuery() {
	if !o.repeatSince.IsZero() {
		o.query.Set("repeat_since", o.repeatSince.Format(time.RFC3339Nano))
	}
}

type inventorySampleScope struct {
	Tenant   string `json:"tenant"`
	Project  string `json:"project"`
	Provider string `json:"provider,omitempty"`
	Account  string `json:"account,omitempty"`
}

type InventorySample struct {
	Type string `json:"type"`
	inventorySampleScope
	Number                  int                                `json:"number"`
	AsOf                    time.Time                          `json:"as_of"`
	Window                  int                                `json:"window_seconds"`
	ExpectedScopes          int64                              `json:"expected_scopes"`
	ExpectedFingerprint     string                             `json:"expected_scope_fingerprint,omitempty"`
	ScopeFingerprint        string                             `json:"scope_fingerprint,omitempty"`
	ScopeBindingFingerprint string                             `json:"scope_binding_fingerprint,omitempty"`
	Summary                 inventory.FreshnessSummary         `json:"summary"`
	Dispatch                inventory.FreshnessDispatchSummary `json:"dispatch_summary"`
	RepeatSummary           *inventory.FreshnessRepeatSummary  `json:"repeat_summary,omitempty"`
	Passed                  bool                               `json:"passed"`
}

type InventorySampleResult struct {
	Type string `json:"type"`
	inventorySampleScope
	Samples            int   `json:"samples"`
	Passed             int   `json:"passed_samples"`
	MinPercent         int   `json:"minimum_fresh_percent"`
	ThresholdMet       bool  `json:"threshold_met"`
	RepeatThresholdMet *bool `json:"repeat_threshold_met,omitempty"`
}

func runInventorySamples(ctx context.Context, plan projecthttp.Request, token string, output io.Writer, transport http.RoundTripper,
	options inventorySampleConfig, scope inventorySampleScope,
) error {
	encoder := json.NewEncoder(output)
	result := InventorySampleResult{Type: "summary", inventorySampleScope: scope, Samples: options.samples, MinPercent: inventorySamplePercent}
	var previous time.Time
	var repeatMet bool
	for i := range options.samples {
		if i != 0 {
			timer := time.NewTimer(options.interval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		sample, err := readInventorySample(ctx, plan, token, transport, options, scope, previous, i+1)
		if err != nil {
			return err
		}
		previous = sample.AsOf
		if !options.repeatSince.IsZero() {
			repeatMet = sample.completesRepeat()
		}
		if sample.Passed {
			result.Passed++
		}
		if err := encoder.Encode(sample); err != nil {
			return err
		}
	}
	result.ThresholdMet = result.Passed == result.Samples
	if !options.repeatSince.IsZero() {
		result.RepeatThresholdMet = &repeatMet
		result.ThresholdMet = result.ThresholdMet && repeatMet
	}
	if err := encoder.Encode(result); err != nil {
		return err
	}
	if result.Passed != result.Samples {
		return errors.New("inventory freshness samples did not meet the release threshold")
	}
	if !result.ThresholdMet {
		return errors.New("inventory scopes did not complete two full scans during the requested window")
	}
	return nil
}

func readInventorySample(ctx context.Context, plan projecthttp.Request, token string, transport http.RoundTripper,
	options inventorySampleConfig, scope inventorySampleScope, previous time.Time, number int,
) (InventorySample, error) {
	var body bytes.Buffer
	if err := projecthttp.Run(ctx, plan, token, nil, &body, transport); err != nil {
		return InventorySample{}, err
	}
	var snapshot struct {
		AsOf                    time.Time                           `json:"as_of"`
		Window                  int                                 `json:"window_seconds"`
		Summary                 *inventory.FreshnessSummary         `json:"summary"`
		Dispatch                *inventory.FreshnessDispatchSummary `json:"dispatch_summary"`
		ScopeFingerprint        string                              `json:"scope_fingerprint"`
		ScopeBindingFingerprint string                              `json:"scope_binding_fingerprint"`
		RepeatSummary           *inventory.FreshnessRepeatSummary   `json:"repeat_summary"`
	}
	if err := json.Unmarshal(body.Bytes(), &snapshot); err != nil || snapshot.AsOf.IsZero() ||
		!snapshot.AsOf.After(previous) || snapshot.Window != inventory.DefaultFreshnessWindow ||
		snapshot.Summary == nil || snapshot.Dispatch == nil || !validSampleCounts(*snapshot.Summary, *snapshot.Dispatch) {
		return InventorySample{}, errors.New("invalid or non-increasing inventory freshness snapshot")
	}
	if options.manifest && !inventory.ValidFreshnessScopeFingerprint(snapshot.ScopeFingerprint) {
		return InventorySample{}, errors.New("inventory freshness snapshot has no valid scope fingerprint")
	}
	if snapshot.ScopeBindingFingerprint != "" && !inventory.ValidFreshnessScopeBindingFingerprint(snapshot.ScopeBindingFingerprint) {
		return InventorySample{}, errors.New("invalid inventory scope binding fingerprint")
	}
	if !options.repeatSince.IsZero() {
		if !validInventoryRepeatSummary(snapshot.RepeatSummary, options.repeatSince, snapshot.AsOf, snapshot.Summary.Total) {
			return InventorySample{}, errors.New("invalid inventory repeat completion evidence")
		}
	}
	freshEnough := snapshot.Summary.Fresh >= (options.expected*inventorySamplePercent+99)/100
	passed := snapshot.Summary.Total == options.expected && freshEnough &&
		(!options.manifest || snapshot.ScopeFingerprint == options.fingerprint)
	return InventorySample{Type: "sample", inventorySampleScope: scope, Number: number, AsOf: snapshot.AsOf,
		Window: snapshot.Window, ExpectedScopes: options.expected, ExpectedFingerprint: options.fingerprint,
		ScopeFingerprint: snapshot.ScopeFingerprint, ScopeBindingFingerprint: snapshot.ScopeBindingFingerprint,
		Summary: *snapshot.Summary, Dispatch: *snapshot.Dispatch,
		RepeatSummary: snapshot.RepeatSummary, Passed: passed}, nil
}

func (s InventorySample) completesRepeat() bool {
	return s.RepeatSummary != nil && s.ScopeFingerprint == s.ExpectedFingerprint &&
		s.RepeatSummary.CompletedTwice == s.ExpectedScopes
}

func validInventoryRepeatSummary(repeat *inventory.FreshnessRepeatSummary, since, asOf time.Time, total int64) bool {
	return repeat != nil && repeat.WindowBasis == inventory.FreshnessRepeatWindowBasis &&
		repeat.Since.Equal(since) && !since.After(asOf) &&
		matchesSampleTotal(total, repeat.CompletedTwice, repeat.CompletedOnce, repeat.Pending)
}

func validSampleCounts(summary inventory.FreshnessSummary, dispatch inventory.FreshnessDispatchSummary) bool {
	return matchesSampleTotal(summary.Total, summary.Fresh, summary.Stale, summary.Pending) &&
		matchesSampleTotal(summary.Total, dispatch.Scheduled, dispatch.Ready, dispatch.AccountBusy, dispatch.Cooldown, dispatch.Leased) &&
		dispatch.LongestReadyOverdue >= 0 && (dispatch.Ready != 0 || dispatch.LongestReadyOverdue == 0)
}

func matchesSampleTotal(total int64, counts ...int64) bool {
	for _, count := range counts {
		if count < 0 || count > total {
			return false
		}
		total -= count
	}
	return total == 0
}
