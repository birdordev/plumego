package cloudtest

import (
	"net/url"
	"sync/atomic"
	"time"
)

const fixtureAlibabaClassicClass = "redis.logic.sharding.1g.2db.0rodb.4proxy.default"

type alibabaClassicRestoreFixture struct {
	backup           *alibabaCacheBackupCreationFixture
	badFile          atomic.Int32
	extraSourceShard atomic.Bool
}

func (f *alibabaClassicRestoreFixture) files(query url.Values) any {
	if query.Get("BackupJobId") != "" {
		data, _ := f.backup.describeFiles(query)
		return data
	}
	if f.backup.last.Load() == nil {
		return nil
	}
	// 厂商顺序与逻辑分片顺序相反，以便验证最终请求中的文件顺序。
	first := f.backup.file(alibabaBackupFileA, alibabaBackupJobA, "db-0")
	second := f.backup.file(alibabaBackupFileB, alibabaBackupJobB, "db-1")
	first["BackupSize"], second["BackupSize"] = 2048, 4096
	delete(first, "ExpectExpireTime")
	rows := []map[string]any{second, first}
	switch f.badFile.Load() {
	case 1:
		rows = rows[:1]
	case 2:
		first["ExpectExpireTime"] = time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	case 3:
		second["NodeInstanceId"] = first["NodeInstanceId"]
	}
	return map[string]any{"PageNumber": 1, "PageSize": 100, "TotalCount": len(rows),
		"Backups": map[string]any{"Backup": rows}}
}

func (f *alibabaClassicRestoreFixture) topology(source string, clone *cacheCloneResult, id string, badTarget bool) any {
	if id != source && (clone == nil || id != clone.id) {
		return nil
	}
	nodes := []map[string]string{
		{"NodeId": id + "-db-1#9003", "NodeType": "db", "SubInstanceType": "master", "Capacity": "1024"},
		{"NodeId": id + "-db-0#9001", "NodeType": "db", "SubInstanceType": "master", "Capacity": "1024"},
		{"NodeId": id + "-db-0#9002", "NodeType": "db", "SubInstanceType": "readonly", "Capacity": "1024"},
	}
	if id == source && f.extraSourceShard.Load() {
		nodes = append(nodes, map[string]string{"NodeId": id + "-db-2#9004", "NodeType": "db", "SubInstanceType": "master", "Capacity": "1024"})
	}
	if id != source && badTarget {
		nodes[0]["Capacity"] = "512"
	}
	return map[string]any{"InstanceId": id, "RedisShardList": map[string]any{"NodeInfo": nodes}}
}
