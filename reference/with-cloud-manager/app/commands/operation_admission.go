package commands

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
)

type operationAdmissionReport struct {
	APIBase                string                      `json:"api_base"`
	APIRevision            string                      `json:"api_revision,omitempty"`
	UnverifiedAPIResponses int                         `json:"unverified_api_responses,omitempty"`
	Version                int                         `json:"version"`
	Tenant                 string                      `json:"tenant"`
	Project                string                      `json:"project"`
	ManifestSHA256         string                      `json:"manifest_sha256"`
	From                   time.Time                   `json:"from"`
	Until                  time.Time                   `json:"until"`
	FinishedAt             time.Time                   `json:"finished_at"`
	Rate                   int                         `json:"requests_per_second"`
	Workers                int                         `json:"workers"`
	QueueLimit             int                         `json:"queue_limit"`
	Interrupted            bool                        `json:"interrupted"`
	Cases                  []operationAdmissionOutcome `json:"cases"`
	Samples                []operationAdmissionSample  `json:"samples"`
	ThresholdMet           bool                        `json:"threshold_met"`
}

type operationAdmissionSample struct {
	Index             int        `json:"index"`
	Case              string     `json:"case"`
	State             string     `json:"state"`
	SentAt            *time.Time `json:"sent_at,omitempty"`
	QueueMS           float64    `json:"queue_wait_ms"`
	RTTMS             float64    `json:"http_round_trip_ms"`
	HTTPStatus        int        `json:"http_status,omitempty"`
	BatchID           string     `json:"batch_id,omitempty"`
	OperationIDs      []string   `json:"operation_ids,omitempty"`
	ReceiptSHA256     []string   `json:"receipt_sha256,omitempty"`
	APIStandbyReceipt bool       `json:"api_standby_receipt,omitempty"`
	APIRevision       string     `json:"api_revision,omitempty"`
	rtt               time.Duration
}

type operationAdmissionOutcome struct {
	Name         string  `json:"name"`
	MaxP95MS     int     `json:"maximum_p95_ms"`
	Planned      int     `json:"planned"`
	Accepted     int     `json:"accepted"`
	Operations   int     `json:"operations"`
	LateReceipts int     `json:"late_receipts,omitempty"`
	P95MS        float64 `json:"http_round_trip_p95_ms,omitempty"`
	Passed       bool    `json:"passed"`
}

func runOperationAdmission(ctx context.Context, base *url.URL, tenant, project, token string, input io.Reader, output io.Writer,
	transport http.RoundTripper,
) error {
	if !projecthttp.ValidToken(token) {
		return errors.New("a valid CLOUD_MANAGER_API_TOKEN is required")
	}
	manifest, digest, err := readOperationAdmissionManifest(input, base, tenant, project)
	if err != nil {
		return err
	}
	from := manifest.StartAt.UTC()
	until := from.Add(time.Duration(manifest.DurationSeconds) * time.Second)
	plans, maximumP95, err := planOperationAdmission(manifest, base, from, until)
	if err != nil {
		return err
	}
	if !time.Now().Before(from) {
		return errors.New("operation admission workload start must be in the future")
	}
	arrivals := manifest.arrivalPlan(maximumP95)
	report := operationAdmissionReport{APIBase: base.String(), APIRevision: manifest.APIRevision, Version: 1, Tenant: tenant, Project: project, ManifestSHA256: digest, From: from, Until: until,
		Rate: manifest.Rate, Workers: manifest.Workers, QueueLimit: arrivals.waiting, Samples: make([]operationAdmissionSample, len(plans))}
	for i, req := range manifest.Requests {
		report.Samples[i] = operationAdmissionSample{Index: i + 1, Case: req.Case, State: "not_sent"}
	}
	results, runErr := DriveAssetArrivals(ctx, from, arrivals, func(ctx context.Context, i int, at time.Time) error {
		sendUntil := until
		if manifest.ArrivalOffsetsMS != nil {
			sendUntil = from.Add(arrivals.slot(i).expires)
		}
		if time.Now().Before(sendUntil) && ctx.Err() == nil {
			measureOperationAdmission(ctx, plans[i], manifest.Requests[i], from, until, at, sendUntil, token, transport, &report.Samples[i])
		}
		return nil
	})
	for i, result := range results {
		if result.Dropped {
			report.Samples[i].State = "dropped"
		}
	}
	report.Interrupted = runErr != nil
	report.summarize(manifest.Cases)
	report.finish(time.Now())
	if err := json.NewEncoder(output).Encode(report); err != nil || runErr != nil {
		return errors.Join(err, runErr)
	}
	if !report.ThresholdMet {
		return errors.New("operation admission workload did not meet the release threshold")
	}
	return nil
}

