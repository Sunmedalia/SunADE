package agent

import (
	"bytes"
	"context"
	"errors"
	"time"
	"unicode/utf8"

	"dodo/internal/acp"
	"dodo/internal/editor"
	"dodo/internal/workspace"
)

// ErrWriteConflict is returned when a target file changed on disk between read and conditional write.
var ErrWriteConflict = errors.New("file changed on disk since read")

// WriteCondition is an optional compare-and-swap guard for WriteWorkspaceText.
type WriteCondition struct {
	RequireOldState  bool     // fail with ErrWriteConflict if disk existence or bytes changed since read
	ExpectedOldExist bool     // whether target existed on disk at read time
	ExpectedOldHash  [32]byte // expected SHA-256 of existing disk bytes when HasExpectedHash is true
	HasExpectedHash  bool
}

// WriteOutcome reports the before/after state of an agent-initiated file write.
type WriteOutcome struct {
	AbsPath   string
	OldText   string
	OldExists bool
	NewText   string
	NewHash   [32]byte // SHA-256 of the bytes now on disk
	Added     int
	Removed   int
}

// CommandRequest describes a workspace-scoped shell/command execution.
type CommandRequest struct {
	Command   string
	CWD       string
	Timeout   time.Duration
	Sandbox   bool
	OutputCap int
}

// CommandResult captures bounded execution results from RunHostCommand.
type CommandResult struct {
	Output    string
	ExitCode  int
	TimedOut  bool
	Truncated bool
	Duration  time.Duration
}

// DiskText is a decoded (LF-normalized, BOM-stripped) text file read straight
// from the workspace backend, plus the SHA-256 of its raw on-disk bytes.
type DiskText struct {
	Text   string
	Hash   [32]byte
	Exists bool
}

// ReadDiskText reads absPath (already PathGuard-resolved) from host.Backend().
// A missing file returns Exists=false with a nil error; binary or oversized
// files return acp.ErrInvalidTextContent / acp.ErrFileTooLarge.
func ReadDiskText(host HostEnv, absPath string) (DiskText, error) {
	_, data, exists, st, err := host.Backend().FileStore().OpenData(absPath)
	if err != nil || !exists {
		return DiskText{}, err
	}
	if len(data) > acp.MaxReadFileBytes {
		return DiskText{}, acp.ErrFileTooLarge
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return DiskText{}, acp.ErrInvalidTextContent
	}
	text, _, _ := editor.DecodeText(data)
	return DiskText{Text: text, Hash: st.Hash, Exists: true}, nil
}

// HostEnv decouples internal/agent from internal/ui so the exact same harness
// runs inside the TUI, over Remote-SSH, in headless CLI, ACP server mode, and
// deterministic eval tests. Tools read files straight from Backend(); writes go
// through the host so it can keep Review / self-write bookkeeping in sync.
type HostEnv interface {
	WorkspaceRoot() string
	IsRemote() bool
	TargetOS() string
	ReadOnly() bool
	Backend() workspace.Backend
	PathGuard() acp.PathGuard

	// WriteWorkspaceText writes LF text to absPath (re-applying the existing
	// file's BOM/CRLF). cond is an optional compare-and-swap guard.
	WriteWorkspaceText(ctx context.Context, absPath, content, agentName string, cond WriteCondition) (WriteOutcome, error)

	RequestPermission(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error)
	RunHostCommand(ctx context.Context, req CommandRequest, onOutput func(chunk []byte)) (CommandResult, error)
	RemoteProxyURL(ctx context.Context) (string, error)
}
