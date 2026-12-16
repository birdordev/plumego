package migrations

import _ "embed"

//go:embed sql/local_website_certificate_history.sql
var localWebsiteCertificateHistorySQL string

func LocalWebsiteCertificateHistory() string { return localWebsiteCertificateHistorySQL }