func measureOperationAdmission(ctx context.Context, plan projecthttp.Request, request operationAdmissionRequest,
	from, until, at, sendUntil time.Time, token string, transport http.RoundTripper, sample *operationAdmissionSample,
) {
	var output bytes.Buffer
	if transport == nil {
		transport = http.DefaultTransport
	}
	evidence := admissionReceiptTransport{next: transport, plannedAt: at, until: sendUntil}
	err := projecthttp.Run(ctx, plan, token, nil, &output, &evidence)
	if evidence.startedAt.IsZero() {
		return
	}
	started := evidence.startedAt.UTC()
	sample.SentAt, sample.QueueMS = &started, durationMS(evidence.startedAt.Sub(at))
	sample.rtt = time.Since(evidence.startedAt)
	sample.RTTMS = durationMS(sample.rtt)
	if err != nil {
		sample.State = "unknown"
		var status *projecthttp.StatusError
		if errors.As(err, &status) {
			sample.HTTPStatus = status.Status
			if status.Status >= 400 && status.Status < 500 && status.Status != http.StatusRequestTimeout {
				sample.State = "rejected"
			}
		}
		return
	}
	sample.HTTPStatus = plan.Status
	batch, receipts, valid := readAdmissionReceipt(output.Bytes(), request, from, until)
	if !valid {
		sample.State = "invalid_receipt"
		return
	}
	sample.State, sample.BatchID = "accepted", batch
	sample.OperationIDs = make([]string, len(receipts))
	sample.ReceiptSHA256 = make([]string, len(receipts))
	for i, receipt := range receipts {
		sample.OperationIDs[i], sample.ReceiptSHA256[i] = receipt.ID, receipt.digest()
	}
	sample.APIStandbyReceipt, sample.APIRevision = evidence.standby, evidence.revision
}

type admissionReceiptTransport struct {
	next                        http.RoundTripper
	plannedAt, until, startedAt time.Time
	standby                     bool
	revision                    string
}

func (t *admissionReceiptTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if err := request.Context().Err(); err != nil {
		return nil, err
	}
	now := time.Now()
	if now.Before(t.plannedAt) || !now.Before(t.until) {
		return nil, errors.New("operation admission workload window is not active")
	}
	t.startedAt = now
	response, err := t.next.RoundTrip(request)
	if err != nil || response == nil || response.StatusCode != http.StatusAccepted {
		return response, err
	}
	if values := response.Header.Values(models.OperationReceiptAssuranceHeader); len(values) == 1 {
		t.standby = values[0] == models.OperationReceiptStandbyAssurance
	}
	t.revision = responseBuildRevision(response.Header)
	return response, nil
}

