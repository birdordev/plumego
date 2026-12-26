package pubsub

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type replayMessagePayload struct {
	Seq int
}

func TestReplayStore_Basic(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ps := New()
		defer ps.Close()

		dir := t.TempDir()
		config := DefaultReplayConfig()
		config.ArchiveDir = dir
		config.ArchiveEnabled = false // Disable archiving for this test

		rs, err := NewReplayStore(ps, config)
		if err != nil {
			t.Fatalf("Failed to create replay store: %v", err)
		}
		defer rs.Close()

		// Wait for subscription to be ready
		synctest.Wait()

		// Publish some messages
		for i := 0; i < 5; i++ {
			msg := Message{Data: replayMessagePayload{Seq: i}}
			_ = ps.Publish("test.replay", msg)
		}

		synctest.Wait()

		// Query all messages
		results, err := rs.Query(ReplayQuery{})
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}

		if len(results) != 5 {
			t.Errorf("Expected 5 messages, got %d", len(results))
		}

		// Check stats
		stats := rs.Stats()
		if stats.TotalMessages.Load() != 5 {
			t.Errorf("Expected 5 total messages, got %d", stats.TotalMessages.Load())
		}
	})
}

func TestReplayStore_TimeRangeQuery(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ps := New()
		defer ps.Close()

		dir := t.TempDir()
		config := DefaultReplayConfig()
		config.ArchiveDir = dir
		config.ArchiveEnabled = false

		rs, err := NewReplayStore(ps, config)
		if err != nil {
			t.Fatalf("Failed to create replay store: %v", err)
		}
		defer rs.Close()

		// Wait for subscription to be ready
		synctest.Wait()

		// Publish messages over time
		for i := 0; i < 3; i++ {
			msg := Message{Data: i}
			_ = ps.Publish("test.time", msg)
			time.Sleep(50 * time.Millisecond)
		}

		for i := 3; i < 6; i++ {
			msg := Message{Data: i}
			_ = ps.Publish("test.time", msg)
			time.Sleep(50 * time.Millisecond)
		}

		synctest.Wait()

		all, err := rs.Query(ReplayQuery{Ascending: true})
		if err != nil {
			t.Fatalf("Query all failed: %v", err)
		}
		if len(all) != 6 {
			t.Fatalf("Expected 6 messages, got %d", len(all))
		}

		// Query first half
		results, err := rs.Query(ReplayQuery{
			StartTime: all[0].Timestamp,
			EndTime:   all[2].Timestamp,
		})
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}

		if len(results) != 3 {
			t.Errorf("Expected 3 messages in first half, got %d", len(results))
		}

		// Query second half
		results, err = rs.Query(ReplayQuery{
			StartTime: all[3].Timestamp,
			EndTime:   all[5].Timestamp,
		})
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}

		if len(results) != 3 {
			t.Errorf("Expected 3 messages in second half, got %d", len(results))
		}
	})
}

func TestReplayStore_TopicFilter(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ps := New()
		defer ps.Close()

		dir := t.TempDir()
		config := DefaultReplayConfig()
		config.ArchiveDir = dir
		config.ArchiveEnabled = false

		rs, err := NewReplayStore(ps, config)
		if err != nil {
			t.Fatalf("Failed to create replay store: %v", err)
		}
		defer rs.Close()

		// Wait for subscription to be ready
		synctest.Wait()

		// Publish to different topics
		for i := 0; i < 3; i++ {
			_ = ps.Publish("topic.a", Message{Data: i})
		}
		for i := 0; i < 2; i++ {
			_ = ps.Publish("topic.b", Message{Data: i})
		}

		synctest.Wait()

		// Query topic.a only
		results, err := rs.Query(ReplayQuery{
			Topics: []string{"topic.a"},
		})
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}

		if len(results) != 3 {
			t.Errorf("Expected 3 messages for topic.a, got %d", len(results))
		}

		// Verify all results are from topic.a
		for _, msg := range results {
			if msg.Topic != "topic.a" {
				t.Errorf("Expected topic.a, got %s", msg.Topic)
			}
		}
	})
}

