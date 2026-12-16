package localruntime

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

const maxTrafficScan = 128 << 10
const maxTrafficLine = 8 << 10
const trafficRotateGrace = 5 * time.Second

func nextWebsiteTrafficBatch(source websiteTrafficSource, checkpoint WebsiteTrafficCheckpoint, now time.Time) (result WebsiteTrafficBatch, changed bool, retErr error) {
	batch := WebsiteTrafficBatch{After: checkpoint.Revision, Format: source.Format, Buckets: []WebsiteTrafficBucket{}}
	segments, err := trafficSegments(source)
	if err != nil {
		return batch, false, err
	}
	if len(segments) == 0 {
		return batch, false, errObservation
	}
	old := checkpoint.Cursor
	index := slices.IndexFunc(segments, func(segment trafficSegment) bool { return segment.id == old.File })
	if index == -1 {
		batch.Gap = old.File != ""
		index = 0
	} else if index < len(segments)-1 && segments[index].info.Size() == old.Offset &&
		now.Sub(segments[index].info.ModTime()) >= trafficRotateGrace {
		// 确认旧文件没有尚未读取的载荷，再按轮转顺序切换。
		file, err := openTrafficSegment(segments[index])
		if err != nil {
			return batch, false, err
		}
		matches, err := trafficAnchorMatches(file, old)
		info, statErr := file.Stat()
		if err := errors.Join(err, statErr, file.Close()); err != nil {
			return batch, false, err
		}
		// 扫描目录后仍可能有旧工作进程追加日志，此时留在旧文件继续采集。
		if matches && info.Size() == old.Offset && now.Sub(info.ModTime()) >= trafficRotateGrace {
			index++
		}
	}
	segment := segments[index]
	file, err := openTrafficSegment(segment)
	if err != nil {
		return batch, false, err
	}
	defer func() { retErr = errors.Join(retErr, file.Close()) }()

	begin := WebsiteTrafficCursor{File: segment.id}
	if segment.id == old.File {
		matches, err := trafficAnchorMatches(file, old)
		if err != nil {
			return batch, false, err
		}
		if !matches {
			batch.Gap = true
		} else {
			begin = old
		}
	}
	raw := make([]byte, maxTrafficScan)
	n, err := file.ReadAt(raw, begin.Offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return batch, false, err
	}
	closed := index < len(segments)-1 && now.Sub(segment.info.ModTime()) >= trafficRotateGrace && errors.Is(err, io.EOF)
	consumed, skip := aggregateTrafficLines(raw[:n], begin.Skip, closed, source, now, &batch)
	batch.Cursor = WebsiteTrafficCursor{File: segment.id, Offset: begin.Offset + int64(consumed), Skip: skip}
	batch.Cursor.Anchor, err = trafficAnchor(file, batch.Cursor.Offset)
	if err != nil {
		return batch, false, err
	}
	anchor, err := trafficAnchor(file, begin.Offset)
	if err != nil || anchor != begin.Anchor {
		return batch, false, errors.Join(errObservation, err)
	}
	changed = batch.Gap || batch.Cursor != old
	if !changed && segments[len(segments)-1].path != source.Path {
		return batch, false, errObservation
	}
	return batch, changed, nil
}

func openTrafficSegment(segment trafficSegment) (*os.File, error) {
	file, err := openTrafficFile(segment.path)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !os.SameFile(info, segment.info) || !privateTrafficLog(info) {
		return nil, errors.Join(errObservation, err, file.Close())
	}
	return file, nil
}

func trafficAnchorMatches(file io.ReaderAt, cursor WebsiteTrafficCursor) (bool, error) {
	anchor, err := trafficAnchor(file, cursor.Offset)
	if errors.Is(err, io.EOF) {
		// 文件截断后原游标已不存在，交由调用方标记缺口并从头读取。
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return anchor == cursor.Anchor, nil
}

func trafficAnchor(file io.ReaderAt, offset int64) (string, error) {
	if offset == 0 {
		return "", nil
	}
	var data [64]byte
	size := min(offset, int64(len(data)))
	if _, err := file.ReadAt(data[:size], offset-size); err != nil {
		return "", err
	}
	digest := sha256.Sum256(data[:size])
	return hex.EncodeToString(digest[:]), nil
}

type trafficBucketKey struct {
	At    time.Time
	Route string
}

func aggregateTrafficLines(raw []byte, skip, closed bool, source websiteTrafficSource, now time.Time, batch *WebsiteTrafficBatch) (int, bool) {
	buckets := make(map[trafficBucketKey]int)
	var rules map[gatewayRuleKey]int
	consumed := 0
	for i := 0; i < maxTrafficRecords && len(raw) > consumed; i++ {
		remainder := raw[consumed:]
		end := bytes.IndexByte(remainder, '\n')
		if end < 0 {
			if closed || len(remainder) >= maxTrafficLine {
				if !skip {
					batch.Dropped++
				}
				return len(raw), !closed
			}
			break
		}
		consumed += end + 1
		if skip {
			skip = false
			continue
		}
		if end > maxTrafficLine {
			batch.Dropped++
			continue
		}
		record, valid := parseWebsiteTrafficLine(bytes.TrimSuffix(remainder[:end], []byte("\r")), source.Format)
		if !valid || record.at.Before(now.Add(-trafficRetention)) || record.at.After(now.Add(2*time.Minute)) {
			batch.Dropped++
			continue
		}
		if ignoredTrafficPath(record.uri, source.IgnorePaths) {
			continue
		}
		key := trafficBucketKey{At: record.at.Truncate(time.Minute), Route: trafficRoute(record.uri, source.Routes)}
		index, ok := buckets[key]
		if !ok {
			index = len(batch.Buckets)
			buckets[key] = index
			batch.Buckets = append(batch.Buckets, WebsiteTrafficBucket{At: key.At, Route: key.Route})
		}
		batch.Buckets[index].appendRecord(record)
		if record.gatewayRule != "" {
			if rules == nil {
				rules = make(map[gatewayRuleKey]int)
			}
			dimension := gatewayRuleKey{minute: key.At.Unix(), rule: record.gatewayRule}
			index, exists := rules[dimension]
			if !exists {
				index = len(batch.RuleBlocks)
				rules[dimension] = index
				batch.RuleBlocks = append(batch.RuleBlocks, WebsiteGatewayRuleBlock{Minute: key.At, Rule: record.gatewayRule})
			}
			batch.RuleBlocks[index].Blocks++
		}
	}
	return consumed, skip
}

func ignoredTrafficPath(uri string, configured []string) bool {
	return uri == "/readyz" || uri == "/healthz" || hasName(configured, strings.TrimSpace(uri))
}
