package pgretry

import (
	"context"
	"database/sql/driver"
	"errors"
	"io"
	"net"

	"github.com/jackc/pgx/v5/pgconn"
)

// Retryable 只识别可在数据库恢复后重试的连接和事务错误。
func Retryable(err error) bool {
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
