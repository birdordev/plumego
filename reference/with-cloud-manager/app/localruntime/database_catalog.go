package localruntime

import (
	"strings"
	"time"
	"unicode/utf8"
)

const PostgresCatalogMigration = "0466_local_postgres_catalog_reads"
const databaseCatalogPageSize = 50
const PostgresAccessCatalogMigration = "0467_local_postgres_access_catalog"
const PostgresAccessDetailsMigration = "0468_local_postgres_access_details"
const MySQLCatalogMigration = "0469_local_mysql_catalog"
const MySQLGrantCatalogMigration = "0470_local_mysql_grant_catalog"
const MySQLRoleCatalogMigration = "0471_local_mysql_role_catalog"
const MySQLObjectGrantCatalogMigration = "0472_local_mysql_object_grant_catalog"

type databaseCatalogInput struct {
	databaseCatalogSelection
	Instance string `json:"instance"`
	Filter   string `json:"filter,omitempty"`
	Previous string `json:"previous,omitempty"`
}

type databaseCatalogPage struct {
	MySQLObjectGrants *MySQLObjectGrantPage      `json:"mysql_object_grants,omitempty"`
	MySQLRoleAccess   *MySQLRoleAccess           `json:"mysql_role_access,omitempty"`
	MySQLGrants       *[]MySQLSchemaGrant        `json:"mysql_grants,omitempty"`
	MySQLDatabases    *[]MySQLDatabase           `json:"mysql_databases,omitempty"`
	Databases         []PostgresDatabase         `json:"databases"`
	Roles             *[]postgresRole            `json:"roles,omitempty"`
	Grants            *[]postgresGrant           `json:"grants,omitempty"`
	Memberships       *[]postgresMembership      `json:"memberships,omitempty"`
	Effective         *[]postgresEffectiveAccess `json:"effective,omitempty"`
	More              bool                       `json:"more"`
}

type databaseCatalogRead struct {
	ID        string               `json:"id"`
	Status    string               `json:"status"`
	ExpiresAt time.Time            `json:"expires_at"`
	Page      *databaseCatalogPage `json:"page,omitempty"`
}

type databaseCatalogWork struct {
	databaseCatalogSelection
	ID         string `json:"id"`
	Instance   string `json:"instance"`
	Generation string `json:"generation"`
	Filter     string `json:"filter"`
	After      string `json:"after"`
	Lease      string `json:"lease"`
}

type databaseCatalogClaim struct {
	Work *databaseCatalogWork `json:"work,omitempty"`
}

type databaseCatalogReceipt struct {
	Lease  string               `json:"lease"`
	Status string               `json:"status"`
	Page   *databaseCatalogPage `json:"page,omitempty"`
}

func (input databaseCatalogInput) valid() bool {
	return input.databaseCatalogSelection.valid() && protectionScheduleName.MatchString(input.Instance) && input.validFilter(input.Filter) &&
		(input.Previous == "" || validConnectorPreflightLease(input.Previous))
}

func validDatabaseCatalogText(text string) bool {
	return len(text) <= 256 && utf8.ValidString(text) && !strings.ContainsRune(text, 0)
}

func (selection databaseCatalogSelection) mysql() bool {
	return selection.kind() == mysqlDatabasesView || selection.kind() == mysqlGrantsView || selection.kind() == mysqlRoleAccessView || selection.kind() == mysqlObjectGrantsView
}

func (selection databaseCatalogSelection) validFilter(filter string) bool {
	if selection.kind() == mysqlRoleAccessView || selection.kind() == mysqlObjectGrantsView {
		return validMySQLRoleAccount(filter)
	}
	return validDatabaseCatalogText(filter)
}

func (work databaseCatalogWork) validAfter() bool {
	if work.kind() == mysqlObjectGrantsView {
		return work.After == "" || mysqlObjectGrantCursor.MatchString(work.After)
	}
	if work.kind() == mysqlGrantsView || work.kind() == mysqlRoleAccessView {
		return work.After == "" || mysqlGrantCursorPattern.MatchString(work.After)
	}
	return validDatabaseCatalogText(work.After)
}
