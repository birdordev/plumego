package localruntime

import "with-cloud-manager/app/delivery"

func siteProfile[T any](paths []string, plan OperationPlan, coordinates func(T) (string, string)) string {
	var selected string
	for _, path := range paths {
		var profile T
		if delivery.DecodeFile(path, &profile) != nil {
			return ""
		}
		name, version := coordinates(profile)
		if name != plan.Target || version != plan.Version {
			continue
		}
		if selected != "" {
			return ""
		}
		selected = path
	}
	return selected
}
