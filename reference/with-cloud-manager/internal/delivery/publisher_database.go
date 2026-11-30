package delivery

import (
	"context"
	"database/sql/driver"
	"errors"
	"io"
	"net"
	"time"

	"github.com/birdordev/plumego/x/messaging/webhook"
	"github.com/jackc/pgx/v5/pgconn"
)

func (p *Publisher) settleDelivery(ctx context.Context, c claim, result settlement) error {
	cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), publisherQueryTimeout)
	defer stop()
	for attempt := 1; ; attempt++ {
		// 重试同一租约的结算。已经提交或被接管的租约不会再次更新。
		_, err := p.store.settle(cleanup, c, result)
		if !retryablePublisherDatabaseError(err) ||
			!waitPublisher(cleanup, publisherDatabaseDelay(attempt, 100*time.Millisecond, 500*time.Millisecond)) {
			return err
		}
	}
}

func retryablePublisherDatabaseError(err error) bool {
	var server *pgconn.PgError
	if errors.As(err, &server) {
		switch server.Code {
		case "08000", "08001", "08003", "08006", "08007", // 连接中断或事务结果未知
			"25006",                   // 只读主库切换窗口
			"40001", "40P01", "55P03", // 事务冲突或锁不可用
			"53300", "57014", "57P01", "57P02", "57P03": // 连接容量、查询中断、关闭与恢复
			return true
		}
		return false
	}
	var network *net.OpError
	return errors.Is(err, driver.ErrBadConn) || errors.Is(err, pgconn.ErrConnClosed) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) ||
		pgconn.Timeout(err) || errors.As(err, &network)
}

func publisherDatabaseDelay(attempt int, base, maximum time.Duration) time.Duration {
	now := time.Now()
	return min(maximum, webhook.NextBackoff(now, attempt, base, maximum).Sub(now))
}

func waitPublisher(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}
