package provider

import (
	"net/http"
	"strconv"
	"time"
)

// ParseRetryAfter 读取厂商给出的秒数或绝对时间。
func ParseRetryAfter(value string) time.Duration {
	if delay, err := strconv.ParseInt(value, 10, 32); err == nil && delay > 0 {
		return time.Duration(delay) * time.Second
	}
	if when, err := http.ParseTime(value); err == nil {
		return max(time.Until(when), 0)
	}
	return 0
}
