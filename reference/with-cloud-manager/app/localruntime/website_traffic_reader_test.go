//go:build linux || darwin

package localruntime

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func trafficTestLine(now time.Time, uri string) string {
	return fmt.Sprintf(`{"at":"%d","status":"200","duration":"0.042","in":"128","out":"512","method":"GET","uri":%q,"content_type":"text/html; charset=utf-8"}`+"\n", now.Unix(), uri)
}

func trafficTestWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func trafficTestAppend(t *testing.T, path, content string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteString(content)
	if closeErr := file.Close(); err != nil || closeErr != nil {
		t.Fatalf("write error %v, close error %v", err, closeErr)
	}
}

func trafficTestRead(t *testing.T, source websiteTrafficSource, previous WebsiteTrafficCheckpoint, now time.Time, wantChanged bool) (WebsiteTrafficBatch, WebsiteTrafficCheckpoint) {
	t.Helper()
	batch, changed, err := nextWebsiteTrafficBatch(source, previous, now)
	if err != nil || changed != wantChanged {
		t.Fatalf("changed=%v want=%v, %v", changed, wantChanged, err)
	}
	if !changed {
		return batch, previous
	}
	if !batch.valid(now) {
		t.Fatalf("invalid batch: %+v", batch)
	}
	return batch, WebsiteTrafficCheckpoint{Revision: previous.Revision + 1, Format: source.Format, Cursor: batch.Cursor}
}

func TestWebsiteTrafficResumesRotationAndDetectsRewrite(t *testing.T) {
	now := time.Now()
	line := trafficTestLine(now, "/docs/one?private_query=secret")
	source := websiteTrafficSource{Name: "site", Format: "nginx", Path: filepath.Join(t.TempDir(), "access.jsonl"),
		Routes: map[string]string{"/docs": "docs", "/docs/two": "faq", "/": "root"}}
	trafficTestWrite(t, source.Path, line+trafficTestLine(now, "/readyz"))
	batch, checkpoint := trafficTestRead(t, source, WebsiteTrafficCheckpoint{}, now, true)
	if len(batch.Buckets) != 1 || batch.Buckets[0].Route != "docs" || batch.Buckets[0].PageViews != 1 {
		t.Fatalf("unexpected first batch: %+v", batch)
	}
	raw, err := json.Marshal(batch)
	if err != nil || strings.Contains(string(raw), "private_query") || strings.Contains(string(raw), "/docs/one") {
		t.Fatalf("unexpected report: %s %v", raw, err)
	}
	next := trafficTestLine(now, "/docs/two")
	trafficTestAppend(t, source.Path, next[:len(next)-3])
	trafficTestRead(t, source, checkpoint, now, false)
	trafficTestAppend(t, source.Path, next[len(next)-3:])
	batch, checkpoint = trafficTestRead(t, source, checkpoint, now, true)
	if len(batch.Buckets) != 1 || batch.Buckets[0].Route != "faq" {
		t.Fatalf("partial line committed incorrectly: %+v", batch)
	}

	rotated := source.Path + ".1"
	if err := os.Rename(source.Path, rotated); err != nil {
		t.Fatal(err)
	}
	trafficTestWrite(t, source.Path, trafficTestLine(now, "/new"))
	trafficTestAppend(t, rotated, trafficTestLine(now, "/docs/late"))
	batch, checkpoint = trafficTestRead(t, source, checkpoint, now, true)
	if len(batch.Buckets) != 1 || batch.Buckets[0].Route != "docs" || batch.Gap {
		t.Fatalf("late rotated record lost: %+v", batch)
	}
	trafficTestRead(t, source, checkpoint, now, false)
	batch, checkpoint = trafficTestRead(t, source, checkpoint, now.Add(trafficRotateGrace+time.Second), true)
	if len(batch.Buckets) != 1 || batch.Buckets[0].Route != "root" || batch.Gap {
		t.Fatalf("new file missed: %+v", batch)
	}
	trafficTestWrite(t, source.Path, trafficTestLine(now, "/docs/rewritten"))
	batch, _ = trafficTestRead(t, source, checkpoint, now, true)
	if !batch.Gap || len(batch.Buckets) != 1 || batch.Buckets[0].Route != "docs" {
		t.Fatalf("rewrite undetected: %+v", batch)
	}
}

func TestWebsiteTrafficUnreadableAfterDrainingRotatedFile(t *testing.T) {
	now := time.Now()
	source := websiteTrafficSource{Name: "site", Format: "nginx", Path: filepath.Join(t.TempDir(), "access.jsonl")}
	trafficTestWrite(t, source.Path+".1", trafficTestLine(now, "/"))
	_, checkpoint := trafficTestRead(t, source, WebsiteTrafficCheckpoint{}, now, true)
	if _, changed, err := nextWebsiteTrafficBatch(source, checkpoint, now); err == nil || changed {
		t.Fatalf("missing active log: changed=%t err=%v", changed, err)
	}
	trafficTestWrite(t, source.Path, "")
	_, checkpoint = trafficTestRead(t, source, checkpoint, now.Add(trafficRotateGrace+time.Second), true)
	trafficTestRead(t, source, checkpoint, now.Add(trafficRotateGrace+time.Second), false)
}

