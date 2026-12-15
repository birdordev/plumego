package delivery

// NativeLNMPConfigDiff 只公布已核对的变更类别，私有配置及路径留在站点。
type NativeLNMPConfigDiff struct {
	DocumentRoot           bool `json:"document_root,omitempty"`
	ConfigurationDirectory bool `json:"configuration_directory,omitempty"`
	NginxConfiguration     bool `json:"nginx_configuration,omitempty"`
	PHPFPMConfiguration    bool `json:"php_fpm_configuration,omitempty"`
	MySQLConfiguration     bool `json:"mysql_configuration,omitempty"`
	NginxUnit              bool `json:"nginx_unit,omitempty"`
	PHPFPMUnit             bool `json:"php_fpm_unit,omitempty"`
	MySQLUnit              bool `json:"mysql_unit,omitempty"`
	AccessLog              bool `json:"access_log,omitempty"`
	NginxBinary            bool `json:"nginx_binary,omitempty"`
	PHPBinary              bool `json:"php_binary,omitempty"`
	MySQLBinary            bool `json:"mysql_binary,omitempty"`
	PHPINI                 bool `json:"php_ini,omitempty"`
}

func compareNativeLNMPConfiguration(candidate, previous NativeLNMPProfile) NativeLNMPConfigDiff {
	after := candidate.render()
	var before map[string]string
	if previous.Name != "" {
		before = previous.render()
	}
	prefix := "plumego-lnmp-" + candidate.Name
	return NativeLNMPConfigDiff{
		DocumentRoot:           candidate.Content != previous.Content,
		ConfigurationDirectory: candidate.Config != previous.Config,
		NginxConfiguration:     after["nginx.conf"] != before["nginx.conf"],
		PHPFPMConfiguration:    after["php-fpm.conf"] != before["php-fpm.conf"],
		MySQLConfiguration:     after["mysql.cnf"] != before["mysql.cnf"],
		NginxUnit:              after[prefix+"-nginx.service"] != before[prefix+"-nginx.service"],
		PHPFPMUnit:             after[prefix+"-php.service"] != before[prefix+"-php.service"],
		MySQLUnit:              after[prefix+"-mysql.service"] != before[prefix+"-mysql.service"],
		AccessLog:              candidate.StructuredAccessLog != previous.StructuredAccessLog,
		NginxBinary:            candidate.Nginx != previous.Nginx,
		PHPBinary:              candidate.PHP != previous.PHP,
		MySQLBinary:            candidate.MySQL != previous.MySQL,
		PHPINI:                 nativeLNMPPHPINIChanged(candidate.PHPINI, previous.PHPINI),
	}
}

func nativeLNMPPHPINIChanged(candidate, previous *NativeLNMPBinary) bool {
	if candidate == nil || previous == nil {
		return candidate != previous
	}
	return *candidate != *previous
}
