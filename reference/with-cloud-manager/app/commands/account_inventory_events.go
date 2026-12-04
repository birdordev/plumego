package commands

import (
	"net/http"
	"net/url"
	"strconv"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/handlers/accounts"
	"with-cloud-manager/app/models"
)

func planInventoryEvent(plan *projecthttp.Request, command string, args []string) bool {
	if len(args) == 0 || !models.ValidRequestSegment(args[0]) {
		return false
	}
	account := plan.Target.JoinPath(url.PathEscape(args[0]))
	switch command {
	case "inventory-event-submit", "inventory-event-submit-native", "inventory-event-submit-redfish":
		if len(args) != 1 {
			return false
		}
		plan.Target = account.JoinPath("inventory-events")
		plan.Method, plan.Status, plan.InputLimit = http.MethodPost, http.StatusAccepted, accounts.AccountInputLimit
		switch command {
		case "inventory-event-submit-native":
			plan.Target = plan.Target.JoinPath("native")
			plan.InputLimit = accounts.AccountNativeEventInputLimit
		case "inventory-event-submit-redfish":
			plan.Target = plan.Target.JoinPath("redfish")
			plan.InputLimit = accounts.AccountRedfishEventInputLimit
		}
		return true
	}
	plan.Target = account.JoinPath("inventory-event-sources")
	if command == "inventory-event-sources" {
		query, ok := cloudAccountPageOptions(args[1:])
		if ok {
			plan.Target.RawQuery = query.Encode()
		}
		return ok
	}
	if len(args) < 2 || !models.ValidRequestSegment(args[1]) {
		return false
	}
	plan.Target = plan.Target.JoinPath(url.PathEscape(args[1]))
	if command == "inventory-event-source-get" {
		return len(args) == 2
	}
	if len(args) != 3 || (args[2] != "0" && !validTagRevision(args[2])) {
		return false
	}
	plan.Method, plan.Match, plan.InputLimit = http.MethodPut, strconv.Quote(args[2]), accounts.AccountInputLimit
	return true
}
