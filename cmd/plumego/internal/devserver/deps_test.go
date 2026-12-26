package devserver

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestDependencyDiagnosticBufferBoundsOutput(t *testing.T) {
	buf := newDependencyDiagnosticBuffer(8)
	n, err := buf.Write([]byte("1234567890"))
	if err != nil || n != 10 {
		t.Fatalf("write n=%d err=%v", n, err)
	}

	out := buf.String()
	if !strings.HasPrefix(out, "12345678") {
		t.Fatalf("expected retained prefix, got %q", out)
	}
	if !strings.Contains(out, "dependency diagnostic output truncated after 8 bytes") ||
		!strings.Contains(out, "2 bytes omitted") {
		t.Fatalf("expected truncation marker, got %q", out)
	}
}

func TestDepsCacheCoalescesConcurrentMisses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := newDepsCache()
		var calls atomic.Int32
		release := make(chan struct{})
		cache.build = func(ctx context.Context, dir string) (*DependencyGraph, error) {
			calls.Add(1)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return &DependencyGraph{
				GeneratedAt: time.Now(),
				Summary: DepSummary{
					MainModule: "example.com/app",
				},
			}, nil
		}

		const workers = 8
		start := make(chan struct{})
		errs := make(chan error, workers)
		graphs := make(chan *DependencyGraph, workers)
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				graph, err := cache.Get(context.Background(), ".", false)
				if err != nil {
					errs <- err
					return
				}
				graphs <- graph
			}()
		}

		close(start)
		synctest.Wait()
		if got := calls.Load(); got != 1 {
			t.Errorf("build calls before release = %d, want 1", got)
		}
		close(release)
		wg.Wait()
		close(errs)
		close(graphs)

		for err := range errs {
			t.Fatalf("Get returned error: %v", err)
		}
		var first *DependencyGraph
		count := 0
		for graph := range graphs {
			if graph == nil {
				t.Fatal("expected graph, got nil")
			}
			if first == nil {
				first = graph
			} else if graph != first {
				t.Fatal("concurrent cache miss did not share in-flight graph result")
			}
			count++
		}
		if count != workers {
			t.Fatalf("graph count = %d, want %d", count, workers)
		}
		if got := calls.Load(); got != 1 {
			t.Fatalf("build calls = %d, want 1", got)
		}
	})
}

func TestDependencyGraphFilteringPreservesSourceAndCounts(t *testing.T) {
	nodes := dependencyNodes("app", map[string]goModule{
		"a": {Path: "a", Indirect: true}, "b": {Path: "b", Replace: &goModule{Path: "local", Version: "v1.0.0"}},
	}, map[string]int{"a": 2, "b": 2, "app": 1}, 3)
	edges := dependencyEdges([]pkgInfo{{module: "app", imports: []string{"a/x", "a/y", "b/z", "fmt", "app/self"}}}, map[string]string{"a/x": "a", "a/y": "a", "b/z": "b", "app/self": "app"})
	g := &DependencyGraph{Nodes: nodes, Edges: edges}
	g.summarize("app")
	if g.Summary != (DepSummary{MainModule: "app", TotalModules: 4, DirectModules: 2, IndirectModules: 1, TotalPackages: 8, StdlibPackages: 3, TotalEdges: 3}) || nodes[2].Replace != "local@v1.0.0" {
		t.Fatalf("full graph: %+v", g)
	}
	view := filterDependencyGraph(g, false, 2)
	if len(view.Nodes) != 2 || view.Nodes[0].ID != "a" || view.Nodes[1].ID != "app" || len(view.Edges) != 1 || view.Edges[0].Count != 2 || view.Summary.TotalPackages != 3 || view.Summary.StdlibPackages != 0 {
		t.Fatalf("filtered graph: %+v", view)
	}
	withStd := filterDependencyGraph(g, true, 1)
	if len(withStd.Nodes) != 2 || withStd.Summary.StdlibPackages != 3 || len(g.Nodes) != 4 || len(g.Edges) != 3 {
		t.Fatalf("required nodes: %+v", withStd)
	}
}