func TestReplayStore_MessageIDQuery(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ps := New()
		defer ps.Close()

		dir := t.TempDir()
		config := DefaultReplayConfig()
		config.ArchiveDir = dir
		config.ArchiveEnabled = false

		rs, err := NewReplayStore(ps, config)
		if err != nil {
			t.Fatalf("Failed to create replay store: %v", err)
		}
		defer rs.Close()

		// Wait for subscription to be ready
		synctest.Wait()

		// Publish messages and collect IDs
		ids := make([]string, 0)
		for i := 0; i < 5; i++ {
			msg := Message{Data: i}
			_ = ps.Publish("test.id", msg)
			time.Sleep(10 * time.Millisecond)
		}

		synctest.Wait()

		// Get all messages to retrieve IDs
		all, _ := rs.Query(ReplayQuery{})
		if len(all) >= 2 {
			ids = append(ids, all[0].ID, all[1].ID)
		}

		// Query specific IDs
		results, err := rs.Query(ReplayQuery{
			MessageIDs: ids,
		})
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}

		if len(results) != len(ids) {
			t.Errorf("Expected %d messages, got %d", len(ids), len(results))
		}

		// Verify IDs match
		foundIDs := make(map[string]bool)
		for _, msg := range results {
			foundIDs[msg.ID] = true
		}

		for _, id := range ids {
			if !foundIDs[id] {
				t.Errorf("Expected to find message ID %s", id)
			}
		}
	})
}

func TestReplayStore_GetByID(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ps := New()
		defer ps.Close()

		dir := t.TempDir()
		config := DefaultReplayConfig()
		config.ArchiveDir = dir
		config.ArchiveEnabled = false

		rs, err := NewReplayStore(ps, config)
		if err != nil {
			t.Fatalf("Failed to create replay store: %v", err)
		}
		defer rs.Close()

		// Wait for subscription to be ready
		synctest.Wait()

		// Publish a message
		_ = ps.Publish("test.getid", Message{Data: "test"})

		synctest.Wait()

		// Get all messages to find an ID
		all, _ := rs.Query(ReplayQuery{})
		if len(all) == 0 {
			t.Fatal("No messages stored")
		}

		msgID := all[0].ID

		// Get by ID
		msg, err := rs.GetByID(msgID)
		if err != nil {
			t.Fatalf("GetByID failed: %v", err)
		}

		if msg.ID != msgID {
			t.Errorf("Expected ID %s, got %s", msgID, msg.ID)
		}

		// Try non-existent ID
		_, err = rs.GetByID("nonexistent")
		if err != ErrMessageNotFound {
			t.Errorf("Expected ErrMessageNotFound, got %v", err)
		}
	})
}

func TestReplayStore_Replay(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ps := New()
		defer ps.Close()

		dir := t.TempDir()
		config := DefaultReplayConfig()
		config.ArchiveDir = dir
		config.ArchiveEnabled = false

		rs, err := NewReplayStore(ps, config)
		if err != nil {
			t.Fatalf("Failed to create replay store: %v", err)
		}
		defer rs.Close()

		// Wait for subscription to be ready
		synctest.Wait()

		// Create subscriber to count replayed messages
		sub, _ := ps.Subscribe(t.Context(), "replay.topic", SubOptions{BufferSize: 100})
		defer sub.Cancel()

		// Publish original messages
		for i := 0; i < 3; i++ {
			_ = ps.Publish("replay.topic", Message{Data: i})
		}

		// Drain original messages (ring buffer uses unbuffered channel, must use select)
		drainDeadline := time.After(150 * time.Millisecond)
	drainOrig:
		for {
			select {
			case <-sub.C():
			case <-drainDeadline:
				break drainOrig
			}
		}

		// Replay all messages
		count, err := rs.Replay(ReplayQuery{
			Topics: []string{"replay.topic"},
		})
		if err != nil {
			t.Fatalf("Replay failed: %v", err)
		}

		if count != 3 {
			t.Errorf("Expected to replay 3 messages, got %d", count)
		}

		// Verify replayed messages were received (ring buffer: unbuffered channel)
		received := 0
		replayDeadline := time.After(200 * time.Millisecond)
	replayDrain:
		for received < 3 {
			select {
			case <-sub.C():
				received++
			case <-replayDeadline:
				break replayDrain
			}
		}

		if received != 3 {
			t.Errorf("Expected to receive 3 replayed messages, got %d", received)
		}

		// Check replay count updated
		stats := rs.Stats()
		if stats.ReplayedMessages.Load() != 3 {
			t.Errorf("Expected 3 replayed messages in stats, got %d", stats.ReplayedMessages.Load())
		}
	})
}

