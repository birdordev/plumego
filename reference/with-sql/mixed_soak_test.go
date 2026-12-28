package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

var mixedDuration = flag.Duration("mixed-duration", 0, "minimum HTTP and SQLite workload duration")

// TestMixedSoak runs a small smoke sample by default. The long run uses the
// same handlers, on-disk schema and outbox delivery path as the application.
func TestMixedSoak(t *testing.T) {
	if *mixedDuration < 0 {
		t.Fatal("negative mixed duration")
	}
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "mixed.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	db.SetMaxOpenConns(1)
	repo := repository{db: db}
	if err := repo.migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	app, err := newApp("127.0.0.1:0", "mixed-test", repo)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(app)
	defer server.Close()
	client := server.Client()
	client.Timeout = 5 * time.Second
	defer client.CloseIdleConnections()

	run := func(batch int) {
		t.Helper()
		results := make(chan error, mixedClients)
		for i := range mixedClients {
			go func() { results <- exerciseItem(t.Context(), client, server.URL, strconv.Itoa(batch*mixedClients+i)) }()
		}
		for range mixedClients {
			if err := <-results; err != nil {
				t.Error(err)
			}
		}
		if t.Failed() {
			t.FailNow()
		}
		if err := deliverOutboxBatch(t.Context(), repo); err != nil {
			t.Fatal(err)
		}
	}
	run(0)
	baseHeap, baseG := mixedResources()
	start := time.Now()
	next := start.Add(30 * time.Second)
	pace := time.NewTicker(time.Second)
	defer pace.Stop()
	for batch := 1; ; batch++ {
		run(batch)
		done := time.Since(start) >= *mixedDuration
		if done || !time.Now().Before(next) {
			checkMixedState(t, db, (batch+1)*mixedClients)
			heap, g := mixedResources()
			t.Logf("elapsed=%s requests=%d heap_bytes=%d baseline_bytes=%d goroutines=%d baseline_goroutines=%d", time.Since(start).Round(time.Millisecond), (batch+1)*mixedClients*3, heap, baseHeap, g, baseG)
			if heap > baseHeap+8<<20 || g > baseG+8 {
				t.Fatal("mixed workload retention budget exceeded")
			}
			if done {
				return
			}
			next = time.Now().Add(30 * time.Second)
		}
		<-pace.C
	}
}

const mixedClients = 4

func mixedResources() (uint64, int) {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc, runtime.NumGoroutine()
}

func checkMixedState(t *testing.T, db *sql.DB, want int) {
	t.Helper()
	var items, receipts, pending, delivered, distinct int
	err := db.QueryRowContext(t.Context(), `SELECT
  (SELECT count(*) FROM items), (SELECT count(*) FROM create_receipts),
  (SELECT count(*) FROM outbox), count(*), count(DISTINCT item_id) FROM delivered_events`).Scan(&items, &receipts, &pending, &delivered, &distinct)
	if err != nil {
		t.Fatal(err)
	}
	if items != want || receipts != want || pending != 0 || delivered != want || distinct != want {
		t.Fatalf("want %d items, receipts and unique deliveries, got %d/%d/%d (%d unique), pending=%d", want, items, receipts, delivered, distinct, pending)
	}
	if db.Stats().InUse != 0 {
		t.Fatal("SQL connection retained between batches")
	}
}

func exerciseItem(ctx context.Context, client *http.Client, base, key string) error {
	name := "item-" + key
	var location string
	for i := range 3 {
		method, path, body, status := "POST", "/items", `{"name":"`+name+`"}`, http.StatusCreated
		if i == 2 {
			method, path, body, status = "GET", location, "", http.StatusOK
		}
		req, err := http.NewRequestWithContext(ctx, method, base+path, strings.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer mixed-test")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "mixed-"+key)
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 8192))
		closeErr := resp.Body.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		var result struct{ Data item }
		if resp.StatusCode != status || json.Unmarshal(data, &result) != nil || result.Data.Name != name || result.Data.ID <= 0 {
			return fmt.Errorf("unexpected %s response at step %d (status %d)", method, i, resp.StatusCode)
		}
		if i == 0 {
			location = resp.Header.Get("Location")
		}
		if location != "/items/"+strconv.FormatInt(result.Data.ID, 10) || (resp.Header.Get("Idempotency-Replayed") == "true") != (i == 1) {
			return fmt.Errorf("inconsistent item or replay at step %d", i)
		}
	}
	return nil
}
