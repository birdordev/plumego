package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/delivery"
)

func (a agent) pollNativeLNMPReclaims(ctx context.Context, after *string) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	target := a.target.JoinPath("native-lnmp-reclaims")
	list := *target
	if *after != "" {
		q := list.Query()
		q.Set("after", *after)
		list.RawQuery = q.Encode()
	}
	var body bytes.Buffer
	if err := projecthttp.Run(ctx, projecthttp.Request{Target: &list, Method: http.MethodGet, Status: http.StatusOK}, token, nil, &body, a.transport); err != nil {
		return err
	}
	var page nativeReclaimWorkPage
	if err := json.Unmarshal(body.Bytes(), &page); err != nil {
		return err
	}
	if len(page.Items) > nativeReclaimPageSize || page.Next != "" && (!validLabel.MatchString(page.Next) || page.Next == *after) {
		return errObservation
	}
	*after = page.Next
	reports := make([]nativeReclaimReport, 0, len(page.Items))
	var readErr error
	for _, item := range page.Items {
		if err := ctx.Err(); err != nil {
			return errors.Join(readErr, err)
		}
		for _, repository := range a.config.NativeLNMPReclaimRepositories {
			proof, err := delivery.ObserveNativeLNMPReclaim(ctx, repository, item.Point, item.Approval)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				readErr = errors.Join(readErr, fmt.Errorf("read reclaim operation %s: %w", item.Operation, err))
				continue
			}
			reports = append(reports, nativeReclaimReport{Operation: item.Operation, NativeLNMPReclaimObservation: proof})
			break
		}
	}
	if len(reports) == 0 {
		return readErr
	}
	raw, err := json.Marshal(nativeReclaimBatch{Items: reports})
	if err != nil {
		return errors.Join(readErr, err)
	}
	err = projecthttp.Run(ctx, projecthttp.Request{Target: target, Method: http.MethodPut, Body: raw, Status: http.StatusOK},
		token, nil, io.Discard, a.transport)
	return errors.Join(err, readErr)
}
