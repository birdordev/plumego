package commands

import (
	"bytes"
	"strings"
	"testing"

	"with-cloud-manager/app/models"
)

func TestCacheRecoveryDataSampleRedisReply(t *testing.T) {
	t.Parallel()
	runID := strings.Repeat("a", 32)
	for _, tc := range []struct {
		key, reply string
		value      []byte
		missing    bool
		invalid    bool
	}{
		{key: "sample-a", reply: `"a\\x00\\xff\\r\\n\\"\\\\"`, value: []byte{'a', 0, 255, '\r', '\n', '"', '\\'}},
		{key: "sample-empty", reply: `""`},
		{key: "sample-null-text", reply: `"null"`, value: []byte("null")},
		{key: "post-cut-a", reply: `null`, missing: true},
		{key: "post-cut", reply: `""`},
		{key: "sample-a", reply: `null`, invalid: true},
		{key: "post-cut", reply: `error:"ERR connection"`, invalid: true},
		{key: "sample-a", reply: `"data" "another"`, invalid: true},
		{key: "sample-a", reply: `"unpaired\x00"`, invalid: true},
		{key: "sample-a", reply: `"原文"`, invalid: true},
		{key: "sample-a", reply: `"` + strings.Repeat("b", maxCacheRecoveryValue+1) + `"`, invalid: true},
	} {
		var output bytes.Buffer
		err := RunCacheRecoveryData([]string{"sample", runID, tc.key}, strings.NewReader(tc.reply+"\n"), &output)
		if tc.invalid {
			if err == nil || output.Len() != 0 {
				t.Fatalf("错误 Redis 样本 %q 生成了证据", tc.key)
			}
			continue
		}
		want, lineErr := models.CacheRecoverySampleLine(runID, tc.key, tc.value, !tc.missing)
		if err != nil || lineErr != nil || output.String() != want {
			t.Fatalf("Redis 样本字节计算不一致 %q %v %v", tc.key, err, lineErr)
		}
	}
}
