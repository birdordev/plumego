package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
)

var nativeUser = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
var errNativeLNMP = errors.New("invalid native LNMP site profile")

type NativeLNMPBinary struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type NativeLNMPProfile struct {
	Name                string            `json:"name"`
	Version             string            `json:"version"`
	SiteUser            string            `json:"site_user"`
	MySQLUser           string            `json:"mysql_service_user"`
	Config              string            `json:"config_directory"`
	Content             string            `json:"content_directory"`
	MySQLData           string            `json:"mysql_data_directory"`
	Password            string            `json:"database_password_file"`
	Database            string            `json:"database"`
	DBUser              string            `json:"database_user"`
	WebPort             int               `json:"web_port"`
	MySQLPort           int               `json:"mysql_port"`
	Nginx               NativeLNMPBinary  `json:"nginx"`
	NginxReload         bool              `json:"nginx_reload,omitempty"`
	StructuredAccessLog bool              `json:"structured_access_log,omitempty"`
	PHP                 NativeLNMPBinary  `json:"php_fpm"`
	PHPINI              *NativeLNMPBinary `json:"php_ini,omitempty"`
	MySQL               NativeLNMPBinary  `json:"mysqld"`
}

type NativeLNMPReceipt struct {
	Name        string            `json:"name"`
	Version     string            `json:"version"`
	Destination string            `json:"destination"`
	HealthURL   string            `json:"health_url"`
	Files       map[string]string `json:"files"`
}

func PrepareNativeLNMP(ctx context.Context, profile, destination string) (_ NativeLNMPReceipt, retErr error) {
	var p NativeLNMPProfile
	if err := DecodeFile(profile, &p); err != nil {
		return NativeLNMPReceipt{}, err
	}
	if runtime.GOOS != "linux" || !p.valid(destination) {
		return NativeLNMPReceipt{}, errNativeLNMP
	}
	for _, bin := range []NativeLNMPBinary{p.Nginx, p.PHP, p.MySQL} {
		if !validUnitPath(bin.Path) || checkProjectArtifact(ctx, bin.Path, bin.SHA256, true) != nil {
			return NativeLNMPReceipt{}, errors.New("native LNMP executable digest does not match")
		}
	}
	if !p.verifyPHPINI(ctx) {
		return NativeLNMPReceipt{}, errNativeLNMP
	}
	stage, err := os.MkdirTemp(filepath.Dir(destination), ".native-lnmp-")
	if err != nil {
		return NativeLNMPReceipt{}, err
	}
	files := p.render()
	receipt := p.nativeLNMPBundleReceipt(destination, files)
	defer func() { retErr = errors.Join(retErr, os.RemoveAll(stage)) }()
	for name, content := range files {
		if err := ctx.Err(); err != nil {
			return NativeLNMPReceipt{}, err
		}
		if err := writeBundleFile(filepath.Join(stage, name), []byte(content)); err != nil {
			return NativeLNMPReceipt{}, err
		}
	}
	data, err := json.Marshal(receipt)
	if err != nil {
		return NativeLNMPReceipt{}, err
	}
	if err := writeBundleFile(filepath.Join(stage, "receipt.json"), data); err != nil {
		return NativeLNMPReceipt{}, err
	}
	if err := publishSnapshotDirectory(stage, destination); err != nil {
		return NativeLNMPReceipt{}, err
	}
	return receipt, nil
}

func (p NativeLNMPProfile) nativeLNMPBundleReceipt(destination string, files map[string]string) NativeLNMPReceipt {
	receipt := NativeLNMPReceipt{Name: p.Name, Version: p.Version, Destination: destination,
		HealthURL: nativeLNMPHealthURL(p.WebPort), Files: make(map[string]string, len(files))}
	for name, content := range files {
		receipt.Files[name] = sum([]byte(content))
	}
	return receipt
}

func (p NativeLNMPProfile) valid(destination string) bool {
	return p.validForBundle(destination, false)
}

func (p NativeLNMPProfile) validForBundle(destination string, missingDatabase bool) bool {
	if !namePattern.MatchString(p.Name) || len(p.Name) > 40 || !versionPattern.MatchString(p.Version) ||
		!nativeUser.MatchString(p.SiteUser) || p.SiteUser == "root" || p.SiteUser == "nobody" || !nativeUser.MatchString(p.MySQLUser) ||
		p.MySQLUser == "root" || p.MySQLUser == "nobody" || p.MySQLUser == p.SiteUser || !sqlNamePattern.MatchString(p.DBUser) || p.DBUser == "root" ||
		!sqlNamePattern.MatchString(p.Database) || p.WebPort < 1024 || p.WebPort > 65535 ||
		p.MySQLPort < 1024 || p.MySQLPort > 65535 || p.MySQLPort == p.WebPort ||
		!safeAbsolute(destination) || !namePattern.MatchString(filepath.Base(destination)) ||
		privateDirectory(filepath.Dir(destination)) != nil {
		return false
	}
	switch p.Database {
	case "mysql", "sys", "information_schema", "performance_schema":
		return false
	}
	dirs := []string{p.Config, p.Content, p.MySQLData}
	if p.StructuredAccessLog && !p.validAccessLogPaths(destination) {
		return false
	}
	for i, dir := range dirs {
		if !validUnitPath(dir) || !disjointSnapshotLocations(dir, p.Password) || !disjointSnapshotLocations(dir, destination) {
			return false
		}
		if !p.validBundleDirectory(dir, missingDatabase) {
			return false
		}
		for _, other := range dirs[:i] {
			if !disjointSnapshotLocations(dir, other) {
				return false
			}
		}
	}
	resolved, err := filepath.EvalSymlinks(p.Password)
	info, statErr := os.Lstat(p.Password)
	return validUnitPath(p.Password) && err == nil && resolved == p.Password && statErr == nil &&
		info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0 && disjointSnapshotLocations(destination, p.Password)
}

func (p NativeLNMPProfile) validBundleDirectory(dir string, missingDatabase bool) bool {
	info, err := os.Lstat(dir)
	if missingDatabase && dir == p.MySQLData && errors.Is(err, os.ErrNotExist) {
		return validNativeLNMPDatabaseSite(p)
	}
	canonical, pathErr := filepath.EvalSymlinks(dir)
	return err == nil && pathErr == nil && canonical == dir && info.IsDir() && info.Mode().Perm()&0022 == 0
}

func (p NativeLNMPProfile) accessLogDirectory() string {
	return "/var/log/plumego-lnmp-" + p.Name + "-nginx"
}

func (p NativeLNMPProfile) validAccessLogPaths(destination string) bool {
	paths := []string{p.Config, p.Content, p.MySQLData, p.Password, p.Nginx.Path, p.PHP.Path, p.MySQL.Path, destination}
	if p.PHPINI != nil {
		paths = append(paths, p.PHPINI.Path)
	}
	for _, path := range paths {
		if path != "" && !disjointSnapshotLocations(path, p.accessLogDirectory()) {
			return false
		}
	}
	return true
}

func (p NativeLNMPProfile) verifyPHPINI(ctx context.Context) bool {
	return p.PHPINI == nil || validUnitPath(p.PHPINI.Path) && disjointSnapshotLocations(p.PHPINI.Path, p.MySQLData) &&
		checkProjectArtifact(ctx, p.PHPINI.Path, p.PHPINI.SHA256, false) == nil
}
