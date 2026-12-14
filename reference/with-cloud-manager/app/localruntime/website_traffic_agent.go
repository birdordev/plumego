package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
)

type websiteTrafficFeed struct {
	source   websiteTrafficSource
	sentAt   time.Time
	readable bool
}

func (a agent) publishWebsiteTraffic(ctx context.Context, feed *websiteTrafficFeed) error {
	source := feed.source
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
			return errors.Join(err, a.publishWebsiteTrafficHealth(ctx, token, feed, err == nil))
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
	return a.publishWebsiteTrafficHealth(ctx, token, feed, true)
}

func (a agent) publishWebsiteTrafficHealth(ctx context.Context, token string, feed *websiteTrafficFeed, readable bool) error {
	now := time.Now().UTC().Truncate(time.Microsecond)
	if feed.readable == readable && now.Sub(feed.sentAt) < 30*time.Second {
		return nil
	}
	raw, err := json.Marshal(WebsiteTrafficHealthInput{At: now, Format: feed.source.Format, Readable: &readable})
	if err != nil {
		return err
	}
	target := a.target.JoinPath("website-traffic", feed.source.Name, "health")
	if err := projecthttp.Run(ctx, projecthttp.Request{Target: target, Method: http.MethodPut, Status: http.StatusOK, Body: raw},
		token, nil, io.Discard, a.transport); err != nil {
		var status *projecthttp.StatusError
		if errors.As(err, &status) && status.Status == http.StatusNotFound {
			// 混合版本发布期间，旧 API 实例可能尚未提供健康上报。
			return errObservation
		}
		return err
	}
	feed.sentAt, feed.readable = now, readable
	return nil
}
