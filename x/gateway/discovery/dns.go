package discovery

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"time"
)

// DNS 使用系统 DNS 配置将服务名称解析为逐实例的上游地址。
type DNS struct {
	config      DNSConfig
	port        string
	lookup      func(context.Context, string, string) ([]netip.Addr, error)
	watchCtx    context.Context
	stopWatches context.CancelFunc
}

// DNSConfig 指定 DNS 发现所用的实例协议、端口和轮询策略。
type DNSConfig struct {
	// Scheme 支持 http、https、ws、wss，默认 http。
	Scheme string
	// Port 是实例监听端口，必填。
	Port int
	// Timeout 是单次解析的时限，默认 2 秒。
	Timeout time.Duration
	// PollInterval 是轮询间隔，默认 5 秒。
	PollInterval time.Duration
}

// NewDNS 创建只读 DNS 发现适配器。Close 会取消已启动的监听。
func NewDNS(config DNSConfig) (*DNS, error) {
	if config.Scheme == "" {
		config.Scheme = "http"
	}
	switch config.Scheme {
	case "http", "https", "ws", "wss":
	default:
		return nil, fmt.Errorf("%w: unsupported DNS backend scheme", ErrInvalidConfig)
	}
	if config.Port < 1 || config.Port > 65535 {
		return nil, fmt.Errorf("%w: DNS backend port must be in 1..65535", ErrInvalidConfig)
	}
	if config.Timeout < 0 || config.PollInterval < 0 {
		return nil, fmt.Errorf("%w: DNS lookup timeout and poll interval must be positive", ErrInvalidConfig)
	}
	if config.Timeout == 0 {
		config.Timeout = 2 * time.Second
	}
	if config.PollInterval == 0 {
		config.PollInterval = 5 * time.Second
	}

	// 部分 A/AAAA 查询遇到临时故障时，保留上一份完整的快照。
	resolver := &net.Resolver{PreferGo: true, StrictErrors: true}
	watchCtx, stopWatches := context.WithCancel(context.Background())
	return &DNS{
		config:      config,
		port:        strconv.Itoa(config.Port),
		lookup:      resolver.LookupNetIP,
		watchCtx:    watchCtx,
		stopWatches: stopWatches,
	}, nil
}

// Resolve 返回按 URL 排序且去重的 IPv4 和 IPv6 后端，供上游继续检查就绪。
func (d *DNS) Resolve(ctx context.Context, serviceName string) ([]string, error) {
	if serviceName == "" {
		return nil, fmt.Errorf("%w: DNS service name required", ErrInvalidConfig)
	}
	ctx, cancel := context.WithTimeout(ctx, d.config.Timeout)
	defer cancel()
	return d.resolve(ctx, serviceName)
}

func (d *DNS) resolve(ctx context.Context, serviceName string) ([]string, error) {
	addresses, err := d.lookup(ctx, "ip", serviceName)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
			return nil, ErrServiceNotFound
		}
		return nil, err
	}
	if len(addresses) == 0 {
		return nil, ErrNoInstances
	}

	backends := make([]string, 0, len(addresses))
	for _, address := range addresses {
		backends = append(backends, d.config.Scheme+"://"+net.JoinHostPort(address.Unmap().String(), d.port))
	}
	slices.Sort(backends)
	return slices.Compact(backends), nil
}

// Watch 从首次查询开始持续轮询，即使服务暂时不可解析。
func (d *DNS) Watch(ctx context.Context, serviceName string) (<-chan []string, error) {
	if serviceName == "" {
		return nil, fmt.Errorf("%w: DNS service name required", ErrInvalidConfig)
	}
	return startBackendListWatch(ctx, d.watchCtx, serviceName, d.resolve, d.config.PollInterval, d.config.Timeout, true)
}

// Register 返回 ErrNotSupported，DNS 记录由部署环境管理。
func (d *DNS) Register(context.Context, Instance) error {
	return ErrNotSupported
}

// Deregister 返回 ErrNotSupported，DNS 记录由部署环境管理。
func (d *DNS) Deregister(context.Context, string) error {
	return ErrNotSupported
}

// Health 返回 ErrNotSupported，DNS 记录由部署环境管理。
func (d *DNS) Health(context.Context, string, bool) error {
	return ErrNotSupported
}

// Close 停止所有 Watch 轮询。
func (d *DNS) Close() error {
	d.stopWatches()
	return nil
}
