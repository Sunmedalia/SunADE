package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"dodo/internal/acp"
	"dodo/internal/config"
	gitservice "dodo/internal/git"
	"dodo/internal/search"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
)

// ErrFileReplaced indicates a guarded file operation failed because the target
// changed identity on disk between selection and execution.
var ErrFileReplaced = errors.New("file changed on disk; try again")

// LocalBackend executes all workspace operations directly on the local OS.
type LocalBackend struct {
	targetOnce sync.Once
	target     Target

	toolMu   sync.RWMutex
	resolver *toolpath.Resolver

	searchCacheMu sync.Mutex
	searchCache   *search.WorkspaceCache
}

func NewLocalBackend() *LocalBackend {
	return &LocalBackend{
		resolver: toolpath.NewResolver(toolpath.ResolverConfig{
			ShellProbeMode:     toolpath.ShellProbeOff,
			DisableSystemProbe: true,
		}),
	}
}

func NewLocalBackendWithResolver(resolver *toolpath.Resolver) *LocalBackend {
	if resolver == nil {
		return NewLocalBackend()
	}
	return &LocalBackend{resolver: resolver}
}

func (l *LocalBackend) ToolResolver() *toolpath.Resolver {
	l.toolMu.RLock()
	r := l.resolver
	l.toolMu.RUnlock()
	if r != nil {
		return r
	}
	l.toolMu.Lock()
	defer l.toolMu.Unlock()
	if l.resolver == nil {
		l.resolver = toolpath.NewResolver(toolpath.ResolverConfig{
			ShellProbeMode:     toolpath.ShellProbeOff,
			DisableSystemProbe: true,
		})
	}
	return l.resolver
}

func (l *LocalBackend) resolverFor(ctx context.Context) *toolpath.Resolver {
	if toolpath.HasResolver(ctx) {
		return toolpath.FromContext(ctx)
	}
	return l.ToolResolver()
}

func (l *LocalBackend) toolCtx(ctx context.Context) context.Context {
	if toolpath.HasResolver(ctx) {
		return ctx
	}
	return toolpath.WithResolver(ctx, l.ToolResolver())
}

func (l *LocalBackend) Target() Target {
	l.targetOnce.Do(func() {
		home, _ := os.UserHomeDir()
		l.target = Target{
			OS:    runtime.GOOS,
			Arch:  runtime.GOARCH,
			Home:  home,
			Shell: terminal.DefaultShell(),
		}
	})
	return l.target
}

func (l *LocalBackend) TrustKey(dir string) string              { return filepath.Clean(dir) }
func (l *LocalBackend) HomeDir(context.Context) (string, error) { return os.UserHomeDir() }

func (l *LocalBackend) searchCacheInst() *search.WorkspaceCache {
	l.searchCacheMu.Lock()
	defer l.searchCacheMu.Unlock()
	if l.searchCache == nil {
		l.searchCache = search.NewWorkspaceCache()
	}
	return l.searchCache
}

func (l *LocalBackend) searchCtx(ctx context.Context) context.Context {
	ctx = l.toolCtx(ctx)
	if search.CacheFromContext(ctx) != nil {
		return ctx
	}
	return search.WithCache(ctx, l.searchCacheInst())
}

func (l *LocalBackend) InvalidateSearchCache(paths []string, treeDirty bool) {
	l.searchCacheMu.Lock()
	c := l.searchCache
	l.searchCacheMu.Unlock()
	if c != nil {
		c.InvalidatePaths(paths, treeDirty)
	}
}

func (l *LocalBackend) InvalidateSearchCachePrefix(dirPath string) {
	l.searchCacheMu.Lock()
	c := l.searchCache
	l.searchCacheMu.Unlock()
	if c != nil {
		c.InvalidatePrefix(dirPath)
	}
}

func (l *LocalBackend) InvalidateSearchCacheAll() {
	l.searchCacheMu.Lock()
	c := l.searchCache
	l.searchCacheMu.Unlock()
	if c != nil {
		c.InvalidateAll()
	}
}

func (l *LocalBackend) Close() error {
	l.searchCacheMu.Lock()
	c := l.searchCache
	l.searchCache = nil
	l.searchCacheMu.Unlock()
	if c != nil {
		c.Close()
	}
	return nil
}

func (l *LocalBackend) FileStore() FileStore { return LocalFileStore{} }

