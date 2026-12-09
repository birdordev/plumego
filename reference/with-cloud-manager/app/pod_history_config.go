package app

import (
	"with-cloud-manager/app/podmonitor"
	"with-cloud-manager/app/services/cloud"
)

func loadPodHistory(path string) (*podmonitor.History, error) {
	if path == "" {
		return nil, nil
	}
	var cfg podmonitor.HistoryConfig
	if err := cloud.LoadPrivateProfileWithin(path, &cfg, 256<<10); err != nil {
		return nil, err
	}
	return podmonitor.NewHistory(cfg)
}
