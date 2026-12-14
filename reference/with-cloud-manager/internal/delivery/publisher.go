package delivery

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/birdordev/plumego/x/messaging/webhook"

	"with-cloud-manager/internal/pgretry"
)

const sendTimeout = 8 * time.Second
const publisherQueryTimeout = 5 * time.Second
const maxDelay = 10 * time.Minute
const workersPerLane = 2

type PublisherLane string

const (
	PublisherLive     PublisherLane = "live"
	PublisherBackfill PublisherLane = "backfill"
)

func (lane PublisherLane) Valid() bool { return lane == PublisherLive || lane == PublisherBackfill }

type Publisher struct {
	store   Store
	client  http.Client
	sinks   map[string]Destination
	sinkIDs []string
}

func NewPublisher(ctx context.Context, store Store, destinations []Destination, client *http.Client) (*Publisher, error) {
	if len(destinations) == 0 {
		return nil, ErrBinding
	}
	if client == nil {
		client = webhook.NewHTTPClient(sendTimeout)
	}
	p := &Publisher{store: store, client: *client, sinks: make(map[string]Destination, len(destinations))}
	p.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for _, d := range destinations {
		if _, duplicate := p.sinks[d.id]; duplicate {
			return nil, ErrBinding
		}
		if err := store.checkBinding(ctx, d); err != nil {
			return nil, err
		}
		p.sinks[d.id] = d
		p.sinkIDs = append(p.sinkIDs, d.id)
	}
	return p, nil
}

func (p *Publisher) Run(ctx context.Context) error {
	return p.runWorkers(ctx, PublisherLive, PublisherBackfill)
}

// RunLane 为独立部署的发布器运行单类事件投递。
func (p *Publisher) RunLane(ctx context.Context, lane PublisherLane) error {
	if !lane.Valid() {
		return errors.New("invalid event publisher lane")
	}
	return p.runWorkers(ctx, lane)
}

func (p *Publisher) runWorkers(ctx context.Context, lanes ...PublisherLane) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	workerCount := len(lanes) * workersPerLane
	results := make(chan error, workerCount)
	for _, lane := range lanes {
		for range workersPerLane {
			go func() { results <- p.runWorker(ctx, lane) }()
		}
	}
	result := <-results
	cancel()
	for range workerCount - 1 {
		result = errors.Join(result, <-results)
	}
	return result
}

func (p *Publisher) runWorker(ctx context.Context, lane PublisherLane) error {
	retries := 0
	for ctx.Err() == nil {
		worked, err := p.step(ctx, lane)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			if !pgretry.Retryable(err) {
				return err
			}
			if retries == 0 {
				slog.WarnContext(ctx, "event publisher waiting for database recovery", "lane", string(lane))
			}
			retries = min(retries+1, 6)
			if !waitPublisher(ctx, publisherDatabaseDelay(retries, 250*time.Millisecond, 5*time.Second)) {
				break
			}
			continue
		}
		if retries != 0 {
			retries = 0
			slog.InfoContext(ctx, "event publisher database access recovered", "lane", string(lane))
		}
		if !worked && !waitPublisher(ctx, time.Second) {
			break
		}
	}
	return nil
}

func (p *Publisher) step(ctx context.Context, lane PublisherLane) (bool, error) {
	query, cancelQuery := context.WithTimeout(ctx, publisherQueryTimeout)
	c, err := p.store.claim(query, p.sinkIDs, lane)
	cancelQuery()
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	destination := p.sinks[c.sink]
	if !c.matches(destination) {
		return true, ErrBinding
	}
	if c.exhausted {
		return true, nil
	}
	if destination.tencentSMS != nil {
		return true, p.sendSMS(ctx, destination, c)
	}
	sendCtx, cancel := context.WithTimeout(ctx, sendTimeout)
	result := p.send(sendCtx, destination, c)
	cancel()
	return true, p.settleDelivery(ctx, c, result)
}

func (p *Publisher) send(ctx context.Context, d Destination, c claim) settlement {
	if d.mail != nil {
		return d.mail.send(ctx, c)
	}
	if d.dingTalk != nil {
		return d.dingTalk.send(ctx, &p.client, c)
	}
	if d.feishu != nil {
		return d.feishu.send(ctx, &p.client, c)
	}
	if d.wecomKey != "" {
		return d.sendWeCom(ctx, &p.client, c)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.endpoint, bytes.NewReader(c.body))
	if err != nil {
		return settlement{state: "failed", reason: "invalid_destination"}
	}
	stamped := strconv.FormatInt(time.Now().Unix(), 10)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Webhook-Id", d.id)
	req.Header.Set("X-Webhook-Event", c.eventType)
	req.Header.Set("X-Webhook-Delivery", c.id)
	req.Header.Set("X-Webhook-Timestamp", stamped)
	req.Header.Set("X-Webhook-Signature", "v1="+webhook.SignV1(d.secret, stamped, c.body))
	req.Header.Set("X-Webhook-Attempt", strconv.Itoa(c.attempts))
	resp, err := p.client.Do(req)
	if err != nil {
		return failedDelivery(0, err, "", c.attempts)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return settlement{state: "delivered", httpStatus: resp.StatusCode}
	}
	return failedDelivery(resp.StatusCode, nil, resp.Header.Get("Retry-After"), c.attempts)
}

func failedDelivery(status int, err error, retryAfter string, attempts int) settlement {
	if status != 0 && (status < 100 || status > 599) {
		return settlement{state: "failed", reason: "invalid_http_status"}
	}
	reason := webhook.GetRetryReason(status, err, true)
	if reason == "unknown" {
		reason = "receiver_rejected"
	}
	if !webhook.ShouldRetry(status, err, attempts, maxAttempts, true) {
		return settlement{state: "failed", reason: reason, httpStatus: status}
	}
	now := time.Now()
	backoff := webhook.NextBackoff(now, attempts, time.Second, 2*time.Minute).Sub(now)
	return settlement{state: "retry", reason: reason, httpStatus: status, retryDelay: min(maxDelay, max(backoff, retryInterval(retryAfter, now)))}
}

func retryInterval(value string, now time.Time) time.Duration {
	if seconds, err := strconv.ParseInt(value, 10, 32); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if until, err := http.ParseTime(value); err == nil {
		return max(0, until.Sub(now))
	}
	return 0
}