func fileInfoFromOS(info os.FileInfo) FileInfo {
	mode := info.Mode()
	return FileInfo{
		Name:            info.Name(),
		Size:            info.Size(),
		Mode:            mode,
		ModTimeUnixNano: info.ModTime().UnixNano(),
		IsDir:           info.IsDir(),
		IsSymlink:       mode&os.ModeSymlink != 0,
		IsRegular:       mode.IsRegular(),
		Meta:            FileMetaFromInfo(info),
	}
}

func (l *LocalBackend) Stat(_ context.Context, path string) (FileInfo, error) {
	st, err := os.Stat(path)
	if err != nil {
		return FileInfo{}, err
	}
	return fileInfoFromOS(st), nil
}

func (l *LocalBackend) Lstat(_ context.Context, path string) (FileInfo, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return FileInfo{}, err
	}
	return fileInfoFromOS(st), nil
}

func (l *LocalBackend) EvalSymlinks(_ context.Context, path string) (string, error) {
	return filepath.EvalSymlinks(path)
}

func (l *LocalBackend) ReadDir(_ context.Context, dir string) ([]DirEntry, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]DirEntry, 0, len(entries))
	for _, e := range entries {
		isDir := e.IsDir()
		isSym := e.Type()&os.ModeSymlink != 0
		if isSym {
			if st, err := os.Stat(filepath.Join(dir, e.Name())); err == nil && st.IsDir() {
				isDir = true
			}
		}
		out = append(out, DirEntry{
			Name:      e.Name(),
			IsDir:     isDir,
			IsSymlink: isSym,
			Mode:      e.Type(),
		})
	}
	return out, nil
}

func (l *LocalBackend) ReadTree(ctx context.Context, root string, expanded map[string]bool, limit int) ([]TreeEntry, bool, error) {
	var entries []TreeEntry
	truncated := false
	var walk func(string, int)
	walk = func(dir string, depth int) {
		if ctx.Err() != nil || truncated || depth > 30 {
			return
		}
		files, err := os.ReadDir(dir)
		if err != nil || ctx.Err() != nil {
			return
		}
		sort.SliceStable(files, func(i, j int) bool {
			if files[i].IsDir() != files[j].IsDir() {
				return files[i].IsDir()
			}
			return strings.ToLower(files[i].Name()) < strings.ToLower(files[j].Name())
		})
		for _, f := range files {
			if ctx.Err() != nil || truncated {
				return
			}
			if f.Name() == ".git" {
				continue
			}
			if len(entries) >= limit {
				truncated = true
				return
			}
			p := filepath.Join(dir, f.Name())
			entries = append(entries, TreeEntry{Path: p, Name: f.Name(), Depth: depth, Dir: f.IsDir()})
			if f.IsDir() && expanded[p] {
				walk(p, depth+1)
			}
		}
	}
	walk(root, 0)
	return entries, truncated, ctx.Err()
}

func (l *LocalBackend) ListFiles(ctx context.Context, root string) ([]string, error) {
	return search.ListFiles(l.searchCtx(ctx), root)
}

