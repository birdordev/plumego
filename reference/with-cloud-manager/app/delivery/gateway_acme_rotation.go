package delivery

import "strings"

type gatewayACMERotation struct {
	previousPolicy     []byte
	previousEnrollment string
}

func (a gatewayACME) withAccountRotation(path string) (gatewayACME, error) {
	var profile GatewayACMEProfile
	if !safeAbsolute(path) || a.ingress == nil || DecodeFile(path, &profile) != nil ||
		profile.Version == a.profile.Version || profile.Gateway != a.profile.Gateway || profile.Domain != a.profile.Domain ||
		profile.Directory != a.profile.Directory || profile.AuthorityCA != a.profile.AuthorityCA ||
		profile.Ingress == nil || *profile.Ingress != *a.profile.Ingress {
		return gatewayACME{}, errGatewayACME
	}
	// 读取前序策略本身即可获得其存储身份，无需遍历更早的轮换关系。
	previous, err := buildGatewayACMEProfile(profile)
	if err != nil || previous.manifest.Challenge != a.manifest.Challenge || previous.manifest.DNSProvider != a.manifest.DNSProvider ||
		previous.ingress.enrollment == a.ingress.enrollment || previous.gateway.fingerprint("") != a.gateway.fingerprint("") {
		return gatewayACME{}, errGatewayACME
	}
	a.rotation = &gatewayACMERotation{previousPolicy: previous.policy, previousEnrollment: previous.ingress.enrollment}
	a.manifest.PreviousAccountVersion = previous.profile.Version
	a.artifact = sum([]byte(strings.Join([]string{"site-acme-account-successor-v1", a.artifact, previous.artifact}, "\x00")))
	return a, nil
}
