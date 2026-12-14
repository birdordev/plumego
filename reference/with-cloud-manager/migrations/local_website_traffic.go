package migrations

import _ "embed"

//go:embed sql/local_website_traffic_apply.sql
var localWebsiteTrafficApplySQL string

//go:embed sql/local_website_traffic_history.sql
var localWebsiteTrafficHistorySQL string

func LocalWebsiteTrafficApply() string { return localWebsiteTrafficApplySQL }

func LocalWebsiteTrafficHistory() string { return localWebsiteTrafficHistorySQL }

//go:embed sql/local_website_traffic_alerts.sql
var localWebsiteTrafficAlertsSQL string

func LocalWebsiteTrafficAlerts() string { return localWebsiteTrafficAlertsSQL }

//go:embed sql/local_website_traffic_daily_history.sql
var localWebsiteTrafficDailyHistorySQL string

//go:embed sql/local_website_traffic_daily_routes.sql
var localWebsiteTrafficDailyRoutesSQL string

func LocalWebsiteTrafficDailyHistory() string { return localWebsiteTrafficDailyHistorySQL }

func LocalWebsiteTrafficDailyRoutes() string { return localWebsiteTrafficDailyRoutesSQL }

//go:embed sql/local_website_gateway_rules_apply.sql
var localWebsiteGatewayRulesApplySQL string

func LocalWebsiteGatewayRulesApply() string { return localWebsiteGatewayRulesApplySQL }
