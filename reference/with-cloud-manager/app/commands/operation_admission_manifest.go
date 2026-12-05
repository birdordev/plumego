package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const maxOperationAdmissionManifest = 8 << 20

type operationAdmissionManifest struct {
	APIBase          string                      `json:"api_base"`
	APIRevision      string                      `json:"api_revision,omitempty"`
	Tenant           string                      `json:"tenant"`
	Project          string                      `json:"project"`
	StartAt          time.Time                   `json:"start_at"`
	DurationSeconds  int                         `json:"duration_seconds"`
	Rate             int                         `json:"requests_per_second"`
	ArrivalOffsetsMS []*int                      `json:"arrival_offsets_ms,omitempty"`
	Workers          int                         `json:"workers"`
	Cases            []operationAdmissionCase    `json:"cases"`
	Requests         []operationAdmissionRequest `json:"requests"`
}

type operationAdmissionCase struct {
	Name     string `json:"name"`
	MaxP95MS int    `json:"maximum_p95_ms"`
}

type operationAdmissionRequest struct {
	Case     string                    `json:"case"`
	Command  string                    `json:"command"`
	Key      string                    `json:"idempotency_key"`
	Revision int64                     `json:"if_match,omitempty"`
	Body     json.RawMessage           `json:"body"`
	Expected []operationAdmissionScope `json:"expected_operations"`
}

type operationAdmissionScope struct {
	Account      string        `json:"account"`
	Region       string        `json:"region"`
	Action       string        `json:"action"`
	AssetID      string        `json:"asset_id,omitempty"`
	ResourceKind provider.Kind `json:"resource_kind,omitempty"`
	VolumeID     string        `json:"volume_id,omitempty"`
}

func (m operationAdmissionManifest) arrivalPlan(maximumP95 int) assetArrivalRate {
	plan := AssetArrivalPlan(m.DurationSeconds, m.Rate, m.Workers, time.Duration(maximumP95)*time.Millisecond)
	plan.dropElapsedSlots = true
	if m.ArrivalOffsetsMS != nil {
		plan.Requests = len(m.ArrivalOffsetsMS)
		plan.slots = make([]assetArrivalSlot, plan.Requests)
		for i := range plan.slots {
			plan.slots[i] = m.sparseSlot(i)
		}
	}
	return plan
}

func (m operationAdmissionManifest) sparseSlot(index int) assetArrivalSlot {
	offset := time.Duration(*m.ArrivalOffsetsMS[index]) * time.Millisecond
	return assetArrivalSlot{offset: offset, expires: min(offset+fixedArrivalOffset(m.Rate, 1), time.Duration(m.DurationSeconds)*time.Second)}
}

func (m operationAdmissionManifest) scheduledAt(index int) time.Time {
	if m.ArrivalOffsetsMS != nil {
		return m.StartAt.Add(m.sparseSlot(index).offset)
	}
	return m.StartAt.Add(fixedArrivalOffset(m.Rate, index))
}

func (m operationAdmissionManifest) matchesSchedule(index int, sample operationAdmissionSample) bool {
	if sample.SentAt == nil {
		return true
	}
	return !sample.SentAt.Before(m.scheduledAt(index)) && (m.ArrivalOffsetsMS == nil || sample.SentAt.Before(m.StartAt.Add(m.sparseSlot(index).expires)))
}

func (m operationAdmissionManifest) validArrivalSchedule() bool {
	if m.ArrivalOffsetsMS == nil {
		return len(m.Requests) == m.Rate*m.DurationSeconds
	}
	if len(m.ArrivalOffsetsMS) == 0 || len(m.ArrivalOffsetsMS) != len(m.Requests) {
		return false
	}
	previous := 0
	for i, offset := range m.ArrivalOffsetsMS {
		if offset == nil || *offset < 0 || *offset >= m.DurationSeconds*1000 || (i > 0 && (*offset-previous)*m.Rate < 1000) {
			return false
		}
		previous = *offset
	}
	return true
}

func readOperationAdmissionManifest(input io.Reader, base *url.URL, tenant, project string) (operationAdmissionManifest, string, error) {
	var manifest operationAdmissionManifest
	data, err := projecthttp.ReadInput(input, maxOperationAdmissionManifest)
	if err != nil {
		return manifest, "", err
	}
	invalid := errors.New("invalid operation admission workload or target")
	if !models.DecodeUniqueJSONObject(data, &manifest, false) {
		return manifest, "", invalid
	}
	approved, err := projecthttp.BaseURL(manifest.APIBase)
	if err != nil || strings.TrimSuffix(approved.String(), "/") != strings.TrimSuffix(base.String(), "/") ||
		(manifest.APIRevision != "" && !models.ValidBuildRevision(manifest.APIRevision)) ||
		manifest.Tenant != tenant || manifest.Project != project || manifest.StartAt.IsZero() || manifest.StartAt.Nanosecond()%1000 != 0 ||
		manifest.DurationSeconds < 1 || manifest.DurationSeconds > 600 || manifest.Rate < 1 || manifest.Rate > 1000 ||
		manifest.Workers < 1 || manifest.Workers > 128 || len(manifest.Requests) > operations.LatencyLimit ||
		len(manifest.Cases) < 1 || len(manifest.Cases) > 32 || !manifest.validArrivalSchedule() {
		return manifest, "", invalid
	}
	return manifest, releaseSHA256(data), nil
}

