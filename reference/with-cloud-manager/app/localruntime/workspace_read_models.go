package localruntime

import (
	"crypto/ecdh"
	"regexp"
	"time"

	"with-cloud-manager/app/delivery"
)

const WorkspacesMigration = "0396_local_workspace_reads"

const (
	maxWorkspaceSources    = 16
	maxWorkspaceCiphertext = 256 << 10
	workspaceReceiptLimit  = 384 << 10
)

var workspaceJobID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type WorkspaceReadInput struct {
	Offset     int64  `json:"offset,omitempty"`
	Revision   string `json:"revision,omitempty"`
	Descending bool   `json:"descending,omitempty"`
	ID         string `json:"id"`
	Workspace  string `json:"workspace"`
	Generation string `json:"generation"`
	Action     string `json:"action"`
	Path       string `json:"path"`
	After      string `json:"after,omitempty"`
	Filter     string `json:"filter,omitempty"`
	PublicKey  []byte `json:"public_key"`
}

type WorkspaceEnvelope struct {
	PublicKey []byte `json:"public_key"`
	Nonce     []byte `json:"nonce"`
	Data      []byte `json:"data"`
}

type WorkspaceReadState struct {
	ID        string             `json:"id"`
	Status    string             `json:"status"`
	ExpiresAt time.Time          `json:"expires_at"`
	Sealed    *WorkspaceEnvelope `json:"sealed,omitempty"`
}

type workspaceClaim struct {
	Work  *WorkspaceReadInput `json:"work,omitempty"`
	Lease string              `json:"lease,omitempty"`
}

type WorkspaceReadReceipt struct {
	Lease  string             `json:"lease"`
	Status string             `json:"status"`
	Sealed *WorkspaceEnvelope `json:"sealed,omitempty"`
}

type WorkspaceSource struct {
	Writers        workspaceReaderIDs     `json:"writer_principals,omitzero"`
	Reviewers      workspaceReaderIDs     `json:"reviewer_principals,omitzero"`
	Readers        workspaceReaderIDs     `json:"reader_principals,omitzero"`
	ReadPaths      workspaceReadPaths     `json:"read_paths,omitzero"`
	WriteActions   *workspaceWriteActions `json:"write_actions,omitempty"`
	WritePaths     workspaceWritePaths    `json:"write_paths,omitempty"`
	Archive        bool                   `json:"archive,omitempty"`
	ArchiveTarGzip bool                   `json:"archive_tar_gzip,omitempty"`
	Copy           bool                   `json:"copy,omitempty"`
	Move           bool                   `json:"move,omitempty"`
	Upload         bool                   `json:"upload,omitempty"`
	Recycle        bool                   `json:"recycle,omitempty"`
	WritePublicKey []byte                 `json:"write_public_key,omitempty"`
	Name           string                 `json:"name"`
	Generation     string                 `json:"generation"`
}

type workspaceSources struct {
	Items []WorkspaceSource `json:"items"`
}

type workspaceMount struct {
	WriteMembers  workspaceReaderSelection `json:"write_members,omitzero"`
	ReviewMembers workspaceReaderSelection `json:"review_members,omitzero"`
	Writers       workspaceReaderIDs       `json:"-"`
	Reviewers     workspaceReaderIDs       `json:"-"`
	ReadMembers   workspaceReaderSelection `json:"read_members,omitzero"`
	Readers       workspaceReaderIDs       `json:"-"`
	ReadPaths     workspaceReadPaths       `json:"read_paths,omitzero"`
	WriteActions  workspaceWriteActions    `json:"write_actions,omitempty"`
	WritePaths    workspaceWritePaths      `json:"write_paths,omitempty"`
	AllowArchive  bool                     `json:"allow_archive,omitempty"`
	AllowCopy     bool                     `json:"allow_copy,omitempty"`
	AllowMove     bool                     `json:"allow_move,omitempty"`
	AllowUpload   bool                     `json:"allow_upload,omitempty"`
	AllowRecycle  bool                     `json:"allow_recycle,omitempty"`
	EditKeyFile   string                   `json:"edit_key_file,omitempty"`
	Name          string                   `json:"name"`
	Profile       string                   `json:"profile"`
}

type workspaceReadResult struct {
	Digest string                   `json:"sha256,omitempty"`
	Size   *int64                   `json:"size,omitempty"`
	Page   *delivery.WorkspacePage  `json:"page,omitempty"`
	Text   *workspaceReadText       `json:"text,omitempty"`
	Range  *delivery.WorkspaceRange `json:"range,omitempty"`
}

type workspaceReadText struct {
	Path   string `json:"path"`
	Body   []byte `json:"body"`
	SHA256 string `json:"sha256"`
}

func validWorkspaceKey(key []byte) bool {
	_, err := ecdh.P256().NewPublicKey(key)
	return err == nil
}

func (input WorkspaceReadInput) valid() bool {
	if !workspaceJobID.MatchString(input.ID) || !validLabel.MatchString(input.Workspace) ||
		!validSHA(input.Generation) || !validWorkspaceKey(input.PublicKey) {
		return false
	}
	if input.Action == "range" {
		return delivery.ValidWorkspacePath(input.Path) && input.listOptions() == (delivery.WorkspaceListOptions{}) &&
			input.Offset >= 0 && input.Offset < delivery.WorkspaceStreamDownloadLimit && input.Offset%delivery.WorkspaceRangeBytes == 0 &&
			((input.Offset == 0 && input.Revision == "") || validSHA(input.Revision))
	}
	if input.Offset != 0 || input.Revision != "" {
		return false
	}
	switch input.Action {
	case "list":
		return (input.Path == "." || delivery.ValidWorkspacePath(input.Path)) && input.listOptions().Valid()
	case "read", "digest":
		return input.Path != "." && delivery.ValidWorkspacePath(input.Path) && input.listOptions() == (delivery.WorkspaceListOptions{})
	default:
		return false
	}
}

func (input WorkspaceReadInput) listOptions() delivery.WorkspaceListOptions {
	return delivery.WorkspaceListOptions{After: input.After, Filter: input.Filter, Descending: input.Descending}
}

func (receipt WorkspaceReadReceipt) valid() bool {
	if !validLabel.MatchString(receipt.Lease) || len(receipt.Lease) < 24 {
		return false
	}
	if receipt.Status == "unavailable" {
		return receipt.Sealed == nil
	}
	value := receipt.Sealed
	return receipt.Status == "ready" && value != nil && len(value.Data) > 16 && value.valid(maxWorkspaceCiphertext)
}
