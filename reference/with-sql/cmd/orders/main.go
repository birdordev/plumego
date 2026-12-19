// 订单演示仅绑定本机，启动时创建独立的内存数据库。
package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/birdordev/plumego/core"
	"github.com/birdordev/plumego/security/authn"
	_ "modernc.org/sqlite"
	"with-sql/internal/orders"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	token := strings.TrimSpace(os.Getenv("ORDER_API_TOKEN"))
	if token == "" {
		return errors.New("ORDER_API_TOKEN is required")
	}
	auth := authn.StaticToken(token)
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := orders.Migrate(ctx, db); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO order_members VALUES ('red','alice','operator'); INSERT INTO orders VALUES ('red',1,'open'),('red',2,'completed'),('blue',1,'open')"); err != nil {
		return err
	}
	service := orders.Service{DB: db, Identify: func(r *http.Request) (string, bool) {
		_, err := auth.Authenticate(r)
		return "alice", err == nil
	}}
	cfg := core.DefaultConfig()
	cfg.Addr = "127.0.0.1:8097"
	app := core.New(cfg, core.AppDependencies{})
	if err := service.Register(app); err != nil {
		return err
	}
	if err := service.RegisterCancellation(app); err != nil {
		return err
	}
	return app.RunContext(ctx, 5*time.Second)
}
