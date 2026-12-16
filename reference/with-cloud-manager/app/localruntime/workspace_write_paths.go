package localruntime

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strings"

	"with-cloud-manager/app/delivery"
)

const WorkspaceWritePathsMigration = "0441_local_workspace_write_paths"
const maxWorkspacePathPrefixes = 16
const maxWorkspaceCatalogBytes = 512 << 10

type workspacePathGrant struct {
	Sources []string `json:"sources,omitempty"`
	Targets []string `json:"targets"`
}

type workspaceWritePaths map[string]workspacePathGrant

func (paths *workspaceWritePaths) UnmarshalJSON(raw []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var decoded map[string]workspacePathGrant
	if err := decoder.Decode(&decoded); err != nil {
		return err
	}
	var extra json.RawMessage
	if decoded == nil || decoder.Decode(&extra) != io.EOF {
		return ErrInvalid
	}
	for action, grant := range decoded {
		if !validWorkspaceWriteAction(action) || !grant.valid(action) {
			return ErrInvalid
		}
	}
	*paths = decoded
	return nil
}

func (paths workspaceWritePaths) matches(actions workspaceWriteActions) bool {
	if paths == nil {
		return true
	}
	if actions == nil || len(paths) != len(actions) {
		return false
	}
	for _, action := range actions {
		grant, exists := paths[action]
		if !exists || !grant.valid(action) {
			return false
		}
	}
	return true
}

func (grant workspacePathGrant) valid(action string) bool {
	if !validWorkspacePrefixes(grant.Targets) {
		return false
	}
	switch action {
	case "copy", "move", "archive", "extract":
		return validWorkspacePrefixes(grant.Sources)
	default:
		return len(grant.Sources) == 0
	}
}

func validWorkspacePrefixes(prefixes []string) bool {
	if len(prefixes) == 0 || len(prefixes) > maxWorkspacePathPrefixes {
		return false
	}
	for index, prefix := range prefixes {
		if prefix != "." && !delivery.ValidWorkspacePath(prefix) || slices.Contains(prefixes[:index], prefix) {
			return false
		}
	}
	return true
}

func workspacePrefixAllows(prefixes []string, candidate string) bool {
	if !delivery.ValidWorkspacePath(candidate) {
		return false
	}
	for _, prefix := range prefixes {
		if prefix == "." || prefix == candidate || strings.HasPrefix(candidate, prefix+"/") {
			return true
		}
	}
	return false
}

func (paths workspaceWritePaths) allowsPlan(plan OperationPlan) bool {
	if paths == nil {
		return true
	}
	grant, exists := paths[plan.Action]
	if !exists || !workspacePrefixAllows(grant.Targets, plan.Resource) {
		return false
	}
	switch plan.Action {
	case "copy", "move":
		return workspacePrefixAllows(grant.Sources, plan.Source)
	case "archive", "extract":
		files := plan.archiveFiles()
		return len(files) > 0 && !slices.ContainsFunc(files, func(file delivery.WorkspaceArchiveFile) bool {
			return !workspacePrefixAllows(grant.Sources, file.Path)
		})
	default:
		return true
	}
}

func (mount workspaceMount) allowsPlan(plan OperationPlan) bool {
	return mount.allowsAction(plan.Action) && mount.WritePaths.allowsPlan(plan) && mount.ReadPaths.allowsOperation(plan)
}

func (source WorkspaceSource) allowsSizedDigest(path string) bool {
	if source.allowsAction("trash") && (source.WritePaths == nil || workspacePrefixAllows(source.WritePaths["trash"].Targets, path)) {
		return true
	}
	for _, action := range []string{"copy", "move", "archive", "extract"} {
		if source.allowsAction(action) && (source.WritePaths == nil || workspacePrefixAllows(source.WritePaths[action].Sources, path)) {
			return true
		}
	}
	return false
}

func decodeWorkspaceWritePaths(raw []byte) (workspaceWritePaths, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var paths workspaceWritePaths
	err := json.Unmarshal(raw, &paths)
	return paths, err
}

type workspaceOperationPaths struct {
	write workspaceWritePaths
	read  workspaceReadPaths
}

func decodeWorkspaceOperationPaths(raw, rawRead []byte) (workspaceOperationPaths, error) {
	paths, err := decodeWorkspaceWritePaths(raw)
	if err != nil {
		return workspaceOperationPaths{}, err
	}
	scope, err := decodeWorkspaceReadScope(rawRead)
	if err != nil {
		return workspaceOperationPaths{}, err
	}
	return workspaceOperationPaths{write: paths, read: scope.Paths}, nil
}

func (paths workspaceOperationPaths) allowsPlan(plan OperationPlan) bool {
	return paths.write.allowsPlan(plan) && paths.read.allowsOperation(plan)
}

func checkWorkspacePlanPaths(raw, rawRead []byte, plan OperationPlan) error {
	paths, err := decodeWorkspaceOperationPaths(raw, rawRead)
	if err == nil && !paths.allowsPlan(plan) {
		return ErrConflict
	}
	return err
}