func TestReplayStore_Pagination(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ps := New()
		defer ps.Close()

		dir := t.TempDir()
		config := DefaultReplayConfig()
		config.ArchiveDir = dir
		config.ArchiveEnabled = false

		rs, err := NewReplayStore(ps, config)
		if err != nil {
			t.Fatalf("Failed to create replay store: %v", err)
		}
		defer rs.Close()

		// Wait for subscription to be ready
		synctest.Wait()

		// Publish 10 messages
		for i := 0; i < 10; i++ {
			_ = ps.Publish("test.page", Message{Data: i})
			time.Sleep(10 * time.Millisecond)
		}

		synctest.Wait()

		// Query first page
		page1, err := rs.Query(ReplayQuery{
			Limit:  3,
			Offset: 0,
		})
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}

		if len(page1) != 3 {
			t.Errorf("Expected 3 messages in first page, got %d", len(page1))
		}

		// Query second page
		page2, err := rs.Query(ReplayQuery{
			Limit:  3,
			Offset: 3,
		})
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}

		if len(page2) != 3 {
			t.Errorf("Expected 3 messages in second page, got %d", len(page2))
		}

		// Verify pages are different
		if page1[0].ID == page2[0].ID {
			t.Error("Pages should contain different messages")
		}
	})
}

func TestReplayStore_Sorting(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ps := New()
		defer ps.Close()

		dir := t.TempDir()
		config := DefaultReplayConfig()
		config.ArchiveDir = dir
		config.ArchiveEnabled = false

		rs, err := NewReplayStore(ps, config)
		if err != nil {
			t.Fatalf("Failed to create replay store: %v", err)
		}
		defer rs.Close()

		// Wait for subscription to be ready
		synctest.Wait()

		// Publish messages to different topics
		_ = ps.Publish("z.topic", Message{Data: 1})
		time.Sleep(10 * time.Millisecond)
		_ = ps.Publish("a.topic", Message{Data: 2})
		time.Sleep(10 * time.Millisecond)
		_ = ps.Publish("m.topic", Message{Data: 3})

		synctest.Wait()

		// Sort by topic ascending
		results, err := rs.Query(ReplayQuery{
			SortBy:    "topic",
			Ascending: true,
		})
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}

		if len(results) >= 2 {
			if results[0].Topic > results[1].Topic {
				t.Error("Messages not sorted by topic ascending")
			}
		}

		// Sort by timestamp descending
		results, err = rs.Query(ReplayQuery{
			SortBy:    "timestamp",
			Ascending: false,
		})
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}

		if len(results) >= 2 {
			if results[0].Timestamp.Before(results[1].Timestamp) {
				t.Error("Messages not sorted by timestamp descending")
			}
		}
	})
}

