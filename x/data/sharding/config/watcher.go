package config

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// ConfigWatcher watches a configuration file for changes and reloads it
type ConfigWatcher struct {
	path     string
	config   *ShardingConfig
	mu       sync.RWMutex
	onChange []func(*ShardingConfig)
	stopCh   chan struct{}
	doneCh   chan struct{}
	interval time.Duration
	lastMod  time.Time
	started  atomic.Bool
	stopped  bool
	lastErr  error
}

// WatcherOption is a functional option for ConfigWatcher
type WatcherOption func(*ConfigWatcher)

// WithWatchInterval sets the watch interval for the configuration file
func WithWatchInterval(interval time.Duration) WatcherOption {
	return func(w *ConfigWatcher) {
		w.interval = interval
	}
}

// WithOnChange registers a callback with the same execution rules as AddOnChange.
func WithOnChange(fn func(*ShardingConfig)) WatcherOption {
	return func(w *ConfigWatcher) {
		if fn != nil {
			w.onChange = append(w.onChange, fn)
		}
	}
}

// NewConfigWatcher creates a new configuration file watcher. The watch interval must be positive.
func NewConfigWatcher(path string, opts ...WatcherOption) (*ConfigWatcher, error) {
	stat, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("failed to stat file: %w", err)
	}
	// Load initial configuration
	config, err := LoadFromJSONFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to load initial configuration: %w", err)
	}

	if err := config.MergeWithEnv(); err != nil {
		return nil, fmt.Errorf("failed to merge with environment: %w", err)
	}

	watcher := &ConfigWatcher{
		path:     path,
		config:   config,
		onChange: []func(*ShardingConfig){},
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
		interval: 5 * time.Second, // Default watch interval
		lastMod:  stat.ModTime(),
	}

	// Apply options
	for _, opt := range opts {
		if opt != nil {
			opt(watcher)
		}
	}

	if watcher.interval <= 0 {
		return nil, fmt.Errorf("watch interval must be positive: %s", watcher.interval)
	}
	return watcher, nil
}

// Start starts watching the configuration file for changes.
// It must be called at most once. Stop waits for the watch loop to exit.
func (w *ConfigWatcher) Start(ctx context.Context) error {
	w.mu.Lock()
	if w.stopped {
		w.mu.Unlock()
		return fmt.Errorf("config watcher has been stopped")
	}
	if !w.started.CompareAndSwap(false, true) {
		w.mu.Unlock()
		return fmt.Errorf("config watcher already started")
	}
	w.mu.Unlock()
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	defer close(w.doneCh)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-w.stopCh:
			return nil
		case <-ticker.C:
			w.poll()
		}
	}
}

// Stop signals the watcher to stop and waits for it to exit.
// Stop is terminal, including before Start, and may be called repeatedly.
// Call it outside callbacks invoked by the watch loop.
func (w *ConfigWatcher) Stop() {
	w.mu.Lock()
	if !w.stopped {
		w.stopped = true
		close(w.stopCh)
	}
	started := w.started.Load()
	w.mu.Unlock()
	if started {
		<-w.doneCh
	}
}

// A slower watch-loop failure must not obscure a newer manual publication.
func (w *ConfigWatcher) poll() {
	w.mu.RLock()
	version := w.lastMod
	w.mu.RUnlock()
	if err := w.checkAndReload(&version); err != nil {
		w.mu.Lock()
		if version.Equal(w.lastMod) {
			w.lastErr = err
		}
		w.mu.Unlock()
	}
}

// checkAndReload checks if the configuration file has changed and reloads it
func (w *ConfigWatcher) checkAndReload(published *time.Time) error {
	stat, err := os.Stat(w.path)
	if err != nil {
		return fmt.Errorf("failed to stat file: %w", err)
	}

	modTime := stat.ModTime()
	w.mu.RLock()
	changed := modTime.After(w.lastMod)
	w.mu.RUnlock()
	if !changed {
		return nil
	}

	// Load new configuration
	newConfig, err := LoadFromJSONFile(w.path)
	if err != nil {
		return fmt.Errorf("failed to reload configuration: %w", err)
	}

	// Merge with environment variables
	if err := newConfig.MergeWithEnv(); err != nil {
		return fmt.Errorf("failed to merge with environment: %w", err)
	}

	// Another reload may have committed while this one was reading the file.
	w.mu.Lock()
	if !modTime.After(w.lastMod) {
		w.mu.Unlock()
		return nil
	}
	w.config = newConfig
	w.lastMod = modTime
	if published != nil {
		*published = modTime
	}
	w.lastErr = nil
	callbacks := slices.Clone(w.onChange)
	w.mu.Unlock()

	var failures []error
	for _, fn := range callbacks {
		if err := notifyChange(fn, newConfig.clone()); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func notifyChange(fn func(*ShardingConfig), cfg *ShardingConfig) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("configuration change callback panicked")
		}
	}()
	fn(cfg)
	return nil
}

// LastError reports the last watch-loop failure until the next publication.
// Manual Reload returns its own errors directly.
func (w *ConfigWatcher) LastError() error {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.lastErr
}

// Get returns a caller-owned snapshot of the current configuration.
func (w *ConfigWatcher) Get() *ShardingConfig {
	w.mu.RLock()
	config := w.config
	w.mu.RUnlock()

	// Published configurations are immutable.
	return config.clone()
}

// Reload publishes a newer file version. Each modification time is published
// once. Callbacks run outside the lock and may overlap across versions.
func (w *ConfigWatcher) Reload() error {
	return w.checkAndReload(nil)
}

// AddOnChange registers a callback that receives its own configuration snapshot.
// Callbacks run synchronously in the watch loop or the caller of Reload, outside
// the watcher lock. A watch-loop callback that needs to stop watching can signal
// cancellation and return so the loop can exit.
func (w *ConfigWatcher) AddOnChange(fn func(*ShardingConfig)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if fn != nil {
		w.onChange = append(w.onChange, fn)
	}
}

// ConfigReloader manages hot reloading of sharding configuration
type ConfigReloader struct {
	watcher *ConfigWatcher
}

// NewConfigReloader creates a new configuration reloader
func NewConfigReloader(path string, opts ...WatcherOption) (*ConfigReloader, error) {
	watcher, err := NewConfigWatcher(path, opts...)
	if err != nil {
		return nil, err
	}

	return &ConfigReloader{
		watcher: watcher,
	}, nil
}

// Start starts the configuration reloader
func (r *ConfigReloader) Start(ctx context.Context) error {
	return r.watcher.Start(ctx)
}

// Stop stops the configuration reloader permanently. See ConfigWatcher.Stop.
func (r *ConfigReloader) Stop() {
	r.watcher.Stop()
}

// Get returns the current configuration
func (r *ConfigReloader) Get() *ShardingConfig {
	return r.watcher.Get()
}

// OnChange registers a callback for configuration changes. See ConfigWatcher.AddOnChange.
func (r *ConfigReloader) OnChange(fn func(*ShardingConfig)) {
	r.watcher.AddOnChange(fn)
}

// LastError reports the last watch-loop failure. See ConfigWatcher.LastError.
func (r *ConfigReloader) LastError() error { return r.watcher.LastError() }

// Reload manually triggers a configuration reload
func (r *ConfigReloader) Reload() error {
	return r.watcher.Reload()
}