type operationAdmissionReceipt struct {
	operationAdmissionScope
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

func (r operationAdmissionReceipt) digest() string {
	data := []byte("cloud-manager/operation-admission-receipt/v1\x00")
	for _, field := range [...]string{r.ID, r.Account, r.Region, r.Action, string(r.ResourceKind), r.AssetID, r.VolumeID,
		r.CreatedAt.UTC().Format(time.RFC3339Nano)} {
		data = binary.AppendUvarint(data, uint64(len(field)))
		data = append(data, field...)
	}
	return releaseSHA256(data)
}

func readAdmissionReceipt(data []byte, request operationAdmissionRequest, from, until time.Time) (string, []operationAdmissionReceipt, bool) {
	var batchID string
	var received []operationAdmissionReceipt
	if request.Command == "submit-batch" {
		var batch struct {
			ID         string                      `json:"id"`
			Operations []operationAdmissionReceipt `json:"operations"`
		}
		if err := json.Unmarshal(data, &batch); err != nil || !models.ValidRequestSegment(batch.ID) {
			return "", nil, false
		}
		batchID, received = batch.ID, batch.Operations
	} else {
		var op operationAdmissionReceipt
		if err := json.Unmarshal(data, &op); err != nil {
			return "", nil, false
		}
		received = []operationAdmissionReceipt{op}
	}
	if len(received) != len(request.Expected) {
		return "", nil, false
	}
	for i, op := range received {
		if !models.ValidRequestSegment(op.ID) || op.CreatedAt.Before(from) || !op.CreatedAt.Before(until) ||
			!request.Expected[i].matches(op.operationAdmissionScope) {
			return "", nil, false
		}
	}
	return batchID, received, true
}

func durationMS(duration time.Duration) float64 { return float64(duration) / float64(time.Millisecond) }

func (s operationAdmissionSample) observedAt() time.Time {
	return s.SentAt.Add(time.Duration(math.Round(s.RTTMS * float64(time.Millisecond))))
}

func (r *operationAdmissionReport) finish(now time.Time) {
	r.FinishedAt = now.UTC()
	for _, sample := range r.Samples {
		if sample.SentAt == nil {
			continue
		}
		if observed := sample.observedAt(); observed.After(r.FinishedAt) {
			r.FinishedAt = observed
		}
	}
}

func (r *operationAdmissionReport) summarize(cases []operationAdmissionCase) {
	r.ThresholdMet = !r.Interrupted
	r.UnverifiedAPIResponses = 0
	byCase := make(map[string][]*operationAdmissionSample, len(cases))
	operationIDs, batchIDs := make(map[string]bool), make(map[string]bool)
	for i := range r.Samples {
		sample := &r.Samples[i]
		byCase[sample.Case] = append(byCase[sample.Case], sample)
		if sample.State != "accepted" {
			continue
		}
		if r.APIRevision != "" && sample.APIRevision != r.APIRevision {
			r.UnverifiedAPIResponses++
			r.ThresholdMet = false
		}
		duplicate := batchIDs[sample.BatchID]
		if sample.BatchID != "" {
			batchIDs[sample.BatchID] = true
		}
		for _, id := range sample.OperationIDs {
			duplicate = duplicate || operationIDs[id]
			operationIDs[id] = true
		}
		if duplicate {
			sample.State = "duplicate_receipt"
		}
	}
	for _, c := range cases {
		samples := byCase[c.Name]
		outcome := operationAdmissionOutcome{Name: c.Name, MaxP95MS: c.MaxP95MS, Planned: len(samples)}
		latencies := make([]time.Duration, 0, len(samples))
		for _, sample := range samples {
			if sample.State == "accepted" {
				latencies = append(latencies, sample.rtt)
				outcome.Operations += len(sample.OperationIDs)
				if !sample.observedAt().Before(r.Until) {
					outcome.LateReceipts++
				}
			}
		}
		outcome.Accepted = len(latencies)
		outcome.P95MS = durationMS(AssetLatencyP95(latencies))
		outcome.Passed = outcome.Accepted == outcome.Planned && outcome.LateReceipts == 0 && outcome.P95MS > 0 && outcome.P95MS <= float64(c.MaxP95MS)
		r.Cases = append(r.Cases, outcome)
		r.ThresholdMet = r.ThresholdMet && outcome.Passed
	}
}
