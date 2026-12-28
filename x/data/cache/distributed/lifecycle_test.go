package distributed_test

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/birdordev/plumego/store/cache"
	"github.com/birdordev/plumego/x/data/cache/distributed"
	"github.com/birdordev/plumego/x/data/cache/redis"
)

type requestKey struct{}

type blockingClient struct {
	redis.Client
	entered chan context.Context
	release chan struct{}
	calls   atomic.Int32
	closed  atomic.Bool
}

func (c *blockingClient) Get(ctx context.Context, key string) ([]byte, error) {
	c.calls.Add(1)
	c.entered <- ctx
	<-ctx.Done()
	<-c.release
	return nil, ctx.Err()
}

func (c *blockingClient) Close() error {
	c.closed.Store(true)
	return nil
}

func TestRequestToRedisCancellation(t *testing.T) {
	for _, source := range []string{"caller", "shutdown"} {
		t.Run(source, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				driver := &blockingClient{entered: make(chan context.Context, 1), release: make(chan struct{})}
				// Even a broad miss mapper must not conceal cancellation.
				adapter, err := redis.NewValidatedAdapterWithOptions(driver, redis.WithNotFound(func(error) bool { return true }))
				if err != nil {
					t.Fatal(err)
				}
				config := distributed.DefaultConfig()
				config.FailoverStrategy = distributed.FailoverRetry
				config.FailoverRetryBackoff = time.Hour
				dc, err := distributed.NewWithConfig([]distributed.CacheNode{distributed.NewNode("redis", adapter)}, config)
				if err != nil {
					t.Fatal(err)
				}

				parent, cancel := context.WithCancelCause(context.WithValue(t.Context(), requestKey{}, "trace"))
				defer cancel(nil)
				ctx, stop := context.WithTimeout(parent, time.Hour)
				defer stop()
				request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/items", nil)
				result := make(chan error, 1)
				go func() {
					_, err := dc.Get(request.Context(), "key")
					result <- err
				}()
				child := <-driver.entered
				deadline, _ := ctx.Deadline()
				if d, ok := child.Deadline(); !ok || !d.Equal(deadline) || child.Value(requestKey{}) != "trace" {
					t.Fatal("lost deadline or request metadata")
				}
				closed := make(chan error, 1)
				cause := errors.New("request ended")
				if source == "shutdown" {
					cause = distributed.ErrClosed
					go func() { closed <- dc.Close() }()
				} else {
					cancel(cause)
				}
				<-child.Done()
				synctest.Wait()
				if !errors.Is(context.Cause(child), cause) {
					t.Fatalf("cause: %v", context.Cause(child))
				}
				select {
				case <-closed:
					t.Fatal("returned before driver finished")
				default:
				}
				close(driver.release)
				if err := <-result; !errors.Is(err, context.Canceled) {
					t.Fatalf("lost cancellation: %v", err)
				}
				if source == "shutdown" {
					if err := <-closed; err != nil {
						t.Fatal(err)
					}
					if ctx.Err() != nil {
						t.Fatal("cache canceled caller context")
					}
				} else if err := dc.Close(); err != nil {
					t.Fatal(err)
				}
				if driver.calls.Load() != 1 || driver.closed.Load() {
					t.Fatal("retried request or closed borrowed driver")
				}
				if err := dc.Set(ctx, "late", nil, 0); !errors.Is(err, cache.ErrCacheClosed) || !errors.Is(err, distributed.ErrClosed) {
					t.Fatalf("closed error: %v", err)
				}
			})
		})
	}
}

func TestPreCanceledOperationsNeverReachNode(t *testing.T) {
	// Calling any promoted method on the nil backend would panic.
	driver := &blockingClient{}
	adapter, err := redis.NewValidatedAdapterWithOptions(driver)
	if err != nil {
		t.Fatal(err)
	}
	dc, err := distributed.NewWithConfig([]distributed.CacheNode{distributed.NewNode("node", adapter)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer dc.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, get := dc.Get(ctx, "k")
	_, exists := dc.Exists(ctx, "k")
	_, incr := dc.Incr(ctx, "k", 1)
	_, decr := dc.Decr(ctx, "k", 1)
	for _, err := range []error{get, exists, incr, decr, dc.Set(ctx, "k", nil, 0), dc.Delete(ctx, "k"), dc.Clear(ctx), dc.Append(ctx, "k", nil)} {
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("unexpected cancellation error: %v", err)
		}
	}
	if _, err := dc.Decr(t.Context(), "k", math.MinInt64); !errors.Is(err, cache.ErrNotInteger) {
		t.Fatalf("overflow: %v", err)
	}
}

func TestReplicationResourceLimits(t *testing.T) {
	for _, c := range []distributed.Config{
		{ReplicationFactor: 2, ReplicationMode: distributed.ReplicationAsync, AsyncReplicationQueueSize: math.MaxInt},
		{ReplicationFactor: 2, ReplicationMode: distributed.ReplicationAsync, AsyncReplicationMaxConcurrency: math.MaxInt},
		{ReplicationFactor: 1, VirtualNodes: math.MaxInt},
	} {
		if err := c.Validate(); !errors.Is(err, cache.ErrInvalidConfig) {
			t.Fatalf("validation: %v", err)
		}
		if dc, err := distributed.NewWithConfig(nil, &c); dc != nil || !errors.Is(err, cache.ErrInvalidConfig) {
			t.Fatalf("construction: %v", err)
		}
	}
}
