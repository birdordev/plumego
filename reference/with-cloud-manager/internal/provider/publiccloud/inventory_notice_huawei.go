package publiccloud

import (
	"encoding/json"
	"strings"
)

func huaweiInventoryNotice(event noticeObject, region, remote string) (string, error) {
	owner, project, ok := strings.Cut(remote, ":")
	if !ok || owner == "" || project == "" {
		return "", ErrForeignInventoryNotice
	}
	trace, err := parseNoticeObject(event["cts"])
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(trace.text("service_type"), "ecs") ||
		(trace.text("resource_type") != "ecs" && trace.text("resource_type") != "vm") {
		return "", ErrInvalidInventoryNotice
	}
	switch trace.text("trace_name") {
	case "createServer", "createServerV2", "createServerV21", "deleteServer", "deleteServerV2", "deleteServerV21",
		"deleteVmByNative", "startServer", "stopServer", "rebootServer":
	default:
		return "", ErrInvalidInventoryNotice
	}
	var code int
	if json.Unmarshal(trace["code"], &code) != nil || code < 200 || code > 299 {
		return "", ErrInvalidInventoryNotice
	}
	reportedOwner := trace.text("domain_id")
	if _, exists := trace["domain_id"]; !exists {
		user, _ := parseNoticeObject(trace["user"])
		domain, _ := parseNoticeObject(user["domain"])
		reportedOwner = domain.text("id")
	}
	if reportedOwner != owner || !trace.matchesIfPresent("project_id", project) || !trace.matchesIfPresent("region", region) {
		return "", ErrForeignInventoryNotice
	}
	return trace.text("trace_id"), nil
}