func TestReplayStore_Archive(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ps := New()
		defer ps.Close()

		dir := t.TempDir()
		config := DefaultReplayConfig()
		config.ArchiveDir = dir
		config.ArchiveEnabled = true
		config.RetentionPeriod = 100 * time.Millisecond
		config.ArchiveInterval = 50 * time.Millisecond

		rs, err := NewReplayStore(ps, config)
		if err != nil {
			t.Fatalf("Failed to create replay store: %v", err)
		}
		defer rs.Close()

		// Wait for subscription to be ready
		synctest.Wait()

		// Publish messages
		for i := 0; i < 3; i++ {
			_ = ps.Publish("test.archive", Message{Data: i})
		}

		synctest.Wait()

		// Wait for messages to age and be archived
		time.Sleep(200 * time.Millisecond)
		synctest.Wait()

		// Check archived count
		stats := rs.Stats()
		if stats.ArchivedMessages.Load() == 0 {
			t.Fatal("expected archived messages")
		}

		// Verify archive file was created
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("Failed to read archive dir: %v", err)
		}

		if len(entries) > 0 {
			t.Logf("Archive file created: %s", entries[0].Name())
		}
	})
}

func TestReplayStore_ArchiveCompression(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ps := New()
		defer ps.Close()

		dir := t.TempDir()
		config := DefaultReplayConfig()
		config.ArchiveDir = dir
		config.ArchiveEnabled = true
		config.ArchiveCompression = true
		config.RetentionPeriod = 50 * time.Millisecond
		config.ArchiveInterval = 50 * time.Millisecond

		rs, err := NewReplayStore(ps, config)
		if err != nil {
			t.Fatalf("Failed to create replay store: %v", err)
		}
		defer rs.Close()

		// Wait for subscription to be ready
		synctest.Wait()

		// Publish messages
		for i := 0; i < 5; i++ {
			_ = ps.Publish("test.compress", Message{Data: i})
		}

		synctest.Wait()

		// Wait for archiving
		time.Sleep(150 * time.Millisecond)
		synctest.Wait()

		// Check for .gz files
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("Failed to read archive dir: %v", err)
		}

		foundGzip := false
		for _, entry := range entries {
			if len(entry.Name()) > 3 && entry.Name()[len(entry.Name())-3:] == ".gz" {
				foundGzip = true
				t.Logf("Found gzip archive: %s", entry.Name())
				break
			}
		}

		if !foundGzip {
			t.Fatal("expected a gzip archive")
		}
	})
}

func TestReplayStore_MaxMessages(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ps := New()
		defer ps.Close()

		dir := t.TempDir()
		config := DefaultReplayConfig()
		config.ArchiveDir = dir
		config.ArchiveEnabled = false
		config.MaxMessages = 5

		rs, err := NewReplayStore(ps, config)
		if err != nil {
			t.Fatalf("Failed to create replay store: %v", err)
		}
		defer rs.Close()

		// Wait for subscription to be ready
		synctest.Wait()

		// Publish more messages than max
		for i := 0; i < 10; i++ {
			_ = ps.Publish("test.max", Message{Data: i})
			time.Sleep(10 * time.Millisecond)
		}

		synctest.Wait()

		// Query all messages
		results, err := rs.Query(ReplayQuery{})
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}

		if len(results) > config.MaxMessages {
			t.Errorf("Expected at most %d messages, got %d", config.MaxMessages, len(results))
		}
	})
}

func TestReplayStore_InvalidTimeRange(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ps := New()
		defer ps.Close()

		dir := t.TempDir()
		config := DefaultReplayConfig()
		config.ArchiveDir = dir
		config.ArchiveEnabled = false

		rs, err := NewReplayStore(ps, config)
		if err != nil {
			t.Fatalf("Failed to create replay store: %v", err)
		}
		defer rs.Close()

		// Wait for subscription to be ready
		synctest.Wait()

		// Query with invalid time range
		_, err = rs.Query(ReplayQuery{
			StartTime: time.Now(),
			EndTime:   time.Now().Add(-1 * time.Hour),
		})

		if err != ErrInvalidTimeRange {
			t.Errorf("Expected ErrInvalidTimeRange, got %v", err)
		}
	})
}

