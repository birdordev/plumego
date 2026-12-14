package localruntime

import (
	"bytes"
	"encoding/json"
	"slices"
)

const WorkspaceReadMembersMigration = "0443_local_workspace_read_members"

const maxWorkspaceReaders = 64

type workspaceReaderIDs []string

func (ids *workspaceReaderIDs) UnmarshalJSON(raw []byte) error {
	var values []string
	if err := json.Unmarshal(raw, &values); err != nil {
		return err
	}
	if values == nil || !validWorkspaceNames(values, maxWorkspaceReaders) {
		return ErrInvalid
	}
	slices.Sort(values)
	*ids = values
	return nil
}

type workspaceReaderSelection struct {
	configured bool
	Principals []string `json:"principals,omitempty"`
	Groups     []string `json:"groups,omitempty"`
}

func (selection *workspaceReaderSelection) UnmarshalJSON(raw []byte) error {
	type selectionFields workspaceReaderSelection
	var fields *selectionFields
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&fields); err != nil {
		return err
	}
	if fields == nil {
		return ErrInvalid
	}
	*selection = workspaceReaderSelection(*fields)
	selection.configured = true
	return nil
}

func validWorkspaceNames(names []string, limit int) bool {
	return len(names) == 0 || validNames(names, limit)
}

func (cfg *collectorConfig) resolveWorkspaceReaders() bool {
	if len(cfg.WorkspaceGroups) > 32 {
		return false
	}
	for name, members := range cfg.WorkspaceGroups {
		if !validLabel.MatchString(name) || members == nil || !validWorkspaceNames(members, maxWorkspaceReaders) {
			return false
		}
	}
	for index := range cfg.Workspaces {
		mount := &cfg.Workspaces[index]
		for _, grant := range []struct {
			selection workspaceReaderSelection
			target    *workspaceReaderIDs
		}{
			{mount.ReadMembers, &mount.Readers},
			{mount.WriteMembers, &mount.Writers},
			{mount.ReviewMembers, &mount.Reviewers},
		} {
			if grant.selection.configured {
				resolved, ok := grant.selection.resolve(cfg.WorkspaceGroups)
				if !ok {
					return false
				}
				*grant.target = resolved
			}
		}
	}
	return true
}

func (selection workspaceReaderSelection) resolve(groups map[string][]string) (workspaceReaderIDs, bool) {
	if !validWorkspaceNames(selection.Principals, maxWorkspaceReaders) || !validWorkspaceNames(selection.Groups, 32) {
		return nil, false
	}
	readers := make(workspaceReaderIDs, 0, len(selection.Principals))
	readers = append(readers, selection.Principals...)
	for _, name := range selection.Groups {
		members, ok := groups[name]
		if !ok {
			return nil, false
		}
		readers = append(readers, members...)
	}
	slices.Sort(readers)
	readers = slices.Compact(readers)
	return readers, len(readers) <= maxWorkspaceReaders
}

func (ids workspaceReaderIDs) allows(principal string, admin bool) bool {
	if ids == nil {
		return admin
	}
	_, found := slices.BinarySearch(ids, principal)
	return found
}
