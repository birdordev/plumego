package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
)

func (a agent) publishWebsiteTraffic(ctx context.Context, source websiteTrafficSource) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	target := a.target.JoinPath("website-traffic", source.Name, "cursor")
	var response bytes.Buffer
	if err := projecthttp.Run(ctx, projecthttp.Request{Target: target, Method: http.MethodGet, Status: http.StatusOK},
		token, nil, &response, a.transport); err != nil {
		return err
	}
	var checkpoint WebsiteTrafficCheckpoint
	if json.Unmarshal(response.Bytes(), &checkpoint) != nil || checkpoint.Revision < 0 ||
		(checkpoint.Revision > 0 && (!validTrafficCursor(checkpoint.Cursor) || checkpoint.Format != source.Format)) {
		return errObservation
	}
	for range 8 {
		batch, changed, err := nextWebsiteTrafficBatch(source, checkpoint, time.Now())
		if err != nil || !changed {
			return err
		}
		raw, err := json.Marshal(batch)
		if err != nil {
			return err
		}
		response.Reset()
		if err := projecthttp.Run(ctx, projecthttp.Request{
			Target: target, Method: http.MethodPut, Status: http.StatusOK, Body: raw,
		}, token, nil, &response, a.transport); err != nil {
			return err
		}
		var received WebsiteTrafficCheckpoint
		if json.Unmarshal(response.Bytes(), &received) != nil || received.Revision != checkpoint.Revision+1 ||
			received.Cursor != batch.Cursor || received.Format != source.Format {
			return errObservation
		}
		checkpoint = received
	}
	return nil
}
