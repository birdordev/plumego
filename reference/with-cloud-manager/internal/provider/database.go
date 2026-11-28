package provider

import (
	"regexp"
	"strings"
)

const (
	TencentCDB        = "tencent-cdb"
	TencentPostgreSQL = "tencent-postgresql"
	TencentSQLServer  = "tencent-sqlserver"
	AlibabaRDS        = "alibaba-rds"
	HuaweiRDS         = "huawei-rds"
)

func TencentDatabaseProduct(id string) string {
	prefix, suffix, _ := strings.Cut(id, "-")
	if suffix == "" {
		return ""
	}
	switch prefix {
	case "cdb", "cdbro", "cdbdr", "cdbaro":
		return TencentCDB
	case "postgres":
		return TencentPostgreSQL
	case "mssql", "mssqlro", "mssqldr":
		return TencentSQLServer
	default:
		return ""
	}
}

// DatabaseDetails is the inventory projection of a managed database. Connection information is not part of the asset inventory.
type DatabaseDetails struct {
	Product string `json:"product"`
	Engine  string `json:"engine"`
	Version string `json:"version,omitempty"`
}

var databaseEngine = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
var engineVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+ -]{0,95}$`)

func (o Object) ValidDatabase() bool {
	db := o.Database
	if db == nil || !o.validRegionalTopology() || !databaseEngine.MatchString(db.Engine) ||
		(db.Version != "" && !engineVersion.MatchString(db.Version)) ||
		o.Snapshot != nil || o.LoadBalancer != nil || o.Cache != nil || o.Cluster != nil {
		return false
	}
	switch db.Product {
	case TencentCDB:
		if db.Engine != "mysql" {
			return false
		}
	case TencentPostgreSQL:
		if db.Engine != "postgresql" {
			return false
		}
	case TencentSQLServer:
		if db.Engine != "sqlserver" {
			return false
		}
	case AlibabaRDS, HuaweiRDS:
	default:
		return false
	}
	return true
}
