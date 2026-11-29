package delivery

import (
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"

	"with-cloud-manager/internal/pgstandby"
)

type archiveSyncWaits struct {
	active sync.Map // *pgconn.PgConn -> *atomic.Bool
}

func OpenAdmissionArchive(config pgx.ConnConfig, standbyConfig *pgx.ConnConfig) AdmissionArchive {
	waits := &archiveSyncWaits{}
	previousNotice := config.OnNotice
	config.OnNotice = func(conn *pgconn.PgConn, notice *pgconn.Notice) {
		// PostgreSQL 取消同步等待时可以只发送通用警告并返回 COMMIT。
		if notice.SeverityUnlocalized == "WARNING" {
			if value, ok := waits.active.Load(conn); ok {
				value.(*atomic.Bool).Store(true)
			}
		}
		if previousNotice != nil {
			previousNotice(conn, notice)
		}
	}
	db := stdlib.OpenDB(config)
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(4)
	archive := AdmissionArchive{db: db, syncWaits: waits}
	if standbyConfig != nil {
		archive.standby = pgstandby.Open(*standbyConfig)
	}
	return archive
}

func (a AdmissionArchive) Close() error {
	err := a.db.Close()
	if a.standby != nil {
		return errors.Join(err, a.standby.Close())
	}
	return err
}

func (w *archiveSyncWaits) watch(conn *sql.Conn, interrupted *atomic.Bool) (func(), error) {
	var physical *pgconn.PgConn
	if err := conn.Raw(func(driverConn any) error {
		driver, ok := driverConn.(*stdlib.Conn)
		if !ok {
			return errors.New("operation admission archive requires a PostgreSQL connection")
		}
		physical = driver.Conn().PgConn()
		w.active.Store(physical, interrupted)
		return nil
	}); err != nil {
		return nil, err
	}
	return func() { w.active.Delete(physical) }, nil
}
