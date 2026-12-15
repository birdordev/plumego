package delivery

import (
	"encoding/json"
	"errors"
	"strings"
)

const lnmpRoot = "/var/www/html"
const lnmpRootSecrets = "/run/site-mysql-root"

type LNMP struct {
	PHPImage        string `json:"php_image"`
	ContentVolume   string `json:"content_volume"`
	RootCredentials string `json:"root_credentials"`
	AccessLogVolume string `json:"access_log_volume,omitempty"`
}

func validateLNMP(app Application) error {
	if app.LNMP == nil || app.Database == nil || !app.Database.valid() || app.Port != 8080 || app.HealthPath != "/readyz" || app.Title != "" {
		return errors.New("lnmp requires nginx port 8080, /readyz, PHP and MySQL configuration")
	}
	lnmp, db := app.LNMP, app.Database
	if !imagePattern.MatchString(lnmp.PHPImage) || !namePattern.MatchString(lnmp.ContentVolume) ||
		!namePattern.MatchString(lnmp.RootCredentials) || db.User == "root" ||
		db.Name == "mysql" || db.Name == "sys" || db.Name == "performance_schema" || db.Name == "information_schema" {
		return errors.New("invalid lnmp image, site volume or MySQL identity")
	}
	volumes := map[string]bool{lnmp.ContentVolume: true, lnmp.RootCredentials: true, db.Credentials: true, app.Name + "-mysql": true}
	if len(volumes) != 4 {
		return errors.New("lnmp content, credentials and data require distinct volumes")
	}
	if lnmp.AccessLogVolume != "" && (volumes[lnmp.AccessLogVolume] || !namePattern.MatchString(lnmp.AccessLogVolume)) {
		return errors.New("lnmp access logs require a distinct volume")
	}
	return nil
}

const lnmpNginxTemplate = `worker_processes 1;
pid {{runtime}}/nginx.pid;
error_log {{error_log}};
events { worker_connections 1024; }
http {
  include /etc/nginx/mime.types;
  default_type application/octet-stream;
{{access_log}}
  client_body_temp_path {{runtime}}/client_body;
  proxy_temp_path {{runtime}}/proxy;
  fastcgi_temp_path {{runtime}}/fastcgi;
  uwsgi_temp_path {{runtime}}/uwsgi;
  scgi_temp_path {{runtime}}/scgi;
  server_tokens off;
  server {
    listen {{listen}};
    root {{root}};
    index index.php index.html;
    location / { try_files $uri $uri/ =404; }
    location ~ /\. { return 404; }
    location = /readyz {
      include /etc/nginx/fastcgi_params;
      fastcgi_param SCRIPT_FILENAME {{root}}/readyz.php;
      fastcgi_pass {{php}};
    }
    location ~ \.php$ {
      try_files $uri =404;
      include /etc/nginx/fastcgi_params;
      fastcgi_param SCRIPT_FILENAME $document_root$fastcgi_script_name;
      fastcgi_pass {{php}};
    }
  }
}
`

type lnmpNginxSettings struct {
	listen, root, php, runtime, errorLog, accessLog string
}

func (s lnmpNginxSettings) render() string {
	return strings.NewReplacer("{{listen}}", s.listen, "{{root}}", s.root, "{{php}}", s.php,
		"{{runtime}}", s.runtime, "{{error_log}}", s.errorLog, "{{access_log}}", s.accessLog).Replace(lnmpNginxTemplate)
}

const lnmpNginxStart = `printf '%s' "$PLUMEGO_NGINX_CONFIG" > /tmp/site-nginx.conf
nginx -t -c /tmp/site-nginx.conf
exec nginx -c /tmp/site-nginx.conf -g 'daemon off;'`

