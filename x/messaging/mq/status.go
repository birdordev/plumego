package mq

import (
	"fmt"
	"slices"
	"time"

	"github.com/birdordev/plumego/x/messaging/pubsub"
)

// HealthStatus represents the health status of the broker.
type HealthStatus struct {
	Status      string          `json:"status"`
	Timestamp   time.Time       `json:"timestamp"`
	Uptime      string          `json:"uptime"`
	TotalTopics int             `json:"total_topics"`
	TotalSubs   int             `json:"total_subscribers"`
	MemoryUsage uint64          `json:"memory_usage,omitempty"`
	MemoryLimit uint64          `json:"memory_limit,omitempty"`
	Metrics     MetricsSnapshot `json:"metrics,omitempty"`
}

// MetricsSnapshot represents a snapshot of broker metrics.
type MetricsSnapshot struct {
	TotalPublished uint64        `json:"total_published"`
	TotalDelivered uint64        `json:"total_delivered"`
	TotalDropped   uint64        `json:"total_dropped"`
	ActiveTopics   int           `json:"active_topics"`
	ActiveSubs     int           `json:"active_subscribers"`
	AverageLatency time.Duration `json:"average_latency"`
	LastError      string        `json:"last_error,omitempty"`
	LastPanic      string        `json:"last_panic,omitempty"`
	LastPanicTime  time.Time     `json:"last_panic_time,omitempty"`
}

// ClusterStatus represents the status of the cluster.
type ClusterStatus struct {
	Status            string        `json:"status"`
	NodeID            string        `json:"node_id,omitempty"`
	Peers             []string      `json:"peers,omitempty"`
	ReplicationFactor int           `json:"replication_factor,omitempty"`
	SyncInterval      time.Duration `json:"sync_interval,omitempty"`
	TotalNodes        int           `json:"total_nodes,omitempty"`
	HealthyNodes      int           `json:"healthy_nodes,omitempty"`
	LastSyncTime      time.Time     `json:"last_sync_time,omitempty"`
}

// DeadLetterStats represents statistics about the dead letter queue.
type DeadLetterStats struct {
	Enabled         bool      `json:"enabled"`
	Topic           string    `json:"topic,omitempty"`
	TotalMessages   uint64    `json:"total_messages,omitempty"`
	CurrentCount    int       `json:"current_count,omitempty"`
	LastMessageTime time.Time `json:"last_message_time,omitempty"`
}

// HealthCheck returns the current health status of the broker.
func (b *InProcBroker) HealthCheck() HealthStatus {
	if b == nil || b.ps == nil {
		return HealthStatus{
			Status:    "unhealthy",
			Timestamp: time.Now(),
		}
	}

	status := HealthStatus{
		Status:    "healthy",
		Timestamp: time.Now(),
		Uptime:    time.Since(b.startTime).String(),
	}

	// Get topic and subscriber counts
	if snapper, ok := b.ps.(interface {
		ListTopics() []string
		GetSubscriberCount(topic string) int
	}); ok {
		topics := snapper.ListTopics()
		status.TotalTopics = len(topics)
		for _, topic := range topics {
			status.TotalSubs += snapper.GetSubscriberCount(topic)
		}
	}

	// Get memory usage
	status.MemoryUsage = b.GetMemoryUsage()
	cfg := b.currentConfig()
	status.MemoryLimit = cfg.MaxMemoryUsage

	// Get metrics snapshot
	if cfg.EnableMetrics {
		status.Metrics = b.getMetricsSnapshot()
	}

	if b.closing.Load() {
		status.Status = "unhealthy"
	}
	return status
}

// Published snapshots are immutable, including the backing array of ClusterNodes.
func (b *InProcBroker) storeConfig(cfg Config) {
	cfg.ClusterNodes = slices.Clone(cfg.ClusterNodes)
	b.config.Store(&cfg)
}