func TestReplayStore_Stats(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ps := New()
		defer ps.Close()

		dir := t.TempDir()
		config := DefaultReplayConfig()
		config.ArchiveDir = dir
		config.ArchiveEnabled = false

		rs, err := NewReplayStore(ps, config)
		if err != nil {
			t.Fatalf("Failed to create replay store: %v", err)
		}
		defer rs.Close()

		// Wait for subscription to be ready
		synctest.Wait()

		// Publish to multiple topics
		_ = ps.Publish("stats.a", Message{Data: 1})
		_ = ps.Publish("stats.b", Message{Data: 2})
		_ = ps.Publish("stats.c", Message{Data: 3})

		synctest.Wait()

		stats := rs.Stats()

		if stats.TotalMessages.Load() != 3 {
			t.Errorf("Expected 3 total messages, got %d", stats.TotalMessages.Load())
		}

		if stats.TopicCount != 3 {
			t.Errorf("Expected 3 topics, got %d", stats.TopicCount)
		}

		if stats.OldestMessage.IsZero() {
			t.Error("Expected oldest message timestamp to be set")
		}

		if stats.NewestMessage.IsZero() {
			t.Error("Expected newest message timestamp to be set")
		}
	})
}

func TestReplayStore_Close(t *testing.T) {
	t.Parallel()
	ps := New()
	defer ps.Close()

	dir := t.TempDir()
	config := DefaultReplayConfig()
	config.ArchiveDir = dir

	rs, err := NewReplayStore(ps, config)
	if err != nil {
		t.Fatalf("Failed to create replay store: %v", err)
	}

	// Close
	if err := rs.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// Verify closed
	_, err = rs.Query(ReplayQuery{})
	if err != ErrReplayClosed {
		t.Errorf("Expected ErrReplayClosed, got %v", err)
	}

	// Double close should be idempotent.
	if err := rs.Close(); err != nil {
		t.Errorf("second Close() error = %v, want nil", err)
	}
}

