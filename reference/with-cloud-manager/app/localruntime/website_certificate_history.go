package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/migrations"
)

const WebsiteCertificateHistoryMigration = "0482_local_website_certificate_history"
const websiteCertificateHistoryRoute = websiteCertificatesRoute + "/history"

func listWebsiteCertificateHistory(ctx context.Context, store Store, r *http.Request, req request) (any, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	source := query.Get("source")
	if err != nil || r.ContentLength != 0 || len(query) != 1 || len(query["source"]) != 1 || !websiteCertificateSourceName.MatchString(source) {
		return nil, ErrInvalid
	}
	result := []WebsiteCertificateReport{}
	err = store.read(ctx, req.token, req.scope, func(tx *sql.Tx, _ identity.Scope) (retErr error) {
		if _, err := readConnector(ctx, tx, req.scope, req.id); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, migrations.LocalWebsiteCertificateHistory(), req.scope.Tenant, req.scope.Project, req.id, source)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			report := WebsiteCertificateReport{Source: source}
			var sites []byte
			if err := rows.Scan(&report.ObservedAt, &report.Available, &report.MinimumHours, &report.Gateway, &report.Version, &sites); err != nil {
				return err
			}
			if err := json.Unmarshal(sites, &report.Sites); err != nil {
				return err
			}
			result = append(result, report)
		}
		return rows.Err()
	})
	return result, err
}