func (b *InProcBroker) currentConfig() *Config {
	if cfg := b.config.Load(); cfg != nil {
		return cfg
	}
	return &Config{}
}

// UpdateConfig replaces live settings atomically. Changes that require
// starting, stopping or replacing a resource require a new broker.
func (b *InProcBroker) UpdateConfig(cfg Config) error {
	if b == nil || b.config.Load() == nil {
		return ErrNotInitialized
	}

	if err := cfg.Validate(); err != nil {
		return err
	}

	old := b.currentConfig()
	if old.EnablePersistence != cfg.EnablePersistence ||
		(old.EnablePersistence && old.PersistencePath != cfg.PersistencePath) ||
		old.EnableTransactions != cfg.EnableTransactions ||
		old.EnableAckSupport != cfg.EnableAckSupport ||
		old.EnableDeadLetterQueue != cfg.EnableDeadLetterQueue ||
		(old.MessageTTL > 0) != (cfg.MessageTTL > 0) ||
		(old.MaxMemoryUsage > 0) != (cfg.MaxMemoryUsage > 0) {
		return fmt.Errorf("%w: resource changes require a new broker", ErrInvalidConfig)
	}
	b.storeConfig(cfg)
	return nil
}

// GetConfig returns the current broker configuration.
func (b *InProcBroker) GetConfig() Config {
	if b == nil {
		return Config{}
	}
	cfg := *b.currentConfig()
	cfg.ClusterNodes = slices.Clone(cfg.ClusterNodes)
	return cfg
}

// getMetricsSnapshot creates a snapshot of current metrics.
func (b *InProcBroker) getMetricsSnapshot() MetricsSnapshot {
	snapshot := MetricsSnapshot{}

	// Get pubsub metrics if available
	if snapper, ok := b.ps.(interface{ Snapshot() pubsub.MetricsSnapshot }); ok {
		pubsubSnap := snapper.Snapshot()

		// Aggregate metrics from all topics
		var totalPublished, totalDelivered, totalDropped uint64
		var activeSubs int

		for _, topicMetrics := range pubsubSnap.Topics {
			totalPublished += topicMetrics.PublishTotal
			totalDelivered += topicMetrics.DeliveredTotal

			// Sum all dropped counts
			for _, dropped := range topicMetrics.DroppedByPolicy {
				totalDropped += dropped
			}

			activeSubs += topicMetrics.SubscribersGauge
		}

		snapshot.TotalPublished = totalPublished
		snapshot.TotalDelivered = totalDelivered
		snapshot.TotalDropped = totalDropped
		snapshot.ActiveTopics = len(pubsubSnap.Topics)
		snapshot.ActiveSubs = activeSubs
	}

	// Add error and panic information
	if message := b.lastPersistenceError.Load(); message != nil {
		snapshot.LastError = *message
	}
	if last := b.lastPanic.Load(); last != nil {
		snapshot.LastPanic = last.message
		snapshot.LastPanicTime = last.at
	}

	return snapshot
}

// Snapshot exposes in-process pubsub metrics when supported.
func (b *InProcBroker) Snapshot() pubsub.MetricsSnapshot {
	if b == nil || b.ps == nil {
		return pubsub.MetricsSnapshot{}
	}
	if snapper, ok := b.ps.(interface{ Snapshot() pubsub.MetricsSnapshot }); ok {
		return snapper.Snapshot()
	}
	return pubsub.MetricsSnapshot{}
}

// GetClusterStatus returns the current cluster status.
func (b *InProcBroker) GetClusterStatus() ClusterStatus {
	cfg := b.GetConfig()
	if !cfg.EnableCluster {
		return ClusterStatus{Status: "disabled"}
	}
	return ClusterStatus{Status: "active",
		NodeID:            cfg.ClusterNodeID,
		Peers:             cfg.ClusterNodes,
		ReplicationFactor: cfg.ClusterReplicationFactor,
		SyncInterval:      cfg.ClusterSyncInterval,
	}
}
