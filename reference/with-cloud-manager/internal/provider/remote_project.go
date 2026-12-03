package provider

import "regexp"

var (
	tencentProjectID = regexp.MustCompile(`^(0|[1-9][0-9]{0,18})$`)
	alibabaGroupID   = regexp.MustCompile(`^rg-[a-zA-Z0-9]{1,64}$`)
	huaweiProjectID  = regexp.MustCompile(`^[a-f0-9]{32}$`)
)

func RemoteProjectKind(vendor string) string {
	switch vendor {
	case TencentCVM:
		return "tencent_project"
	case AlibabaECS:
		return "alibaba_resource_group"
	case HuaweiECS:
		return "huawei_iam_project"
	default:
		return ""
	}
}

func ValidRemoteProject(vendor, id string) bool {
	switch vendor {
	case TencentCVM:
		return tencentProjectID.MatchString(id)
	case AlibabaECS:
		return alibabaGroupID.MatchString(id)
	case HuaweiECS:
		return huaweiProjectID.MatchString(id)
	default:
		return false
	}
}