func BenchmarkReplayStore_Store(b *testing.B) {
	ps := New()
	defer ps.Close()

	dir := b.TempDir()
	config := DefaultReplayConfig()
	config.ArchiveDir = dir
	config.ArchiveEnabled = false
	config.MaxMessages = 100000

	rs, err := NewReplayStore(ps, config)
	if err != nil {
		b.Fatal(err)
	}
	defer rs.Close()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ps.Publish("bench.store", Message{Data: i}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkReplayStore_Query(b *testing.B) {
	ps := New()
	defer ps.Close()

	dir := b.TempDir()
	config := DefaultReplayConfig()
	config.ArchiveDir = dir
	config.ArchiveEnabled = false

	rs, err := NewReplayStore(ps, config)
	if err != nil {
		b.Fatal(err)
	}
	defer rs.Close()

	// Populate with messages
	for i := 0; i < 1000; i++ {
		rs.storeMessage(Message{Topic: "bench.query", Time: time.Now(), Data: i})
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, err := rs.Query(ReplayQuery{Topics: []string{"bench.query"}, Limit: 100})
		if err != nil || len(rows) != 100 {
			b.Fatalf("query returned %d rows, err=%v", len(rows), err)
		}
	}
}

func TestReplayArchiveFailureRetainsIndexesAndCanRetry(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "archive")
	rs := &ReplayStore{
		config:     ReplayConfig{ArchiveEnabled: true, ArchiveDir: dir, RetentionPeriod: time.Hour, MaxMessages: 10},
		messages:   make(map[string]*ReplayMessage),
		topicIndex: make(map[string][]string),
	}
	rs.storeMessage(Message{ID: "sample", Topic: "old", Time: time.Now().Add(-2 * time.Hour)})
	rs.archiveOldMessages()
	if _, err := rs.GetByID("sample"); err != nil {
		t.Fatal(err)
	}
	if len(rs.topicIndex["old"]) != 1 || len(rs.timeIndex) != 1 || len(rs.archived) != 0 {
		t.Fatal("failed archive changed the replay indexes")
	}
	rs.archiveMessages(func([]*ReplayMessage) error { return errors.New("finalizing archive failed") })
	if _, err := rs.GetByID("sample"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	rs.archiveOldMessages()
	rs.archiveOldMessages()
	messages, err := rs.Query(ReplayQuery{IncludeArchived: true})
	if err != nil || len(messages) != 1 || !messages[0].IsArchived ||
		len(rs.messages) != 0 || len(rs.timeIndex) != 0 || len(rs.topicIndex["old"]) != 0 {
		t.Fatalf("archive retry: messages=%v, err=%v", messages, err)
	}
}

func TestReplayArchiveRetainsReplacementDuringWrite(t *testing.T) {
	rs := &ReplayStore{
		config:     ReplayConfig{RetentionPeriod: time.Hour, MaxMessages: 10},
		messages:   make(map[string]*ReplayMessage),
		topicIndex: make(map[string][]string),
	}
	rs.storeMessage(Message{ID: "sample", Topic: "old", Time: time.Now().Add(-2 * time.Hour)})
	rs.archiveMessages(func(batch []*ReplayMessage) error {
		done := make(chan struct{})
		go func() {
			rs.storeMessage(Message{ID: "sample", Topic: "new", Time: time.Now()})
			close(done)
		}()
		<-done
		if len(batch) != 1 || batch[0].Topic != "old" {
			t.Fatalf("archive batch = %v", batch)
		}
		return nil
	})
	got, err := rs.GetByID("sample")
	if err != nil || got.Topic != "new" || len(rs.timeIndex) != 1 ||
		len(rs.topicIndex["old"]) != 0 || len(rs.topicIndex["new"]) != 1 || len(rs.archived) != 1 {
		t.Fatalf("replacement after archive commit = %+v, %v", got, err)
	}
}

func TestReplayArchivePublishesDistinctCompleteBatches(t *testing.T) {
	for _, compress := range []bool{false, true} {
		name := "plain"
		if compress {
			name = "gzip"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				rs := &ReplayStore{config: ReplayConfig{ArchiveEnabled: true, ArchiveDir: dir, ArchiveCompression: compress}}
				for _, id := range []string{"first", "second"} {
					if err := rs.writeArchive([]*ReplayMessage{{ID: id, Topic: "sample"}}); err != nil {
						t.Fatal(err)
					}
				}
				if err := rs.writeArchive([]*ReplayMessage{{ID: "bad", Data: make(chan int)}}); err == nil {
					t.Fatal("archive of an unsupported payload succeeded")
				}

				files, err := os.ReadDir(dir)
				if err != nil || len(files) != 2 {
					t.Fatalf("archive directory = %v, %v", files, err)
				}
				for _, file := range files {
					if err := rs.LoadArchive(file.Name()); err != nil {
						t.Fatal(err)
					}
				}
				var ids []string
				for _, msg := range rs.archived {
					ids = append(ids, msg.ID)
				}
				slices.Sort(ids)
				if !slices.Equal(ids, []string{"first", "second"}) {
					t.Errorf("loaded archive IDs = %v", ids)
				}
			})
		})
	}
}