func (r operationAdmissionRequest) plan(base *url.URL, tenant, project string, from, until time.Time) (projecthttp.Request, bool) {
	args := []string{r.Command, tenant, project, "--idempotency-key", r.Key}
	if r.Revision != 0 {
		args = append(args, "--if-match", strconv.FormatInt(r.Revision, 10))
	}
	plan, err := PlanOperationRequest(base, args)
	body := bytes.TrimSpace(r.Body)
	if err != nil || plan.Method != http.MethodPost || plan.Status != http.StatusAccepted || plan.Key == "" ||
		r.Command == "request-reclaim" || len(body) == 0 || body[0] != '{' || len(body) > plan.InputLimit {
		return plan, false
	}
	if r.Command == "submit-batch" {
		var batch operations.BatchInput
		if err := json.Unmarshal(body, &batch); err != nil || len(batch.Items) == 0 || len(batch.Items) > operations.MaxBatchItems ||
			len(batch.Items) != len(r.Expected) {
			return plan, false
		}
		for index, item := range batch.Items {
			if !r.Expected[index].matchesInput(item.Input) {
				return plan, false
			}
		}
	} else if len(r.Expected) != 1 {
		return plan, false
	} else if r.Command == "submit" {
		var item operations.Input
		if err := json.Unmarshal(body, &item); err != nil || !r.Expected[0].matchesInput(item) {
			return plan, false
		}
	}
	for _, expected := range r.Expected {
		filter := operations.LatencyFilter{BacklogFilter: operations.BacklogFilter{Account: expected.Account, Region: expected.Region},
			Action: expected.Action, From: from, Until: until}
		if expected.Account == "" || expected.Action == "" || !filter.Valid() || !validCapacityText(expected.AssetID, provider.MaxObjectIDSize) ||
			(expected.ResourceKind != "" && !expected.validResourceTarget()) {
			return plan, false
		}
	}
	plan.Body, plan.InputLimit = body, 0
	return plan, true
}

func (s operationAdmissionScope) matchesInput(input operations.Input) bool {
	return s.matches(operationAdmissionScope{Account: input.Account, Region: input.Region, Action: input.Action,
		AssetID: input.AssetID, ResourceKind: provider.Instance, VolumeID: input.VolumeID})
}

func (s operationAdmissionScope) matches(received operationAdmissionScope) bool {
	return s.Account == received.Account && s.Region == received.Region && s.Action == received.Action &&
		(s.AssetID == "" || s.AssetID == received.AssetID) &&
		(s.ResourceKind == "" || s.ResourceKind == received.ResourceKind && s.VolumeID == received.VolumeID)
}

func (s operationAdmissionScope) validResourceTarget() bool {
	return (releaseOperationTarget{AssetID: s.AssetID, ResourceKind: s.ResourceKind, VolumeID: s.VolumeID}).valid(s.Action)
}

func planOperationAdmission(m operationAdmissionManifest, base *url.URL, from, until time.Time) ([]projecthttp.Request, int, error) {
	cases := make(map[string]int, len(m.Cases))
	maxP95 := 0
	for _, c := range m.Cases {
		if _, known := cases[c.Name]; known || !models.ValidRequestSegment(c.Name) || c.MaxP95MS < 1 || c.MaxP95MS > 10000 {
			return nil, 0, errors.New("invalid or duplicate operation admission case")
		}
		cases[c.Name] = c.MaxP95MS
		maxP95 = max(maxP95, c.MaxP95MS)
	}
	plans := make([]projecthttp.Request, len(m.Requests))
	keys, covered := make(map[string]bool, len(m.Requests)), make(map[string]bool, len(m.Cases))
	cohorts := make(map[[3]string]int)
	for i, request := range m.Requests {
		plan, valid := request.plan(base, m.Tenant, m.Project, from, until)
		if !valid || cases[request.Case] == 0 || keys[request.Key] {
			return nil, 0, errors.New("invalid operation admission request or duplicate idempotency key")
		}
		// The latency ledger is aggregated by (account, region, action); once a single
		// cohort exceeds LatencyLimit the ledger query is rejected with 422 and the capacity
		// gate fails with the misleading request_failed/capacity_ledger_unverified. Reject
		// such workloads during planning instead.
		for _, expected := range request.Expected {
			key := [3]string{expected.Account, expected.Region, expected.Action}
			cohorts[key]++
			if cohorts[key] > operations.LatencyLimit {
				return nil, 0, errors.New("operation admission cohort exceeds the latency ledger window")
			}
		}
		plans[i], keys[request.Key], covered[request.Case] = plan, true, true
	}
	if len(covered) != len(cases) {
		return nil, 0, errors.New("operation admission case has no planned requests")
	}
	return plans, maxP95, nil
}
