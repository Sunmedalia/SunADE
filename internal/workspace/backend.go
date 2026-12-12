// Package workspace provides local filesystem, search, git, ACP, and terminal
// services for the dodo workbench and native agent harness.
package workspace

import (
	"context"
	"os"
	"time"

	"dodo/internal/acp"
	"dodo/internal/config"
	gitservice "dodo/internal/git"
	"dodo/internal/search"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
)

// SearchCacheInvalidator is an optional Backend extension implemented by
// LocalBackend so agent file writes and watcher events synchronously
// invalidate warm in-memory workspace search/tree caches.
type SearchCacheInvalidator interface {
	InvalidateSearchCache(paths []string, treeDirty bool)
	InvalidateSearchCachePrefix(dirPath string)
	InvalidateSearchCacheAll()
}

// Target identifies the local host environment where a workspace runs.
type Target struct {
	OS    string `json:"os,omitempty"`
	Arch  string `json:"arch,omitempty"`
	Home  string `json:"home,omitempty"`
	Shell string `json:"shell,omitempty"`
}

// FileInfo is a snapshot of os.FileInfo.
type FileInfo struct {
	Name            string      `json:"name"`
	Size            int64       `json:"size"`
	Mode            os.FileMode `json:"mode"`
	ModTimeUnixNano int64       `json:"modTimeUnixNano"`
	IsDir           bool        `json:"isDir"`
	IsSymlink       bool        `json:"isSymlink"`
	IsRegular       bool        `json:"isRegular"`
	Meta            FileMeta    `json:"meta"`
}

func (fi FileInfo) ModTime() time.Time { return time.Unix(0, fi.ModTimeUnixNano) }

func (fi FileInfo) SameFile(other FileInfo) bool {
	return NewDiskState(fi.Meta, [32]byte{}).SameMetadata(NewDiskState(other.Meta, [32]byte{}))
}

// DirEntry describes one child returned by ReadDir.
type DirEntry struct {
	Name      string      `json:"name"`
	IsDir     bool        `json:"isDir"`
	IsSymlink bool        `json:"isSymlink"`
	Mode      os.FileMode `json:"mode"`
}

// TreeEntry describes one flattened row of the Files tree.
type TreeEntry struct {
	Path  string `json:"path"`
	Name  string `json:"name"`
	Depth int    `json:"depth"`
	Dir   bool   `json:"dir"`
}

// PreviewData holds bounded file content for read-only file preview.
type PreviewData struct {
	Data            []byte `json:"data"`
	Truncated       bool   `json:"truncated"`
	Size            int64  `json:"size"`
	ModTimeUnixNano int64  `json:"modTimeUnixNano"`
}

// WatchOp is a bitmask of filesystem change kinds reported by Watcher.
type WatchOp uint8

const (
	WatchCreate WatchOp = 1 << iota
	WatchWrite
	WatchRemove
	WatchRename
)

// WatchEntryKind identifies the entry type of a changed path.
type WatchEntryKind uint8

const (
	WatchEntryUnknown WatchEntryKind = 0
	WatchEntryRegular WatchEntryKind = 1
	WatchEntryDir     WatchEntryKind = 2
	WatchEntryMissing WatchEntryKind = 3
)

// WatchEvent describes coalesced filesystem changes for one path.
type WatchEvent struct {
	Path string
	Op   WatchOp
	Kind WatchEntryKind
}

// WatchBatch delivers a debounced batch of filesystem events.
type WatchBatch struct {
	Events   []WatchEvent
	Overflow bool
}

// Watcher observes a bounded set of directories for filesystem changes.
type Watcher interface {
	SyncDirs(dirs []string) (watched int, degraded bool)
	Events() <-chan WatchBatch
	Close() error
}

// Backend defines the workspace capabilities required by the dodo workbench and agent harness.
type Backend interface {
	Target() Target
	TrustKey(dir string) string
	HomeDir(ctx context.Context) (string, error)
	Close() error

	// Filesystem
	FileStore() FileStore
	Stat(ctx context.Context, path string) (FileInfo, error)
	Lstat(ctx context.Context, path string) (FileInfo, error)
	EvalSymlinks(ctx context.Context, path string) (string, error)
	ReadDir(ctx context.Context, dir string) ([]DirEntry, error)
	ReadTree(ctx context.Context, root string, expanded map[string]bool, limit int) ([]TreeEntry, bool, error)
	ListFiles(ctx context.Context, root string) ([]string, error)
	ReadPreview(ctx context.Context, path string, maxBytes int64) (PreviewData, error)
	Remove(ctx context.Context, path string, expected *FileInfo) error

	// Search
	Search(ctx context.Context, root, query string, opts search.Options, onBatch func([]search.Hit)) ([]search.Hit, bool, error)

	// Git
	GitReadStatus(ctx context.Context, dir string) (gitservice.Status, error)
	GitBranches(ctx context.Context, root string) ([]gitservice.Branch, error)
	GitSwitchBranch(ctx context.Context, root, name string) error
	GitViewPullRequest(ctx context.Context, root string, number int) (*gitservice.PullRequest, error)
	GitListPullRequests(ctx context.Context, root string, limit int) ([]gitservice.PRSummary, error)
	GitOpenPullRequest(ctx context.Context, root string, number int) error
	GitReadBaseContent(ctx context.Context, root, relPath string) (string, bool, error)
	GitReadReviewBase(ctx context.Context, root, relPath string, fromHEAD bool) (string, bool, error)
	GitDiff(ctx context.Context, root string, f gitservice.File, staged bool) (string, error)

	// External ACP Agents
	StartACP(ctx context.Context, opts acp.StartOptions, handler acp.HostHandler) (*acp.Client, error)

	// Integrated Terminal
	StartTerminal(ctx context.Context, shell, dir string, w, h int, onOutput func([]byte), onExit func(error)) (*terminal.Session, error)
	StartTerminalWithOptions(ctx context.Context, opts terminal.StartOptions) (*terminal.Session, error)

	// Environment & Toolchain
	Doctor(ctx context.Context, cfg config.Config) (string, error)
	DoctorWithOptions(ctx context.Context, cfg config.Config, opts config.DoctorOptions) (string, error)
	ToolResolver() *toolpath.Resolver
	LookPath(ctx context.Context, command string) (string, error)

	// Filesystem watching
	NewWatcher() (Watcher, error)
}
