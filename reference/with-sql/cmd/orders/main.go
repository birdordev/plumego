// The order demo binds to loopback and can persist jobs in a dedicated file.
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
	"github.com/birdordev/plumego/middleware/httpmetrics"
	"github.com/birdordev/plumego/middleware/timeout"
	"github.com/birdordev/plumego/security/authn"
	_ "modernc.org/sqlite"
	"with-sql/internal/orders"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

// Only emit bounded route patterns and numeric response data.
type orderLog struct{ logger *log.Logger }

func (o orderLog) ObserveHTTP(_ context.Context, _, route string, status, size int, _ time.Duration) {
	o.logger.Printf("route=%q status=%d bytes=%d", route, status, size)
}

func configureOrders(app *core.App, service orders.Service, logger *log.Logger) error {
	if err := app.Use(httpmetrics.MiddlewareWithRouteLabels(orderLog{logger}), timeout.Middleware(timeout.Config{Timeout: 5 * time.Second})); err != nil {
		return err
	}
	if err := service.Register(app); err != nil {
		return err
	}
	if err := service.RegisterCancellation(app); err != nil {
		return err
	}
	return service.RegisterJobs(app)
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	token := strings.TrimSpace(os.Getenv("ORDER_API_TOKEN"))
	if token == "" {
		return errors.New("ORDER_API_TOKEN is required")
	}
	auth := authn.StaticToken(token)
	path := os.Getenv("ORDER_DB_PATH")
	if path == "" {
		path = ":memory:"
	}
	// Allow short writer conflicts with another process using this file.
	if path != ":memory:" {
		separator := "?"
		if strings.Contains(path, "?") {
			separator = "&"
		}
		path += separator + "_pragma=busy_timeout(1000)"
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := orders.Migrate(ctx, db); err != nil {
		return err
	}
	if err := orders.MigrateJobs(ctx, db); err != nil {
		return err
	}
	if err := seed(ctx, db); err != nil {
		return err
	}
	service := orders.Service{DB: db, Identify: func(r *http.Request) (string, bool) {
		_, err := auth.Authenticate(r)
		return "alice", err == nil
	}}
	cfg := core.DefaultConfig()
	cfg.Addr = "127.0.0.1:8097"
	app := core.New(cfg, core.AppDependencies{})
	if err := configureOrders(app, service, log.Default()); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		done <- orders.RunWorker(ctx, db)
		stop()
	}()
	err = app.RunContext(ctx, 5*time.Second)
	stop()
	workerErr := <-done
	if errors.Is(workerErr, context.Canceled) {
		return err
	}
	return errors.Join(err, workerErr)
}

func seed(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM orders").Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		if _, err := tx.ExecContext(ctx, "INSERT INTO order_members VALUES ('red','alice','operator'); INSERT INTO orders VALUES ('red',1,'open'),('red',2,'completed'),('blue',1,'open')"); err != nil {
			return err
		}
	}
	return tx.Commit()
}
