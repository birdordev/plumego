package commands

import (
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"

	"with-cloud-manager/app/clients/projecthttp"
	operationhttp "with-cloud-manager/app/handlers/operations"
	"with-cloud-manager/internal/operations"
)

func planOperationReviewBatch(project *url.URL, command string, args []string) (projecthttp.Request, error) {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	key := flags.String("idempotency-key", "", "")
	if flags.Parse(args) != nil || flags.NArg() != 0 || !operations.ValidOperationIdempotencyKey(*key) {
		return projecthttp.Request{}, errors.New(operationsUsage)
	}
	target := project.JoinPath(operationhttp.OperationApprovalBatchesPath)
	if command == "get-review-batch-receipt" {
		return projecthttp.Request{Target: target.JoinPath(operationhttp.AdmissionReceiptPath), Method: http.MethodGet, Status: http.StatusOK, Key: *key}, nil
	}
	return projecthttp.Request{Target: target, Method: http.MethodPost, Status: http.StatusOK, Key: *key, InputLimit: operationhttp.BatchBodyLimit}, nil
}
