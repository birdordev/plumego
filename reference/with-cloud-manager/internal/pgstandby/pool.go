package pgstandby

import (
	"context"
	"database/sql"
	"database/sql/driver"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

const DurableRead = "pg_is_in_recovery() AND current_setting('fsync')='on'"

func Open(config pgx.ConnConfig) *sql.DB {
	config.ValidateConnect = pgconn.ValidateConnectTargetSessionAttrsStandby
	db := stdlib.OpenDB(config, stdlib.OptionResetSession(func(_ context.Context, conn *pgx.Conn) error {
		if conn.PgConn().ParameterStatus("in_hot_standby") == "off" {
			return driver.ErrBadConn
		}
		return nil
	}))
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(4)
	return db
}
