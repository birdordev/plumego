package localruntime

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const maxTrafficSegments = 8

type websiteTrafficSource struct {
	Name        string            `json:"name"`
	Path        string            `json:"path"`
	Format      string            `json:"format"`
	Routes      map[string]string `json:"routes,omitempty"`
	IgnorePaths []string          `json:"ignore_paths,omitempty"`
}

func validTrafficPath(path string) bool {
	return len(path) <= 256 && strings.HasPrefix(path, "/") && filepath.Clean(path) == path && !strings.ContainsAny(path, "?#\x00\r\n")
}

func validTrafficSources(sources []websiteTrafficSource) bool {
	if len(sources) > maxTrafficSites {
		return false
	}
	names := make(map[string]bool, len(sources))
	for _, source := range sources {
		if names[source.Name] || !validLabel.MatchString(source.Name) || !cleanAbsolute(source.Path) ||
			!validTrafficFormat(source.Format) || len(source.Routes) > 12 || len(source.IgnorePaths) > 16 {
			return false
		}
		names[source.Name] = true
		for prefix, route := range source.Routes {
			if !validTrafficPath(prefix) || !validLabel.MatchString(route) || route == "other" {
				return false
			}
		}
		for _, path := range source.IgnorePaths {
			if !validTrafficPath(path) {
				return false
			}
		}
	}
	return true
}

type trafficSegment struct {
	id   string
	path string
	info os.FileInfo
}

func trafficSegments(source websiteTrafficSource) ([]trafficSegment, error) {
	var rotated []string
	if source.Format == "nginx" {
		for n := maxTrafficSegments; n >= 1; n-- {
			rotated = append(rotated, source.Path+"."+strconv.Itoa(n))
		}
	} else {
		var err error
		rotated, err = caddyTrafficSegments(source.Path)
		if err != nil {
			return nil, err
		}
	}
	paths := append(rotated, source.Path)
	segments := make([]trafficSegment, 0, len(paths))
	for _, path := range paths {
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !privateTrafficLog(info) {
			return nil, errObservation
		}
		id := trafficFileID(info)
		if id == "" {
			return nil, errObservation
		}
		segments = append(segments, trafficSegment{id: id, path: path, info: info})
	}
	return segments, nil
}

func privateTrafficLog(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&0027 == 0
}

func caddyTrafficSegments(path string) ([]string, error) {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	entries, err := dir.ReadDir(1025)
	if err != nil || len(entries) > 1024 {
		return nil, errObservation
	}
	var result []string
	base := filepath.Base(path)
	extension := filepath.Ext(base)
	prefix := strings.TrimSuffix(base, extension) + "-"
	for _, entry := range entries {
		stamp, match := strings.CutPrefix(entry.Name(), prefix)
		if !match || !strings.HasSuffix(stamp, extension) {
			continue
		}
		stamp = strings.TrimSuffix(stamp, extension)
		timePart, matched := strings.CutSuffix(stamp, "-size")
		if !matched {
			timePart, matched = strings.CutSuffix(stamp, "-time")
		}
		if _, err := time.Parse("2006-01-02T15-04-05.999999999", timePart); matched && err == nil {
			result = append(result, filepath.Join(filepath.Dir(path), entry.Name()))
		}
	}
	slices.Sort(result)
	return result[max(0, len(result)-maxTrafficSegments):], nil
}