func renderLNMP(app Application, model map[string]any, services map[string]any, web map[string]any) ([]byte, error) {
	lnmp, db := app.LNMP, app.Database
	content := volumeMount{"volume", "website", lnmpRoot, true}
	appSecret := volumeMount{"volume", "credentials", credentialsDirectory, true}
	rootSecret := volumeMount{"volume", "root-credentials", lnmpRootSecrets, true}
	password := credentialsDirectory + "/password"
	labels := map[string]string{appLabel: app.Name, ComposeApplicationVersionLabel: app.Version}
	nginx := lnmpNginxSettings{listen: "8080", root: lnmpRoot, php: "php:9000", runtime: "/tmp",
		errorLog: "/dev/stderr", accessLog: "  access_log /dev/stdout;"}
	nginxStart := lnmpNginxStart
	webVolumes := []volumeMount{content}
	web["read_only"], web["tmpfs"] = true, []string{"/tmp"}
	web["networks"] = []string{"frontend"}
	web["depends_on"] = map[string]any{"php": map[string]string{"condition": "service_healthy"}}
	web["healthcheck"] = lnmpHealth("wget", "-q", "-O", "/dev/null", "http://127.0.0.1:8080/readyz")
	services["php"] = map[string]any{
		"image": lnmp.PHPImage, "labels": labels, "restart": "unless-stopped", "volumes": []volumeMount{content, appSecret},
		"security_opt": []string{"no-new-privileges:true"}, "networks": []string{"frontend", "backend"},
		"depends_on":  map[string]any{"database": map[string]string{"condition": "service_healthy"}},
		"environment": map[string]string{"DB_HOST": "database", "DB_PORT": "3306", "DB_NAME": db.Name, "DB_USER": db.User, "DB_PASSWORD_FILE": password},
		"healthcheck": lnmpHealth("php", "-r", `exit(@fsockopen('127.0.0.1',9000)?0:1);`),
	}
	services["database"] = map[string]any{
		"image": db.Image, "labels": labels, "restart": "unless-stopped", "networks": []string{"backend"},
		"security_opt": []string{"no-new-privileges:true"},
		"environment": map[string]string{"MYSQL_DATABASE": db.Name, "MYSQL_USER": db.User,
			"MYSQL_PASSWORD_FILE": password, "MYSQL_ROOT_PASSWORD_FILE": lnmpRootSecrets + "/password"},
		"volumes":     []volumeMount{{"volume", "database", "/var/lib/mysql", false}, appSecret, rootSecret},
		"healthcheck": lnmpHealth("mysqladmin", "ping", "-h", "127.0.0.1", "--silent"),
	}
	model["networks"] = map[string]any{"frontend": map[string]bool{}, "backend": map[string]bool{"internal": true}}
	volumes := map[string]any{
		"database": map[string]string{"name": app.Name + "-mysql"}, "website": externalVolume(lnmp.ContentVolume),
		"credentials": externalVolume(db.Credentials), "root-credentials": externalVolume(lnmp.RootCredentials),
	}
	if lnmp.AccessLogVolume != "" {
		nginx.accessLog = lnmpTrafficLog(lnmpTrafficDirectory)
		nginxStart = "umask 027\n" + nginxStart
		webVolumes = append(webVolumes, volumeMount{"volume", "website-traffic", lnmpTrafficDirectory, false})
		volumes["website-traffic"] = externalVolume(lnmp.AccessLogVolume)
	}
	web["entrypoint"] = []string{"/bin/sh", "-ec", strings.ReplaceAll(nginxStart, "$", "$$")}
	web["environment"] = map[string]string{"PLUMEGO_NGINX_CONFIG": strings.ReplaceAll(nginx.render(), "$", "$$")}
	web["volumes"] = webVolumes
	model["volumes"] = volumes
	applyComposeTuning(app.Tuning, services)
	return json.MarshalIndent(model, "", "  ")
}

func lnmpHealth(args ...string) map[string]any {
	return map[string]any{"test": append([]string{"CMD"}, args...), "interval": "2s", "timeout": "2s", "retries": 30}
}

func externalVolume(name string) map[string]any {
	return map[string]any{"name": name, "external": true}
}
