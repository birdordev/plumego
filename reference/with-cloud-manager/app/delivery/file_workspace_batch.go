package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
)

const maxWorkspaceBatchItems = 50

type WorkspaceBatchPlan struct {
	Action string               `json:"action"`
	Items  []WorkspaceBatchItem `json:"items"`
}

type WorkspaceBatchItem struct {
	Source  string `json:"source,omitempty"`
	TrashID string `json:"trash_id,omitempty"`
	Target  string `json:"target"`
	SHA256  string `json:"sha256"`
}

type WorkspaceBatchReceipt struct {
	Action   string                      `json:"action"`
	Items    []WorkspaceBatchItemReceipt `json:"items"`
	Complete bool                        `json:"complete"`
}

type WorkspaceBatchItemReceipt struct {
	Target  string `json:"target"`
	State   string `json:"state"`
	TrashID string `json:"trash_id,omitempty"`
	Bytes   int64  `json:"bytes,omitempty"`
}

var errWorkspaceCopyConflict = errors.New("workspace source or destination does not match the requested revision")

func RunWorkspaceBatch(ctx context.Context, profile, planPath string) (WorkspaceBatchReceipt, error) {
	var plan WorkspaceBatchPlan
	if err := DecodeFile(planPath, &plan); err != nil || !plan.valid() {
		return WorkspaceBatchReceipt{}, errors.New("invalid workspace batch plan")
	}
	root, err := openWorkspace(profile)
	if err != nil {
		return WorkspaceBatchReceipt{}, err
	}
	defer func() { _ = root.Close() }()
	report := WorkspaceBatchReceipt{Action: plan.Action, Items: make([]WorkspaceBatchItemReceipt, 0, len(plan.Items)), Complete: true}
	for _, item := range plan.Items {
		result := runWorkspaceBatchItem(ctx, root, plan.Action, item)
		report.Complete = report.Complete && (result.State == "published" || result.State == "trashed" || result.State == "already_present")
		report.Items = append(report.Items, result)
	}
	return report, nil
}

func (plan WorkspaceBatchPlan) valid() bool {
	if (plan.Action != "copy" && plan.Action != "restore" && plan.Action != "trash") || len(plan.Items) == 0 || len(plan.Items) > maxWorkspaceBatchItems {
		return false
	}
	targets := make(map[string]bool, len(plan.Items))
	trashIDs := make(map[string]bool)
	for _, item := range plan.Items {
		if !ValidWorkspacePath(item.Target) || !hexDigestPattern.MatchString(item.SHA256) || targets[item.Target] {
			return false
		}
		targets[item.Target] = true
	}
	for _, item := range plan.Items {
		if plan.Action == "copy" && (!ValidWorkspacePath(item.Source) || targets[item.Source] || item.TrashID != "") {
			return false
		}
		if plan.Action != "copy" {
			if !validTrashID(item.TrashID) || item.Source != "" {
				return false
			}
			if plan.Action == "trash" {
				if trashIDs[item.TrashID] {
					return false
				}
				trashIDs[item.TrashID] = true
			}
		}
	}
	return true
}

func runWorkspaceBatchItem(ctx context.Context, root *os.Root, action string, item WorkspaceBatchItem) WorkspaceBatchItemReceipt {
	result := WorkspaceBatchItemReceipt{Target: item.Target, State: "unavailable"}
	if ctx.Err() != nil {
		result.State = "cancelled"
		return result
	}
	var size int64
	var replay bool
	var err error
	success := "published"
	if action == "trash" {
		size, replay, err = trashWorkspaceBatchItem(ctx, root, item)
		success = "trashed"
		if err == nil {
			result.TrashID = item.TrashID
		}
	} else {
		size, replay, err = publishWorkspaceBatchItem(ctx, root, action, item)
	}
	switch {
	case err == nil && replay:
		result.State, result.Bytes = "already_present", size
	case err == nil:
		result.State, result.Bytes = success, size
	case ctx.Err() != nil:
		result.State = "cancelled"
	case errors.Is(err, errWorkspaceCopyConflict):
		result.State = "conflict"
	}
	return result
}

func publishWorkspaceBatchItem(ctx context.Context, root *os.Root, action string, item WorkspaceBatchItem) (int64, bool, error) {
	target, err := openFileDestination(root, item.Target)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = target.Close() }()
	destination := filepath.Base(item.Target)

	if action == "copy" {
		if present, size, err := matchWorkspaceFile(ctx, target, destination, item.SHA256); present || err != nil {
			return size, present, err
		}
	}
	source, original, err := openWorkspaceBatchSource(root, action, item)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = source.Close() }()

	if action == "restore" {
		if present, size, err := matchWorkspaceFile(ctx, target, destination, item.SHA256); present || err != nil {
			return size, present, err
		}
	}
	return writeWorkspaceCopy(ctx, source, original, target, destination, item.SHA256, nil)
}

func openWorkspaceBatchSource(root *os.Root, action string, item WorkspaceBatchItem) (*os.File, os.FileInfo, error) {
	if action == "restore" {
		trash, receipt, err := openWorkspaceTrash(root, item.TrashID)
		if err != nil {
			return nil, nil, err
		}
		defer func() { _ = trash.Close() }()
		if receipt.Path != item.Target || receipt.SHA256 != "" && receipt.SHA256 != item.SHA256 {
			return nil, nil, errWorkspaceCopyConflict
		}
		file, info, err := openWorkspaceRegularFile(trash, "payload")
		if err != nil {
			return nil, nil, err
		}
		if info.Size() != receipt.Bytes {
			_ = file.Close()
			return nil, nil, errWorkspaceCopyConflict
		}
		return file, info, nil
	}
	dir, err := openFileDestination(root, item.Source)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = dir.Close() }()
	return openWorkspaceRegularFile(dir, filepath.Base(item.Source))
}