func TestLoadArchiveCommitsOnlyCompleteBatch(t *testing.T) {
	for _, format := range []string{"json", "gzip"} {
		t.Run(format, func(t *testing.T) {
			dir := t.TempDir()
			store := &ReplayStore{config: ReplayConfig{ArchiveEnabled: true, ArchiveDir: dir}}
			write := func(name string, data []byte) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}

			const legacy = "archive-2020-01-01-000000.json"
			write(legacy, []byte("{\"id\":\"existing\",\"topic\":\"sample\"}\n"))
			if err := store.LoadArchive(legacy); err != nil {
				t.Fatal(err)
			}
			check := func(want ...string) {
				t.Helper()
				rows, err := store.Query(ReplayQuery{IncludeArchived: true})
				if err != nil {
					t.Fatal(err)
				}
				var ids []string
				for _, row := range rows {
					if !row.IsArchived {
						t.Errorf("expected archived record: %+v", row)
					}
					ids = append(ids, row.ID)
				}
				slices.Sort(ids)
				if !slices.Equal(ids, want) {
					t.Errorf("queried IDs = %v, want %v", ids, want)
				}
			}

			name := "archive-import.json"
			var encoded bytes.Buffer
			compress := format == "gzip"
			if err := writeArchiveRecords(&encoded, []*ReplayMessage{{ID: "fresh", Topic: "sample"}}, compress); err != nil {
				t.Fatal(err)
			}
			valid := encoded.Bytes()
			damaged := append(bytes.Clone(valid), '{')
			if compress {
				name += ".gz"
				damaged = valid[:len(valid)-4]
			}
			write(name, damaged)
			if err := store.LoadArchive(name); err == nil {
				t.Fatal("damaged archive returned no error")
			}
			check("existing")

			write(name, valid)
			if err := store.LoadArchive(name); err != nil {
				t.Fatal(err)
			}
			check("existing", "fresh")
		})
	}
}

func TestReplayStoreCopiesLiveAndArchivedPayloads(t *testing.T) {
	dir := t.TempDir()
	store := &ReplayStore{
		config:     ReplayConfig{ArchiveEnabled: true, ArchiveDir: dir, IncludeData: true, MaxMessages: 10},
		messages:   make(map[string]*ReplayMessage),
		topicIndex: make(map[string][]string),
	}
	fields := map[string]string{"name": "original"}
	store.storeMessage(Message{
		ID: "live", Topic: "sample", Time: time.Now(),
		Data: map[string]any{"items": []any{fields}},
	})
	fields["name"] = "changed by caller"
	for id, data := range map[string]any{"nil": nil, "empty": []byte{}} {
		store.storeMessage(Message{ID: id, Topic: "sample", Time: time.Now(), Data: data})
	}
	path := filepath.Join(dir, "archive.json")
	data := []byte(`{"id":"archived","topic":"sample","data":{"name":"original"},"metadata":{"label":"original"}}
{"id":"archived-nil","topic":"sample"}`)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.LoadArchive("archive.json"); err != nil {
		t.Fatal(err)
	}
	live, err := store.GetByID("live")
	if err != nil {
		t.Fatal(err)
	}
	liveFields := func(message *ReplayMessage) map[string]string {
		return message.Data.(map[string]any)["items"].([]any)[0].(map[string]string)
	}
	if liveFields(live)["name"] != "original" {
		t.Fatal("capture retained the input payload")
	}
	liveFields(live)["name"] = "changed by GetByID caller"
	live.Metadata["label"] = "changed by GetByID caller"

	query := func() map[string]*ReplayMessage {
		t.Helper()
		rows, err := store.Query(ReplayQuery{IncludeArchived: true})
		if err != nil {
			t.Fatal(err)
		}
		byID := make(map[string]*ReplayMessage, len(rows))
		for _, row := range rows {
			byID[row.ID] = row
		}
		if len(byID) != 5 {
			t.Fatalf("unexpected queried messages: %v", byID)
		}
		return byID
	}
	check := func(rows map[string]*ReplayMessage) {
		t.Helper()
		if liveFields(rows["live"])["name"] != "original" || len(rows["live"].Metadata) != 0 ||
			rows["archived"].Data.(map[string]any)["name"] != "original" || rows["archived"].Metadata["label"] != "original" {
			t.Fatal("stored payload or metadata was changed through a snapshot")
		}
		if rows["nil"].Data != nil || rows["archived-nil"].Metadata != nil || rows["live"].Metadata == nil {
			t.Fatal("nil or empty metadata and payload semantics changed")
		}
		if empty, ok := rows["empty"].Data.([]byte); !ok || empty == nil || len(empty) != 0 {
			t.Fatalf("empty payload = %#v", rows["empty"].Data)
		}
	}
	rows := query()
	check(rows)
	liveFields(rows["live"])["name"] = "changed by Query caller"
	rows["archived"].Data.(map[string]any)["name"] = "changed by Query caller"
	rows["archived"].Metadata["label"] = "changed by Query caller"
	check(query())
}

