package kvm

import "time"

// StorageWitnessFormat 标记宿主机采集器输出的事件格式。
const StorageWitnessFormat = "cloud-manager-kvm-v1"

// StorageWitnessObservation 记录一个共享存储探针操作的实际结果。
type StorageWitnessObservation struct {
	At         time.Time `json:"at"`
	Host       string    `json:"host"`
	UUID       string    `json:"host_uuid"`
	Generation int64     `json:"generation"`
	Pool       string    `json:"shared_storage_pool_id"`
	Trial      string    `json:"trial_id"`
	Witness    string    `json:"witness"`
	Action     string    `json:"action"`
	Outcome    string    `json:"outcome"`
	Digest     string    `json:"data_sha256,omitempty"`
}
