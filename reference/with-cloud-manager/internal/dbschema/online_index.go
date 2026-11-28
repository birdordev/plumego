package dbschema

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// OnlineIndex describes a resumable concurrent index migration. Definition holds the USING clause and any applicable WHERE predicate.
type OnlineIndex struct {
	Name, Table, Definition string
	Conflict                error
}

type onlineIndexState struct {
	schema                  string
	exists, matches, usable bool
}

func (index OnlineIndex) Ensure(ctx context.Context, conn *sql.Conn) error {
	state, err := index.readState(ctx, conn)
	if err != nil {
		return err
	}
	if state.exists && !state.matches {
		return index.Conflict
	}
	if state.usable {
		return nil
	}
	if state.exists {
		// After an interrupted build the staging index may be in the system catalog; rebuild it.

		qualified := pgx.Identifier{state.schema, index.Name}.Sanitize()
		if _, err := conn.ExecContext(ctx, "DROP INDEX CONCURRENTLY "+qualified); err != nil {
			return err
		}
	}
	table := pgx.Identifier{state.schema, index.Table}.Sanitize()
	name := pgx.Identifier{index.Name}.Sanitize()
	statement := "CREATE INDEX CONCURRENTLY " + name + " ON " + table + index.Definition
	if _, err := conn.ExecContext(ctx, statement); err != nil {
		return err
	}
	state, err = index.readState(ctx, conn)
	if err == nil && (!state.matches || !state.usable) {
		return fmt.Errorf("index %s did not become usable", index.Name)
	}
	return err
}

func (index OnlineIndex) readState(ctx context.Context, conn *sql.Conn) (onlineIndexState, error) {
	var state onlineIndexState
	err := conn.QueryRowContext(ctx, `SELECT ns.nspname, candidate.oid IS NOT NULL,
		COALESCE(i.indrelid=target.oid AND NOT i.indisunique
			AND right(pg_get_indexdef(i.indexrelid),length($3::text))=$3,false),
		COALESCE(i.indisvalid AND i.indisready AND i.indislive,false)
		FROM pg_class target JOIN pg_namespace ns ON ns.oid=target.relnamespace
		LEFT JOIN pg_class candidate ON candidate.relnamespace=target.relnamespace AND candidate.relname=$1
		LEFT JOIN pg_index i ON i.indexrelid=candidate.oid
		WHERE target.oid=to_regclass($2)`, index.Name, index.Table, index.Definition).
		Scan(&state.schema, &state.exists, &state.matches, &state.usable)
	return state, err
}
