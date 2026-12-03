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
	"sync"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

const admissionReconcileWorkers = 4

var errAdmissionReconcileSource = errors.New("operation admission report does not match its original workload")

type admissionReconciliation struct {
	Version           int                          `json:"version"`
	Tenant            string                       `json:"tenant"`
	Project           string                       `json:"project"`
	APIBase           string                       `json:"api_base"`
	ExpectedRevision  string                       `json:"expected_api_revision,omitempty"`
	ManifestSHA256    string                       `json:"manifest_sha256"`
	ClientSHA256      string                       `json:"client_report_sha256"`
	SourceInterrupted bool                         `json:"source_interrupted"`
	StartedAt         time.Time                    `json:"started_at"`
	FinishedAt        time.Time                    `json:"finished_at"`
	Findings          []admissionReconciliationRow `json:"findings"`
	Unresolved        int                          `json:"unresolved"`
}

type admissionReconciliationRow struct {
	Index      int                         `json:"index"`
	Case       string                      `json:"case"`
	Original   string                      `json:"original_state"`
	State      string                      `json:"state"`
	BatchID    string                      `json:"batch_id,omitempty"`
	Operations []operationAdmissionReceipt `json:"operations,omitempty"`
}

func runAdmissionReconciliation(ctx context.Context, base *url.URL, args []string, token string,
	input io.Reader, output io.Writer, transport http.RoundTripper,
) error {
	usage := errors.New(operationsUsage)
	if len(args) < 2 || !models.ValidRequestSegment(args[0]) || !models.ValidRequestSegment(args[1]) {
		return usage
	}
	flags := flag.NewFlagSet("operations reconcile-admission", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	workload := flags.String("workload", "", "")
	revision := flags.String("api-revision", "", "")
	if flags.Parse(args[2:]) != nil || flags.NArg() != 0 || *workload == "" || (*revision != "" && !models.ValidBuildRevision(*revision)) {
		return usage
	}
	if !projecthttp.ValidToken(token) {
		return errors.New("a valid CLOUD_MANAGER_API_TOKEN is required")
	}
	workloadFile, err := readReleaseFile(*workload, maxOperationAdmissionManifest)
	if err != nil {
		return err
	}
	m, digest, err := readOperationAdmissionManifest(bytes.NewReader(workloadFile), base, args[0], args[1])
	if err != nil {
		return err
	}
	started := time.Now().UTC()
	client, clientDigest, err := readClientAdmissionReport(input, started)
	if err != nil {
		return err
	}
	known, rows, err := planAdmissionReconciliation(base, m, digest, client, started)
	if err != nil {
		return err
	}
	if *revision != "" {
		if transport == nil {
			transport = http.DefaultTransport
		}
		transport = &releaseRevisionTransport{next: transport, expected: *revision}
	}
	jobs := make(chan int, len(rows))
	for index, row := range rows {
		if row.Original != "duplicate_receipt" {
			jobs <- index
		}
	}
	close(jobs)
	var workers sync.WaitGroup
	for range min(admissionReconcileWorkers, len(jobs)) {
		workers.Go(func() {
			for index := range jobs {
				row := &rows[index]
				reconcileAdmissionRow(ctx, base, token, transport, client, m.Requests[row.Index-1], row)
			}
		})
	}
	workers.Wait()
	result := admissionReconciliation{Version: 1, Tenant: client.Tenant, Project: client.Project, APIBase: base.String(),
		ExpectedRevision: *revision, ManifestSHA256: digest, ClientSHA256: clientDigest, SourceInterrupted: client.Interrupted,
		StartedAt: started, FinishedAt: time.Now().UTC(), Findings: rows}
	result.Unresolved = flagDuplicateReconciledAdmissions(rows, known)
	if err := json.NewEncoder(output).Encode(result); err != nil {
		return err
	}
	if result.Unresolved != 0 {
		return errors.Join(ctx.Err(), errors.New("operation admission reconciliation has unresolved requests"))
	}
	return ctx.Err()
}

type reconciliationIdentity struct {
	batch bool
	id    string
}

func planAdmissionReconciliation(base *url.URL, m operationAdmissionManifest, digest string, client operationAdmissionReport,
	started time.Time,
) (map[reconciliationIdentity]int, []admissionReconciliationRow, error) {
	until := m.StartAt.Add(time.Duration(m.DurationSeconds) * time.Second)
	if client.Tenant != m.Tenant || client.Project != m.Project || client.ManifestSHA256 != digest ||
		!matchesCapacityBase(client.APIBase, base) || client.APIRevision != m.APIRevision || !client.From.Equal(m.StartAt) ||
		!client.Until.Equal(until) || client.Rate != m.Rate || client.Workers != m.Workers || client.FinishedAt.After(started) ||
		len(client.Samples) != len(m.Requests) {
		return nil, nil, errAdmissionReconcileSource
	}
	if _, _, err := planOperationAdmission(m, base, m.StartAt, until); err != nil {
		return nil, nil, err
	}
	known := make(map[reconciliationIdentity]int)
	rows := make([]admissionReconciliationRow, 0)
	for index, sample := range client.Samples {
		request := m.Requests[index]
		if _, ok := observedAdmissionResponse(client, index, sample); !ok || sample.Case != request.Case ||
			!operations.ValidOperationIdempotencyKey(request.Key) {
			return nil, nil, errAdmissionReconcileSource
		}
		if sample.SentAt != nil && sample.SentAt.Before(client.From.Add(time.Duration(index)*time.Second/time.Duration(m.Rate))) {
			return nil, nil, errAdmissionReconcileSource
		}
		switch sample.State {
		case "accepted", "duplicate_receipt":
			if !recordAdmissionClientIdentities(known, request, sample) {
				return nil, nil, errAdmissionReconcileSource
			}
		case "unknown", "invalid_receipt":
			rows = append(rows, admissionReconciliationRow{Index: sample.Index, Case: sample.Case, Original: sample.State})
		}
		if sample.State == "duplicate_receipt" {
			rows = append(rows, admissionReconciliationRow{Index: sample.Index, Case: sample.Case, Original: sample.State, State: "duplicate_receipt"})
		}
	}
	return known, rows, nil
}

func recordAdmissionClientIdentities(known map[reconciliationIdentity]int, request operationAdmissionRequest, sample operationAdmissionSample) bool {
	if len(sample.OperationIDs) != len(request.Expected) || (sample.BatchID != "") != (request.Command == "submit-batch") {
		return false
	}
	duplicate := false
	remember := func(id reconciliationIdentity) {
		_, exists := known[id]
		duplicate = duplicate || exists
		known[id] = -1
	}
	if sample.BatchID != "" {
		remember(reconciliationIdentity{batch: true, id: sample.BatchID})
	}
	for _, id := range sample.OperationIDs {
		if !models.ValidRequestSegment(id) {
			return false
		}
		remember(reconciliationIdentity{id: id})
	}
	return duplicate == (sample.State == "duplicate_receipt")
}

func reconcileAdmissionRow(ctx context.Context, base *url.URL, token string, transport http.RoundTripper,
	client operationAdmissionReport, request operationAdmissionRequest, row *admissionReconciliationRow,
) {
	command := "get-receipt"
	if request.Command == "submit-batch" {
		command = "get-batch-receipt"
	}
	read := func(args ...string) ([]byte, error) {
		plan, err := PlanOperationRequest(base, args)
		if err != nil {
			return nil, err
		}
		var output bytes.Buffer
		err = projecthttp.Run(ctx, plan, token, nil, &output, transport)
		return output.Bytes(), err
	}
	data, err := read(command, client.Tenant, client.Project, "--idempotency-key", request.Key)
	if err != nil {
		row.State = "read_unverified"
		var status *projecthttp.StatusError
		if errors.As(err, &status) && status.Status == http.StatusNotFound {
			row.State = "not_visible"
		}
		return
	}
	var receipt operations.AdmissionReceipt
	if command == "get-receipt" {
		if json.Unmarshal(data, &receipt) != nil || !models.ValidRequestSegment(receipt.ID) || receipt.CreatedAt.IsZero() {
			row.State = "receipt_mismatch"
			return
		}
		data, err = read("get", client.Tenant, client.Project, receipt.ID)
		if err != nil {
			row.State = "read_unverified"
			return
		}
	}
	batch, received, valid := readAdmissionReceipt(data, request, client.From, client.Until)
	if !valid || (receipt.ID != "" && (received[0].ID != receipt.ID || !received[0].CreatedAt.Equal(receipt.CreatedAt))) {
		row.State = "receipt_mismatch"
		return
	}
	for _, op := range received {
		if op.Status == "" {
			row.State = "receipt_mismatch"
			return
		}
	}
	row.State, row.BatchID, row.Operations = "committed_visible", batch, received
}

func flagDuplicateReconciledAdmissions(rows []admissionReconciliationRow, known map[reconciliationIdentity]int) int {
	for index := range rows {
		row := &rows[index]
		if row.State != "committed_visible" {
			continue
		}
		check := func(id reconciliationIdentity) {
			if previous, found := known[id]; found {
				row.State = "duplicate_identity"
				if previous >= 0 {
					rows[previous].State = "duplicate_identity"
				}
			} else {
				known[id] = index
			}
		}
		if row.BatchID != "" {
			check(reconciliationIdentity{batch: true, id: row.BatchID})
		}
		for _, op := range row.Operations {
			check(reconciliationIdentity{id: op.ID})
		}
	}
	var unresolved int
	for index := range rows {
		if rows[index].State != "committed_visible" {
			rows[index].BatchID, rows[index].Operations = "", nil
			unresolved++
		}
	}
	return unresolved
}
