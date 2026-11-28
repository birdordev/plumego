package publiccloud

import (
	"regexp"
	"strings"
)

var tencentNoticeInstance = regexp.MustCompile(`^ins-[A-Za-z0-9]+$`)

func tencentInventoryNotice(event noticeObject, region, owner string) (string, error) {
	if event.text("source") != "cvm.cloud.tencent" || !strings.HasPrefix(event.text("type"), "cvm:ErrorEvent:") ||
		event.text("type") == "cvm:ErrorEvent:" {
		return "", ErrInvalidInventoryNotice
	}
	if event.text("region") != region {
		return "", ErrForeignInventoryNotice
	}
	subject := event.text("subject")
	if tencentNoticeInstance.MatchString(subject) {
		return event.text("id"), nil
	}
	qcs := strings.SplitN(subject, ":", 6)
	if len(qcs) != 6 || qcs[0] != "qcs" || qcs[1] != "" || qcs[2] != "cvm" ||
		!strings.HasPrefix(qcs[5], "instance/") || !tencentNoticeInstance.MatchString(strings.TrimPrefix(qcs[5], "instance/")) {
		return "", ErrInvalidInventoryNotice
	}
	if qcs[3] != region || qcs[4] != "uin/"+owner {
		return "", ErrForeignInventoryNotice
	}
	return event.text("id"), nil
}
