package localruntime

import (
	"context"
	"net/http"
	"net/url"

	"github.com/birdordev/plumego/contract"
	"github.com/birdordev/plumego/router"
)

const nativeReclaimsRoute = connectorRoute + "/native-lnmp-reclaims"
const nativeReclaimStatusRoute = operationItemRoute + "/native-lnmp-reclaim"
const nativeReclaimCancelRoute = nativeReclaimStatusRoute + "/cancellations"

func postNativeReclaimCancel(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key := router.Param(r, "operation")
	if !validLabel.MatchString(key) || r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input nativeReclaimCancelInput
	if err := decodeOperation(r, &input); err != nil {
		return nil, err
	}
	return store.requestNativeReclaimCancel(ctx, req.token, req.scope, req.id, key, input)
}

type nativeReclaimBatch struct {
	Items []nativeReclaimReport `json:"items"`
}

func listNativeReclaimWork(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	after := query.Get("after")
	if err != nil || r.ContentLength != 0 || len(query) > 1 || r.URL.RawQuery != "" &&
		(len(query["after"]) != 1 || !validLabel.MatchString(after)) {
		return nil, ErrInvalid
	}
	return store.nativeReclaimWork(ctx, req.token, req.scope, req.id, after)
}

func reportNativeReclaims(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	if r.URL.RawQuery != "" {
		return nil, ErrInvalid
	}
	var input nativeReclaimBatch
	if err := contract.DecodeUniqueJSONRequest(r, &input, contract.JSONRequestOptions{MaxBytes: 32 << 10}); err != nil {
		return nil, err
	}
	if err := store.publishNativeReclaims(ctx, req.token, req.scope, req.id, input.Items); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}

func getNativeReclaimStatus(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	key := router.Param(r, "operation")
	if !validLabel.MatchString(key) || r.URL.RawQuery != "" || r.ContentLength != 0 {
		return nil, ErrInvalid
	}
	return store.readNativeReclaimStatus(ctx, req.token, req.scope, req.id, key)
}
