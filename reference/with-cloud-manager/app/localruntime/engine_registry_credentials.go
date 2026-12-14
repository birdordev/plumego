package localruntime

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"with-cloud-manager/app/delivery"
)

var errRegistryCredential = errors.New("registry credential is unavailable or invalid")
var registryDNSLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func registryAuthority(reference string) string {
	authority, _, explicit := strings.Cut(reference, "/")
	if !explicit || authority != "localhost" && !strings.ContainsAny(authority, ".:") {
		return ""
	}
	host, port, hasPort := strings.Cut(authority, ":")
	if len(host) > 253 {
		return ""
	}
	for _, label := range strings.Split(host, ".") {
		if !registryDNSLabel.MatchString(label) {
			return ""
		}
	}
	if hasPort {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 || strconv.Itoa(number) != port {
			return ""
		}
	}
	return authority
}

func (p PodmanResourceProfile) validRegistryCredentials() bool {
	if len(p.RegistryCredentials) == 0 {
		return true
	}
	authorities := make(map[string]bool, len(p.Images))
	for _, image := range p.Images {
		authority := registryAuthority(image)
		if authority == "" && (p.RegistryCredentials["docker.io"] != "" || p.RegistryCredentials["index.docker.io"] != "") {
			return false
		}
		authorities[authority] = true
	}
	for authority, file := range p.RegistryCredentials {
		if authority == "" || !authorities[authority] || !cleanAbsolute(file) {
			return false
		}
	}
	return true
}

type registryCredential struct {
	Registry string `json:"registry"`
	Username string `json:"username"`
	Password string `json:"password"`
}

func (p resourceEngine) readRegistryCredential(target engineResourceTarget) (registryCredential, error) {
	if target.registry == "" {
		return registryCredential{}, nil
	}
	if target.registry != registryAuthority(target.name) {
		return registryCredential{}, errRegistryCredential
	}
	return readRegistryCredential(target.registry, p.RegistryCredentials[target.registry])
}

func readRegistryCredential(registry, file string) (registryCredential, error) {
	var credential registryCredential
	if registry == "" || !cleanAbsolute(file) ||
		delivery.DecodeFile(file, &credential) != nil || credential.Registry != registry ||
		!validRegistryCredentialValue(credential.Username, 256) || strings.ContainsRune(credential.Username, ':') ||
		!validRegistryCredentialValue(credential.Password, 4096) {
		return registryCredential{}, errRegistryCredential
	}
	return credential, nil
}

func (p resourceEngine) pullAuthorization(target engineResourceTarget) (string, error) {
	credential, err := p.readRegistryCredential(target)
	if err != nil || credential.Registry == "" {
		return "", err
	}
	return credential.authorization()
}

func (credential registryCredential) authorization() (string, error) {
	server := credential.Registry
	if server == "docker.io" || server == "index.docker.io" {
		server = "https://index.docker.io/v1/"
	}
	data, err := json.Marshal(struct {
		Username      string `json:"username"`
		Password      string `json:"password"`
		ServerAddress string `json:"serveraddress"`
	}{credential.Username, credential.Password, server})
	if err != nil {
		return "", errRegistryCredential
	}
	return base64.URLEncoding.EncodeToString(data), nil
}

func validRegistryCredentialValue(value string, limit int) bool {
	return value != "" && len(value) <= limit &&
		strings.IndexFunc(value, func(r rune) bool { return r < 32 || r == 127 }) < 0
}
