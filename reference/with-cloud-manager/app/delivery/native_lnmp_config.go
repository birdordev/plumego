package delivery

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

func nativeLNMPHealthURL(port int) string { return fmt.Sprintf("http://127.0.0.1:%d/readyz", port) }

func (p NativeLNMPProfile) render() map[string]string {
	prefix := "plumego-lnmp-" + p.Name
	nginxRun, phpRun, mysqlRun := prefix+"-nginx", prefix+"-php", prefix+"-mysql"
	config := func(name string) string { return filepath.Join(p.Config, name) }
	nginx := lnmpNginxSettings{listen: fmt.Sprintf("127.0.0.1:%d", p.WebPort), root: p.Content, php: "unix:/run/" + phpRun + "/php.sock",
		runtime: "/run/" + nginxRun, errorLog: "stderr", accessLog: "  access_log /run/" + nginxRun + "/access.log;"}
	if p.StructuredAccessLog {
		nginx.accessLog = lnmpTrafficLog(p.accessLogDirectory())
	}
	nginxConfig := nginx.render()
	if p.NginxReload {
		nginxConfig = strings.Replace(nginxConfig, "location = /readyz {", "location = /readyz {\n"+
			"      fastcgi_hide_header "+lnmpNginxRevisionHeader+";\n"+
			"      add_header "+lnmpNginxRevisionHeader+" "+p.nginxRevision()+" always;", 1)
	}
	fpm := fmt.Sprintf(`[global]
pid = /run/%s/php.pid
error_log = /run/%s/error.log
[site]
user = %s
listen = /run/%s/php.sock
listen.mode = 0600
pm = ondemand
pm.max_children = 8
pm.process_idle_timeout = 10s
clear_env = yes
catch_workers_output = yes
security.limit_extensions = .php
php_admin_flag[display_errors] = off
env[DB_HOST] = 127.0.0.1
env[DB_PORT] = %d
env[DB_NAME] = %s
env[DB_USER] = %s
env[DB_PASSWORD_FILE] = %s
`, phpRun, phpRun, p.SiteUser, phpRun, p.MySQLPort, p.Database, p.DBUser, p.Password)
	mysql := fmt.Sprintf(`[mysqld]
bind-address = 127.0.0.1
port = %d
mysqlx = OFF
skip_name_resolve = ON
datadir = %s
socket = /run/%s/mysql.sock
pid-file = /run/%s/mysql.pid
`, p.MySQLPort, p.MySQLData, mysqlRun, mysqlRun)
	nginxStart := []string{p.Nginx.Path, "-c", config("nginx.conf")}
	fpmStart := []string{p.PHP.Path, "-y", config("php-fpm.conf")}
	if p.PHPINI != nil {
		fpmStart = append([]string{"/usr/bin/env", "PHP_INI_SCAN_DIR=/dev/null"}, fpmStart...)
		fpmStart = append(fpmStart, "-c", p.PHPINI.Path)
	}
	mysqlStart := []string{p.MySQL.Path, "--defaults-file=" + config("mysql.cnf")}
	files := map[string]string{
		"nginx.conf": nginxConfig, "php-fpm.conf": fpm, "mysql.cnf": mysql,
		nginxRun + ".service": nativeLNMPUnit(nginxRun, p.SiteUser, phpRun, "", config(nginxRun+".sha256"), p.StructuredAccessLog,
			append(append([]string{}, nginxStart...), "-t"), append(nginxStart, "-g", "daemon off;")),
		phpRun + ".service": nativeLNMPUnit(phpRun, p.SiteUser, mysqlRun, "", config(phpRun+".sha256"), false,
			append(append([]string{}, fpmStart...), "-t"), append(fpmStart, "-F")),
		mysqlRun + ".service": nativeLNMPUnit(mysqlRun, p.MySQLUser, "", p.MySQLData, config(mysqlRun+".sha256"), false,
			append(append([]string{}, mysqlStart...), "--validate-config"), mysqlStart),
	}
	files[nginxRun+".sha256"] = nativeLNMPChecks(p.Nginx, config("nginx.conf"), nginxConfig)
	files[phpRun+".sha256"] = nativeLNMPChecks(p.PHP, config("php-fpm.conf"), fpm)
	if p.PHPINI != nil {
		files[phpRun+".sha256"] += p.PHPINI.SHA256 + "  " + p.PHPINI.Path + "\n"
	}
	files[mysqlRun+".sha256"] = nativeLNMPChecks(p.MySQL, config("mysql.cnf"), mysql)
	return files
}

const lnmpNginxRevisionHeader = "X-Plumego-Nginx-Revision"

func (p NativeLNMPProfile) nginxRevision() string {
	return sum([]byte(p.Name + "\x00" + p.Version + "\x00" + p.Content))
}

func nativeLNMPChecks(binary NativeLNMPBinary, config, content string) string {
	return binary.SHA256 + "  " + binary.Path + "\n" + sum([]byte(content)) + "  " + config + "\n"
}

func nativeLNMPUnit(name, user, dependency, writable, manifest string, persistentLogs bool, check, start []string) string {
	var out strings.Builder
	fmt.Fprintf(&out, "[Unit]\nDescription=Plumego %s\nAfter=network.target\n", name)
	if dependency != "" {
		fmt.Fprintf(&out, "Wants=%s.service\nAfter=%s.service\n", dependency, dependency)
	}
	fmt.Fprintf(&out, "\n[Service]\nType=exec\nUser=%s\nRuntimeDirectory=%s\nRuntimeDirectoryMode=0750\nUMask=0077\n",
		user, name)
	out.WriteString("ProtectSystem=strict\nProtectHome=read-only\nPrivateTmp=yes\nNoNewPrivileges=yes\n")
	if writable != "" {
		fmt.Fprintln(&out, "ReadWritePaths="+writable)
	}
	if persistentLogs {
		fmt.Fprintf(&out, "LogsDirectory=%s\nLogsDirectoryMode=0700\n", name)
	}
	fmt.Fprintf(&out, "ExecStartPre=/usr/bin/sha256sum --check --status %s\nExecStartPre=%s\nExecStart=%s\n",
		strconv.Quote(manifest), nativeLNMPCommand(check), nativeLNMPCommand(start))
	out.WriteString("Restart=on-failure\nRestartSec=2s\n\n[Install]\nWantedBy=multi-user.target\n")
	return out.String()
}

func nativeLNMPCommand(args []string) string {
	quoted := make([]string, 0, len(args))
	for _, arg := range args {
		quoted = append(quoted, unitArgument(arg))
	}
	return ":" + strings.Join(quoted, " ")
}