func (l *LocalBackend) ReadPreview(_ context.Context, path string, maxBytes int64) (PreviewData, error) {
	st, err := os.Stat(path)
	if err != nil {
		return PreviewData{}, err
	}
	if !st.Mode().IsRegular() {
		return PreviewData{}, fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	f, err := os.Open(path)
	if err != nil {
		return PreviewData{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return PreviewData{}, err
	}
	truncated := int64(len(data)) > maxBytes
	if truncated {
		data = data[:maxBytes]
	}
	return PreviewData{
		Data:            data,
		Truncated:       truncated,
		Size:            st.Size(),
		ModTimeUnixNano: st.ModTime().UnixNano(),
	}, nil
}

func verifyExpected(path string, expected *FileInfo) error {
	if expected == nil {
		return nil
	}
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	current := fileInfoFromOS(st)
	if !expected.SameFile(current) {
		return ErrFileReplaced
	}
	return nil
}

func (l *LocalBackend) Remove(_ context.Context, path string, expected *FileInfo) error {
	if err := verifyExpected(path, expected); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	l.InvalidateSearchCachePrefix(path)
	return nil
}

func (l *LocalBackend) Search(ctx context.Context, root, query string, opts search.Options, onBatch func([]search.Hit)) ([]search.Hit, bool, error) {
	return search.Run(l.searchCtx(ctx), root, query, opts, onBatch)
}

func (l *LocalBackend) GitReadStatus(ctx context.Context, dir string) (gitservice.Status, error) {
	return gitservice.ReadStatus(l.toolCtx(ctx), dir)
}

func (l *LocalBackend) GitBranches(ctx context.Context, root string) ([]gitservice.Branch, error) {
	return gitservice.Branches(l.toolCtx(ctx), root)
}

func (l *LocalBackend) GitSwitchBranch(ctx context.Context, root, name string) error {
	return gitservice.SwitchBranch(l.toolCtx(ctx), root, name)
}

func (l *LocalBackend) GitViewPullRequest(ctx context.Context, root string, number int) (*gitservice.PullRequest, error) {
	return gitservice.ViewPullRequest(l.toolCtx(ctx), root, number)
}

func (l *LocalBackend) GitListPullRequests(ctx context.Context, root string, limit int) ([]gitservice.PRSummary, error) {
	return gitservice.ListPullRequests(l.toolCtx(ctx), root, limit)
}

func (l *LocalBackend) GitOpenPullRequest(ctx context.Context, root string, number int) error {
	return gitservice.OpenPullRequestInBrowser(l.toolCtx(ctx), root, number)
}

func (l *LocalBackend) GitReadReviewBase(ctx context.Context, root, relPath string, fromHEAD bool) (string, bool, error) {
	return gitservice.ReadReviewBase(l.toolCtx(ctx), root, relPath, fromHEAD)
}

func (l *LocalBackend) GitReadBaseContent(ctx context.Context, root, relPath string) (string, bool, error) {
	return gitservice.ReadBaseContent(l.toolCtx(ctx), root, relPath)
}

func (l *LocalBackend) GitDiff(ctx context.Context, root string, f gitservice.File, staged bool) (string, error) {
	return gitservice.Diff(l.toolCtx(ctx), root, f, staged)
}

func (l *LocalBackend) StartACP(ctx context.Context, opts acp.StartOptions, handler acp.HostHandler) (*acp.Client, error) {
	if strings.TrimSpace(opts.Command) != "" {
		r := l.resolverFor(ctx)
		res, err := r.Resolve(toolpath.ResolveRequest{
			ToolID:            "acp:" + opts.AgentID,
			Primary:           toolpath.Candidate{Command: opts.Command},
			WorkspaceRoot:     opts.Root,
			Trusted:           true,
			AllowProjectLocal: true,
		})
		if err == nil && res.Path != "" {
			opts.Command = res.Path
			if res.EnvPATH != "" {
				hasPath := false
				for k := range opts.Env {
					if strings.EqualFold(k, "PATH") {
						hasPath = true
						break
					}
				}
				if !hasPath {
					envCopy := make(map[string]string, len(opts.Env)+1)
					for k, v := range opts.Env {
						envCopy[k] = v
					}
					envCopy["PATH"] = res.EnvPATH
					opts.Env = envCopy
				}
			}
		}
	}
	return acp.Start(ctx, opts, handler)
}

func (l *LocalBackend) StartTerminal(_ context.Context, shell, dir string, w, h int, onOutput func([]byte), onExit func(error)) (*terminal.Session, error) {
	return terminal.Start(shell, dir, w, h, onOutput, onExit)
}

func (l *LocalBackend) StartTerminalWithOptions(_ context.Context, opts terminal.StartOptions) (*terminal.Session, error) {
	return terminal.StartWithOptions(opts)
}

func (l *LocalBackend) Doctor(ctx context.Context, cfg config.Config) (string, error) {
	return l.DoctorWithOptions(ctx, cfg, config.DoctorOptions{})
}

func (l *LocalBackend) DoctorWithOptions(ctx context.Context, cfg config.Config, opts config.DoctorOptions) (string, error) {
	if opts.Resolver == nil {
		opts.Resolver = l.resolverFor(ctx)
	}
	return config.DoctorWithOptions(cfg, opts), nil
}

func (l *LocalBackend) LookPath(ctx context.Context, command string) (string, error) {
	return l.resolverFor(ctx).LookPath(command)
}

func (l *LocalBackend) NewWatcher() (Watcher, error) {
	return NewLocalWatcher()
}
