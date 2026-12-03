package provider

import (
	"regexp"
	"strings"
)

var siteAnchorUID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

func KubernetesSiteIdentity(site, anchorUID string) (string, bool) {
	if !ValidWorkloadNamespace(site) || site == "global" || !siteAnchorUID.MatchString(anchorUID) {
		return "", false
	}
	return KubernetesSite + ":" + anchorUID + ":" + site, true
}

func KubernetesSiteCoordinates(remote string) (site, anchorUID string, ok bool) {
	rest, found := strings.CutPrefix(remote, KubernetesSite+":")
	if !found {
		return "", "", false
	}
	anchorUID, site, _ = strings.Cut(rest, ":")
	_, ok = KubernetesSiteIdentity(site, anchorUID)
	return site, anchorUID, ok
}
