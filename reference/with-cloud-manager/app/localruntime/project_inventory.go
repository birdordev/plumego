package localruntime

import (
	"context"

	"with-cloud-manager/app/delivery"
)

const nativeProjectKind = "native-project"

func collectNativeProjects(ctx context.Context, profiles []string, logsEnabled bool) ([]Resource, error) {
	if len(profiles) == 0 {
		return nil, nil
	}
	projects, err := delivery.InspectProjectDeployments(ctx, profiles)
	if err != nil {
		return nil, err
	}
	items := make([]Resource, 0, len(projects))
	for _, project := range projects {
		if !logsEnabled {
			project.LogRevision = ""
		}
		items = append(items, Resource{
			ID: nativeProjectKind + "/" + project.Name, Kind: nativeProjectKind, Name: project.Name,
			State: nativeProjectResourceState(project.State), Project: &project,
		})
	}
	return items, nil
}

func nativeProjectResourceState(state string) string {
	if state == "undeployed" || state == "retired" {
		return "stopped"
	}
	return state
}

func validProjectResource(item Resource) bool {
	return item.Project != nil && item.Project.Valid() && item.ID == nativeProjectKind+"/"+item.Name &&
		item.Name == item.Project.Name && item.State == nativeProjectResourceState(item.Project.State) &&
		item.Parent == "" && item.Runtime == "" && item.Utilization == nil &&
		item.CPU == 0 && item.CPUMilli == 0 && item.MemoryBytes == 0 && item.DiskBytes == 0
}
