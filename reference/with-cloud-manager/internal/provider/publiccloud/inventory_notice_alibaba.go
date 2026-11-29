package publiccloud

import "strings"

func alibabaInventoryNotice(event noticeObject, region, owner string) (string, error) {
	if event.text("specversion") != "1.0" || event.text("source") != "acs.ecs" ||
		event.text("type") != "ecs:Instance:StateChange" {
		return "", ErrInvalidInventoryNotice
	}
	if event.text("aliyunaccountid") != owner || !event.matchesIfPresent("aliyunoriginalaccountid", owner) {
		return "", ErrForeignInventoryNotice
	}
	// The delivery region may differ from the resource region; the inventory scope uses the resource region from the event topic.
	subject := strings.Replace(event.text("subject"), "acs:ecs:", "acs.ecs:", 1)
	parts := strings.SplitN(subject, ":", 4)
	if len(parts) != 4 || parts[0] != "acs.ecs" || parts[3] == "" {
		return "", ErrInvalidInventoryNotice
	}
	if parts[1] != region || parts[2] != owner {
		return "", ErrForeignInventoryNotice
	}
	return event.text("id"), nil
}