type replayCloneCallback struct {
	call func()
}

func (c replayCloneCallback) Clone() any {
	c.call()
	return c
}

func TestReplayCopiesPayloadWithoutHoldingStoreLocks(t *testing.T) {
	store := &ReplayStore{
		config:     ReplayConfig{IncludeData: true, MaxMessages: 4},
		messages:   make(map[string]*ReplayMessage),
		topicIndex: make(map[string][]string),
	}
	calls := 0
	payload := replayCloneCallback{call: func() {
		calls++
		store.storeMessage(Message{ID: "reentrant", Topic: "sample", Time: time.Now()})
	}}
	store.storeMessage(Message{ID: "sample", Topic: "sample", Time: time.Now(), Data: payload})
	if _, err := store.GetByID("sample"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Query(ReplayQuery{MessageIDs: []string{"sample"}}); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("clone callbacks = %d, want 3", calls)
	}
}

func TestReplayReportsPublishFailures(t *testing.T) {
	for _, tt := range []struct {
		name      string
		closed    bool
		wantCount int
		wantCode  ErrorCode
		wantText  string
	}{
		{"closed broker", true, 0, ErrCodeClosed, "2 of 2"},
		{"partial success", false, 1, ErrCodeInvalidTopic, "1 of 2"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			broker := New()
			if tt.closed {
				if err := broker.Close(); err != nil {
					t.Fatal(err)
				}
			} else {
				defer broker.Close()
			}
			// Seed replay history directly to exercise an invalid stored topic.
			store := &ReplayStore{
				ps:         broker,
				config:     ReplayConfig{MaxMessages: 2},
				messages:   make(map[string]*ReplayMessage),
				topicIndex: make(map[string][]string),
			}
			at := time.Now()
			store.storeMessage(Message{ID: "invalid", Time: at})
			store.storeMessage(Message{ID: "valid", Topic: "sample", Time: at.Add(time.Second)})

			if count, err := store.Replay(ReplayQuery{MessageIDs: []string{"missing"}}); count != 0 || err != nil {
				t.Fatalf("empty Replay = %d, %v, want 0, nil", count, err)
			}
			if count, err := store.Replay(ReplayQuery{StartTime: at, EndTime: at.Add(-time.Second)}); count != 0 || !errors.Is(err, ErrInvalidTimeRange) {
				t.Fatalf("invalid Replay query = %d, %v", count, err)
			}

			count, err := store.Replay(ReplayQuery{SortBy: "timestamp", Ascending: true})
			var publishErr *Error
			if count != tt.wantCount || !errors.As(err, &publishErr) || publishErr.Code != tt.wantCode || !strings.Contains(err.Error(), tt.wantText) {
				t.Fatalf("Replay = %d, %v, want %d and error code %s with %q", count, err, tt.wantCount, tt.wantCode, tt.wantText)
			}
			if got := store.Stats().ReplayedMessages.Load(); got != uint64(tt.wantCount) {
				t.Errorf("replay statistics = %d, want %d", got, tt.wantCount)
			}
			for id, want := range map[string]int{"invalid": 0, "valid": tt.wantCount} {
				msg, err := store.GetByID(id)
				if err != nil {
					t.Fatal(err)
				}
				if msg.ReplayCount != want || msg.LastReplay.IsZero() != (want == 0) {
					t.Errorf("message %s replay metadata = (%d, %v), want count %d", id, msg.ReplayCount, msg.LastReplay, want)
				}
			}
		})
	}
}
