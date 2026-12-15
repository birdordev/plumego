package provider

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
	"time"
)

func ProjectDiagnosticLines(raw []byte, limit int) []DiagnosticLine {
	lines := bufio.NewScanner(bytes.NewReader(raw))
	lines.Buffer(make([]byte, 2048), 65537)
	result := []DiagnosticLine{}
	for len(result) < limit && lines.Scan() {
		text := lines.Text()
		timestamp, body, ok := strings.Cut(text, " ")
		at, err := time.Parse(time.RFC3339Nano, timestamp)
		if !ok || err != nil {
			continue
		}
		record := DiagnosticLine{Time: at, Level: "unknown", Code: "other"}
		var wire struct {
			Level   string `json:"level"`
			Message string `json:"message"`
			Msg     string `json:"msg"`
		}
		if json.Unmarshal([]byte(body), &wire) == nil {
			switch strings.ToLower(wire.Level) {
			case "debug", "info", "warn", "error":
				record.Level = strings.ToLower(wire.Level)
			case "warning":
				record.Level = "warn"
			case "fatal", "panic":
				record.Level = "error"
			}
			body = wire.Message + " " + wire.Msg
		}
		record.Code = DiagnosticCode(body)
		// 采集只传递固定诊断代码和级别，原始文本留在集群。
		result = append(result, record)
	}
	return result
}

func DiagnosticCode(message string) string {
	message = strings.ToLower(message)
	for _, pattern := range []struct{ phrase, code string }{
		{"out of memory", "out_of_memory"}, {"connection refused", "connection_refused"}, {"panic", "panic"}, {"timeout", "timeout"},
		{"health check", "health_check"}, {"starting", "startup"}, {"shutdown", "shutdown"},
	} {
		if strings.Contains(message, pattern.phrase) {
			return pattern.code
		}
	}
	return "other"
}
