package consolehttp

import (
	"bufio"
	"context"
	"net"
	"net/http"
)

type nativeRelayWriter struct {
	http.ResponseWriter
	ctx       context.Context
	stopClose func() bool
}

func (w *nativeRelayWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *nativeRelayWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if err := w.ctx.Err(); err != nil {
		return nil, nil, err
	}
	conn, buffered, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err != nil {
		return nil, nil, err
	}
	// 反向代理负责关闭厂商侧。关闭浏览器侧才能解除两条转发路径都在等待浏览器的情况。
	w.stopClose = context.AfterFunc(w.ctx, func() { _ = conn.Close() })
	return conn, buffered, nil
}

func (w *nativeRelayWriter) stopWatching() {
	if w.stopClose != nil {
		w.stopClose()
	}
}
