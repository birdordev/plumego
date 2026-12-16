package localruntime

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const mysqlObjectGrantsView = "mysql-object-grants"

var mysqlObjectGrantCursor = regexp.MustCompile(`^(column|function|procedure|table)/[0-9a-f]{2,512}/[0-9a-f]{0,512}/[0-9a-f]{0,192}/[0-9a-f]{0,510}$`)

type MySQLObjectGrantPage struct {
	Account  string             `json:"account"`
	Database string             `json:"database"`
	Entries  []MySQLObjectGrant `json:"entries"`
}

type MySQLObjectGrant struct {
	Kind          string   `json:"kind"`
	Object        string   `json:"object"`
	Column        string   `json:"column,omitempty"`
	User          string   `json:"user"`
	Host          string   `json:"host"`
	Direct        bool     `json:"direct"`
	ActiveOnLogin bool     `json:"active_on_login"`
	ViaMandatory  bool     `json:"via_mandatory"`
	Privileges    []string `json:"privileges"`
	GrantOption   bool     `json:"grant_option"`
}

func (entry MySQLObjectGrant) cursor() string {
	grant := MySQLSchemaGrant{User: entry.User, Host: entry.Host}
	return entry.Kind + "/" + hex.EncodeToString([]byte(entry.Object)) + "/" + hex.EncodeToString([]byte(entry.Column)) + "/" + grant.cursor()
}

func validMySQLObjectName(name string) bool {
	return name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 64 && !strings.ContainsRune(name, 0)
}

func (entry MySQLObjectGrant) valid(account string) bool {
	if !validMySQLObjectName(entry.Object) || !utf8.ValidString(entry.User) || !utf8.ValidString(entry.Host) ||
		strings.ContainsRune(entry.User, 0) || strings.ContainsRune(entry.Host, 0) ||
		entry.Direct != (entry.User+"@"+entry.Host == account) ||
		entry.Direct && (!entry.ActiveOnLogin || entry.ViaMandatory) ||
		entry.Privileges == nil || len(entry.Privileges) == 0 && !entry.GrantOption {
		return false
	}
	var allowed []string
	switch entry.Kind {
	case "column":
		if !validMySQLObjectName(entry.Column) {
			return false
		}
		allowed = []string{"INSERT", "REFERENCES", "SELECT", "UPDATE"}
	case "table":
		allowed = []string{"ALTER", "CREATE", "CREATE VIEW", "DELETE", "DROP", "INDEX", "INSERT", "REFERENCES", "SELECT", "SHOW VIEW", "TRIGGER", "UPDATE"}
	case "function", "procedure":
		allowed = []string{"ALTER ROUTINE", "EXECUTE"}
	default:
		return false
	}
	if entry.Kind != "column" && entry.Column != "" {
		return false
	}
	previous := ""
	for _, privilege := range entry.Privileges {
		if privilege <= previous || !slices.Contains(allowed, privilege) {
			return false
		}
		previous = privilege
	}
	return true
}

func (page MySQLObjectGrantPage) matches(database, account, after string, more bool) bool {
	if page.Database != database || page.Account != account || !validManagedMySQLDatabase(database) ||
		!validMySQLRoleAccount(account) || page.Entries == nil || !validPostgresAccessCount(len(page.Entries), more) {
		return false
	}
	for _, entry := range page.Entries {
		key := entry.cursor()
		if key <= after || !mysqlObjectGrantCursor.MatchString(key) || !entry.valid(account) {
			return false
		}
		after = key
	}
	return true
}

func queryMySQLObjectGrants(ctx context.Context, source mysqlInventorySource, work databaseCatalogWork) (*databaseCatalogPage, error) {
	if !source.ObjectGrantCatalog || !slices.Contains(source.RoleAccounts, work.Filter) {
		return nil, ErrConflict
	}
	ctx, cancel := context.WithTimeout(ctx, 16*time.Second)
	defer cancel()
	configuration, mandatory, err := readMySQLMandatoryRoles(ctx, source, work.DatabaseName)
	if err != nil {
		return nil, err
	}
	user, host, _ := strings.Cut(work.Filter, "@")
	toHex := func(value string) string { return hex.EncodeToString([]byte(value)) }
	statement := mysqlObjectGrantSQL(toHex(user), toHex(host), toHex(work.DatabaseName), toHex(work.After), toHex(configuration), hex.EncodeToString(mandatory))
	raw, err := runMySQLCommand(ctx, source, source.GrantOptions, statement)
	if err != nil {
		return nil, err
	}
	var result struct {
		ServerUUID        string `json:"server_uuid"`
		SameConfiguration bool   `json:"same_configuration"`
		AccountExists     bool   `json:"account_exists"`
		Rows              []struct {
			Kind          string `json:"kind"`
			Object        string `json:"object"`
			Column        string `json:"column"`
			User          string `json:"user"`
			Host          string `json:"host"`
			Direct        bool   `json:"direct"`
			ActiveOnLogin bool   `json:"active_on_login"`
			ViaMandatory  bool   `json:"via_mandatory"`
			Privileges    string `json:"privileges"`
			GrantOption   bool   `json:"grant_option"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || !utf8.Valid(raw) ||
		result.ServerUUID != source.ServerUUID || !result.SameConfiguration || !result.AccountExists ||
		result.Rows == nil || len(result.Rows) > databaseCatalogPageSize+1 {
		return nil, errObservation
	}
	entries := make([]MySQLObjectGrant, 0, len(result.Rows))
	for _, row := range result.Rows {
		entry := MySQLObjectGrant{Kind: row.Kind, Object: row.Object, Column: row.Column,
			User: row.User, Host: row.Host, Direct: row.Direct, ActiveOnLogin: row.ActiveOnLogin,
			ViaMandatory: row.ViaMandatory, GrantOption: row.GrantOption, Privileges: []string{}}
		if row.Privileges != "" {
			for _, value := range strings.Split(strings.ToUpper(row.Privileges), ",") {
				if value == "GRANT" {
					entry.GrantOption = true
				} else {
					entry.Privileges = append(entry.Privileges, value)
				}
			}
			slices.Sort(entry.Privileges)
		}
		entries = append(entries, entry)
	}
	slices.SortFunc(entries, func(a, b MySQLObjectGrant) int { return strings.Compare(a.cursor(), b.cursor()) })
	more := len(entries) > databaseCatalogPageSize
	page := MySQLObjectGrantPage{Account: work.Filter, Database: work.DatabaseName,
		Entries: entries[:min(databaseCatalogPageSize, len(entries))]}
	if !page.matches(work.DatabaseName, work.Filter, work.After, more) {
		return nil, errObservation
	}
	return &databaseCatalogPage{MySQLObjectGrants: &page, More: more}, nil
}