func TestWebsiteTrafficOversizeAndPrivateFiles(t *testing.T) {
	now := time.Now()
	source := websiteTrafficSource{Name: "site", Format: "nginx", Path: filepath.Join(t.TempDir(), "access.jsonl")}
	trafficTestWrite(t, source.Path, strings.Repeat("x", maxTrafficScan+16))
	batch, checkpoint := trafficTestRead(t, source, WebsiteTrafficCheckpoint{}, now, true)
	if batch.Dropped != 1 || !checkpoint.Cursor.Skip {
		t.Fatalf("oversize record was not marked: %+v", batch)
	}
	trafficTestAppend(t, source.Path, "\n"+trafficTestLine(now, "/"))
	batch, checkpoint = trafficTestRead(t, source, checkpoint, now, true)
	if batch.Dropped != 0 || checkpoint.Cursor.Skip || len(batch.Buckets) != 1 || batch.Buckets[0].Requests != 1 {
		t.Fatalf("did not resume after oversized line: %+v", batch)
	}
	if err := os.Chmod(source.Path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := nextWebsiteTrafficBatch(source, checkpoint, now); err == nil {
		t.Fatal("public log accepted")
	}
}

func TestWebsiteTrafficNativeLogAcceptance(t *testing.T) {
	directory := os.Getenv("CMP_TEST_WEBSITE_TRAFFIC_LOG_DIR")
	if directory == "" {
		t.Skip("requires access logs from disposable Nginx and Caddy")
	}
	for _, format := range []string{"nginx", "caddy"} {
		t.Run(format, func(t *testing.T) {
			path := filepath.Join(directory, format+".jsonl")
			source := websiteTrafficSource{Name: format, Path: path, Format: format,
				Routes: map[string]string{"/docs": "docs", "/broken": "errors"}}
			batch, checkpoint := trafficTestRead(t, source, WebsiteTrafficCheckpoint{}, time.Now(), true)
			var summary WebsiteTrafficCounts
			for _, bucket := range batch.Buckets {
				summary.add(bucket.WebsiteTrafficCounts)
			}
			if summary.Requests != 2 || summary.PageViews != 1 || summary.ServerErrors != 1 || summary.BytesOut == 0 ||
				batch.Dropped != 0 || batch.Gap || len(batch.Buckets) != 2 {
				t.Fatalf("unexpected live %s counters: %+v, %+v", format, summary, batch)
			}
			trafficTestRead(t, source, checkpoint, time.Now(), false)
			raw, err := json.Marshal(batch)
			if err != nil {
				t.Fatal(err)
			}
			trafficTestWrite(t, filepath.Join(directory, format+".batch.json"), string(raw))
		})
	}
}

func TestTrafficAnchorDistinguishesTruncationFromReadFailure(t *testing.T) {
	cursor := WebsiteTrafficCursor{Offset: 10, Anchor: strings.Repeat("a", 64)}
	if matches, err := trafficAnchorMatches(strings.NewReader("short"), cursor); err != nil || matches {
		t.Fatalf("truncated cursor: matched=%v err=%v", matches, err)
	}
	file, err := os.CreateTemp(t.TempDir(), "log")
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if matches, err := trafficAnchorMatches(file, cursor); !errors.Is(err, os.ErrClosed) || matches {
		t.Fatalf("read failure was treated as a log rewrite: matched=%v err=%v", matches, err)
	}
}

func TestTrafficReplaysRewrittenRotatedLogBeforeActive(t *testing.T) {
	now := time.Now()
	source := websiteTrafficSource{Name: "site", Format: "nginx", Path: filepath.Join(t.TempDir(), "access.jsonl"), Routes: map[string]string{"/first": "first", "/other": "other", "/new": "new"}}
	trafficTestWrite(t, source.Path, trafficTestLine(now, "/first"))
	_, checkpoint := trafficTestRead(t, source, WebsiteTrafficCheckpoint{}, now, true)
	if err := os.Rename(source.Path, source.Path+".1"); err != nil {
		t.Fatal(err)
	}
	trafficTestWrite(t, source.Path+".1", trafficTestLine(now, "/other"))
	trafficTestWrite(t, source.Path, trafficTestLine(now, "/new"))
	later := now.Add(trafficRotateGrace + time.Second)
	batch, checkpoint := trafficTestRead(t, source, checkpoint, later, true)
	if !batch.Gap || len(batch.Buckets) != 1 || batch.Buckets[0].Route != "other" {
		t.Fatalf("lost rewritten log: %+v", batch)
	}
	batch, checkpoint = trafficTestRead(t, source, checkpoint, later, true)
	if batch.Gap || len(batch.Buckets) != 1 || batch.Buckets[0].Route != "new" {
		t.Fatalf("lost active log: %+v", batch)
	}
	trafficTestRead(t, source, checkpoint, later, false)
}
