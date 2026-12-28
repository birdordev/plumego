package sharding

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/birdordev/plumego/x/data/internal/testx"
)

func queryRowError(err error) *sql.Row {
	return testx.QueryRowError(err)
}

// handleCrossShardQuery handles queries that span multiple shards
func (r *Router) handleCrossShardQuery(ctx context.Context, query string, args []any, parsed *ParsedSQL) (*sql.Rows, error) {
	r.recordCrossShardQuery()

	switch r.config.CrossShardPolicy {
	case CrossShardDeny:
		return nil, ErrCrossShardQuery

	case CrossShardFirst:
		return nil, ErrCrossShardQuery

	case CrossShardFirstSuccess:
		resolved := make([]*ResolvedShard, 0, len(r.shards))
		for i := range r.shards {
			resolved = append(resolved, &ResolvedShard{ShardIndex: i})
		}
		return r.queryResolvedShards(ctx, query, args, resolved, parsed)

	default:
		return nil, fmt.Errorf("unknown cross-shard policy: %v", r.config.CrossShardPolicy)
	}
}

func (r *Router) handleResolvedShardsQuery(ctx context.Context, query string, args []any, resolved []*ResolvedShard, parsed *ParsedSQL) (*sql.Rows, error) {
	r.recordCrossShardQuery()

	switch r.config.CrossShardPolicy {
	case CrossShardDeny:
		return nil, ErrCrossShardQuery
	case CrossShardFirst:
		if len(resolved) == 0 {
			return nil, ErrNoShards
		}
		return r.queryOneResolvedShard(ctx, query, args, resolved[0], parsed)
	case CrossShardFirstSuccess:
		return r.queryResolvedShards(ctx, query, args, resolved, parsed)
	default:
		return nil, fmt.Errorf("unknown cross-shard policy: %v", r.config.CrossShardPolicy)
	}
}

func (r *Router) queryRowResolvedShards(ctx context.Context, query string, args []any, resolved []*ResolvedShard, parsed *ParsedSQL) *sql.Row {
	r.recordCrossShardQuery()

	switch r.config.CrossShardPolicy {
	case CrossShardDeny:
		return queryRowError(ErrCrossShardQuery)
	case CrossShardFirst:
		if len(resolved) == 0 {
			return queryRowError(ErrNoShards)
		}
		return r.queryRowOneResolvedShard(ctx, query, args, resolved[0], parsed)
	case CrossShardFirstSuccess:
		return queryRowError(errors.New("sharding: QueryRowContext does not support CrossShardFirstSuccess"))
	default:
		return queryRowError(fmt.Errorf("unknown cross-shard policy: %v", r.config.CrossShardPolicy))
	}
}

func (r *Router) queryOneResolvedShard(ctx context.Context, query string, args []any, resolved *ResolvedShard, parsed *ParsedSQL) (*sql.Rows, error) {
	if resolved.ShardIndex < 0 || resolved.ShardIndex >= len(r.shards) {
		r.recordRoutingError()
		return nil, fmt.Errorf("%w: index %d", ErrShardNotFound, resolved.ShardIndex)
	}
	r.recordShardQuery(resolved.ShardIndex)
	rewrittenQuery, err := r.rewriter.rewriteParsed(query, resolved.ShardIndex, parsed)
	if err != nil {
		r.recordRoutingError()
		return nil, fmt.Errorf("failed to rewrite SQL: %w", err)
	}
	return r.shards[resolved.ShardIndex].QueryContext(ctx, rewrittenQuery, args...)
}

func (r *Router) queryRowOneResolvedShard(ctx context.Context, query string, args []any, resolved *ResolvedShard, parsed *ParsedSQL) *sql.Row {
	if resolved.ShardIndex < 0 || resolved.ShardIndex >= len(r.shards) {
		r.recordRoutingError()
		return queryRowError(fmt.Errorf("%w: index %d", ErrShardNotFound, resolved.ShardIndex))
	}
	r.recordShardQuery(resolved.ShardIndex)
	rewrittenQuery, err := r.rewriter.rewriteParsed(query, resolved.ShardIndex, parsed)
	if err != nil {
		r.recordRoutingError()
		return queryRowError(fmt.Errorf("failed to rewrite SQL: %w", err))
	}
	return r.shards[resolved.ShardIndex].QueryRowContext(ctx, rewrittenQuery, args...)
}

type crossShardQueryResult struct {
	rows *sql.Rows
	err  error
	slot int
}

// Launch at most one goroutine per available slot. A canceled request never
// has to wait for an uncooperative driver to return a late result.
func (r *Router) queryResolvedShards(ctx context.Context, query string, args []any, resolved []*ResolvedShard, parsed *ParsedSQL) (*sql.Rows, error) {
	for _, item := range resolved {
		if item == nil || item.ShardIndex < 0 || item.ShardIndex >= len(r.shards) {
			r.recordRoutingError()
			return nil, ErrShardNotFound
		}
	}
	limit := r.config.MaxParallelShardQueries
	if limit <= 0 || limit > len(resolved) {
		limit = len(resolved)
	}
	active := make(map[int]context.CancelFunc, limit)
	defer func() {
		for _, cancel := range active {
			cancel()
		}
	}()
	results := make(chan crossShardQueryResult)
	var failures []error
	next := 0
	for next < len(resolved) || len(active) > 0 {
		for next < len(resolved) && len(active) < limit {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			child, cancel := context.WithCancel(ctx)
			active[next] = cancel
			go r.queryCandidate(child, next, resolved[next].ShardIndex, query, args, parsed, results)
			next++
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case result := <-results:
			if err := ctx.Err(); err != nil {
				if result.rows != nil {
					_ = result.rows.Close()
				}
				return nil, err
			}
			if result.err == nil {
				// The caller owns these rows. Canceling this context here would
				// invalidate the result before the first Scan.
				delete(active, result.slot)
				return result.rows, nil
			}
			active[result.slot]()
			delete(active, result.slot)
			failures = append(failures, result.err)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(failures) == 0 {
		return nil, ErrAllShardsFailed
	}
	return nil, fmt.Errorf("%w: %w", ErrAllShardsFailed, errors.Join(failures...))
}

// The unbuffered send transfers ownership to exactly one receiver. Losing
// attempts keep responsibility for closing any rows returned by the driver.
func (r *Router) queryCandidate(ctx context.Context, slot, idx int, query string, args []any, parsed *ParsedSQL, results chan<- crossShardQueryResult) {
	rewritten, err := r.rewriter.rewriteParsed(query, idx, parsed)
	var rows *sql.Rows
	if err == nil {
		// Count every dispatched attempt. The cluster checks cancellation
		// before routing, even if a sibling won during SQL rewriting.
		r.recordShardExecution(idx)
		rows, err = r.shards[idx].QueryContext(ctx, rewritten, args...)
	}
	if err != nil {
		err = fmt.Errorf("shard %d: %w", idx, err)
	}
	if ctx.Err() == nil {
		select {
		case results <- crossShardQueryResult{rows: rows, err: err, slot: slot}:
			return
		case <-ctx.Done():
		}
	}
	if rows != nil {
		_ = rows.Close()
	}
}
