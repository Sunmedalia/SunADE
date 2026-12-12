package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"dodo/internal/agent/tools"
	"dodo/internal/config"
	"dodo/internal/daemon"
	gitservice "dodo/internal/git"
	"dodo/internal/inbox"
	"dodo/internal/terminal"
	"dodo/internal/workspace"
)

// TerminalTab represents one live PTY session inside a Terminal pane.
type TerminalTab struct {
	ID          int
	Title       string
	CustomTitle bool
	Dir         string
	VTMu        sync.Mutex
	Session     *terminal.Session
	Exited      bool
	ExitCode    int
	ExitErr     error
	Scroll      int // lines scrolled up into scrollback (0 = live bottom)
}

type terminalSpawnOpts struct {
	Dir   string
	Title string
	Cmd   string
}

// Pane is one leaf view inside a workspace tab's BSP layout.
type Pane struct {
	ID    int
	Kind  PaneKind
	Agent *AgentController
	Files *FilesController
	tab   *WorkspaceTab

	// Terminal pane state (1..N tabs).
	Terms     []*TerminalTab
	ActiveTab int
	NextTabID int

	// Live external CLI agent telemetry reported via `dodo hook` / `dodo mux hook`.
	// Accessed concurrently by daemon RPC/PTY callbacks and the TUI render loop.
	externalAgent atomic.Pointer[ExternalAgentStatus]

	// Cached last layout rect for mouse hits and mux capture/resize.
	Rect Rect
}

// ExternalAgentStatus returns a thread-safe snapshot of the pane's external CLI
// agent telemetry (or nil when none is active).
func (p *Pane) ExternalAgentStatus() *ExternalAgentStatus {
	if p == nil {
		return nil
	}
	return p.externalAgent.Load()
}

// SetExternalAgent atomically replaces the pane's external CLI agent status.
// Callers must pass an immutable *ExternalAgentStatus (or nil to clear).
func (p *Pane) SetExternalAgent(st *ExternalAgentStatus) {
	if p == nil {
		return
	}
	p.externalAgent.Store(st)
}

// WorkspaceTab owns one split layout and remembers its focus and zoom.
type WorkspaceTab struct {
	ID           int
	Title        string // user-assigned name; empty means auto
	Layout       *LayoutNode
	ActivePaneID int
	ZoomedPaneID int
	// Hidden panes keep their resources alive while out of the layout.
	Hidden []*HiddenPane
}

func (p *Pane) ActiveTerminal() *TerminalTab {
	if p == nil || len(p.Terms) == 0 {
		return nil
	}
	if p.ActiveTab < 0 || p.ActiveTab >= len(p.Terms) {
		p.ActiveTab = 0
	}
	return p.Terms[p.ActiveTab]
}

// Workspace represents one isolated development workspace (either sharing the main
// repository root or running in its own Git Worktree & branch).
type Workspace struct {
	ID         int
	Title      string
	Root       string
	IsWorktree bool
	Branch     string
	BaseRef    string
	Panes      map[int]*Pane

	*WorkspaceTab // active tab
	tabs          []*WorkspaceTab
	nextTabID     int

	Review *ReviewController
	Files  *FilesController
}

func (ws *Workspace) DisplayTitle() string {
	if ws == nil {
		return "main"
	}
	if t := strings.TrimSpace(ws.Title); t != "" {
		return t
	}
	if ws.IsWorktree && strings.TrimSpace(ws.Branch) != "" {
		return strings.TrimPrefix(ws.Branch, "dodo/")
	}
	base := filepath.Base(strings.TrimSpace(ws.Root))
	if base != "" && base != "." && base != "/" {
		return base
	}
	return fmt.Sprintf("ws-%d", ws.ID)
}

func (ws *Workspace) ActivePane() *Pane {
	if ws == nil {
		return nil
	}
	if p := ws.Panes[ws.ActivePaneID]; p != nil {
		return p
	}
	for _, id := range ws.Layout.LeafIDs() {
		if p := ws.Panes[id]; p != nil {
			ws.ActivePaneID = id
			return p
		}
	}
	return nil
}

func (ws *Workspace) FindPaneByKind(kind PaneKind) *Pane {
	if ws == nil {
		return nil
	}
	for _, id := range ws.Layout.LeafIDs() {
		if p := ws.Panes[id]; p != nil && p.Kind == kind {
			return p
		}
	}
	return nil
}

// FindPaneByKindAny searches active tab visible panes, then active tab hidden
// panes, then all other tabs (visible then hidden) in this workspace.
func (ws *Workspace) FindPaneByKindAny(kind PaneKind) *Pane {
	if ws == nil {
		return nil
	}
	if p := ws.FindPaneByKind(kind); p != nil {
		return p
	}
	if ws.WorkspaceTab != nil {
		if idx := ws.WorkspaceTab.hiddenIndexByKind(kind); idx >= 0 {
			if p := ws.Panes[ws.WorkspaceTab.Hidden[idx].PaneID]; p != nil {
				return p
			}
		}
	}
	for _, tab := range ws.tabs {
		if tab == ws.WorkspaceTab {
			continue
		}
		for _, id := range tab.allPaneIDs() {
			if p := ws.Panes[id]; p != nil && p.Kind == kind {
				return p
			}
		}
	}
	return nil
}

func (ws *Workspace) PrimaryAgent() *AgentController {
	if p := ws.FindPaneByKind(PaneAgent); p != nil {
		return p.Agent
	}
	return nil
}

// WorkspaceStatus summarizes live activity for the left Workspace Rail.
type WorkspaceStatus struct {
	WorkspaceID  int
	Title        string
	Branch       string
	IsWorktree   bool
	Active       bool
	RunningCount int
	PermCount    int
	ReviewFiles  int
	PaneCount    int
	TabCount     int
	HasError     bool
	Tabs         []WorkspaceTabStatus
}

// GlobalStats aggregates live telemetry for the TopBar and daemon StateSnapshot.
type GlobalStats struct {
	Workspaces         int
	TotalPanes         int
	RunningAgents      int
	ActiveAgents       int
	Terminals          int
	PendingPermissions int
	PendingReviews     int
	UnreadInbox        int
}

// ManagerOptions configures a WorkspaceManager.
type ManagerOptions struct {
	Root        string
	Config      config.Config
	Backend     workspace.Backend
	DaemonID    string
	DaemonSock  string
	InboxPath   string // optional override for shared inbox JSONL persistence
	OnChange    func()
	SkipTermPTY bool // for lightweight unit tests that don't spawn a shell
}

// WorkspaceManager is the single source of truth for all workspaces, panes,
// agents, terminals, diff reviews, and file previews.
type WorkspaceManager struct {
	mu          sync.RWMutex
	root        string
	cfg         config.Config
	backend     workspace.Backend
	daemonID    string
	daemonSock  string
	onChange    func()
	skipTermPTY bool

	workspaces []*Workspace
	switching  map[string]bool // checkout roots with a branch switch running
	activeWSID int
	lastPaneID int
	nextWSID   int
	nextPaneID int
	events     *muxEventBus
	inbox      *inbox.Store
}

func NewWorkspaceManager(opts ManagerOptions) *WorkspaceManager {
	root := opts.Root
	if root == "" {
		root, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	root = filepath.Clean(root)
	backend := opts.Backend
	if backend == nil {
		backend = workspace.NewLocalBackend()
	}
	cfg := opts.Config
	if cfg.Shell == "" {
		cfg = config.Default()
	}
	inboxPath := strings.TrimSpace(opts.InboxPath)
	if inboxPath == "" && !opts.SkipTermPTY {
		cfgDir := ""
		if cfg.FilePath != "" {
			cfgDir = filepath.Dir(cfg.FilePath)
		}
		inboxPath = inbox.DefaultPath(cfgDir, root)
	}
	inboxStore, err := inbox.Open(inboxPath, inbox.DefaultMaxMessages)
	if err != nil {
		inboxStore, _ = inbox.Open("", inbox.DefaultMaxMessages)
	}
	m := &WorkspaceManager{
		root:        root,
		cfg:         cfg,
		backend:     backend,
		daemonID:    opts.DaemonID,
		daemonSock:  opts.DaemonSock,
		onChange:    opts.OnChange,
		skipTermPTY: opts.SkipTermPTY,
		nextWSID:    1,
		nextPaneID:  1,
		events:      newMuxEventBus(),
		inbox:       inboxStore,
	}
	// Initialize workspace #1 on main repo root with a primary Agent pane.
	branch := ""
	if st, err := backend.GitReadStatus(context.Background(), root); err == nil {
		branch = st.Branch
	}
	ws, _ := m.newWorkspaceLocked("main", root, false, branch, "", PaneAgent)
	m.workspaces = append(m.workspaces, ws)
	m.activeWSID = ws.ID
	return m
}

func (m *WorkspaceManager) emitChange() {
	if m.onChange != nil {
		m.onChange()
	}
}

func (m *WorkspaceManager) Root() string               { return m.root }
func (m *WorkspaceManager) Backend() workspace.Backend { return m.backend }

func (m *WorkspaceManager) Config() config.Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg
}

func (m *WorkspaceManager) UpdateConfig(cfg config.Config) {
	m.mu.Lock()
	m.cfg = cfg
	for _, ws := range m.workspaces {
		for _, p := range ws.Panes {
			if p.Agent != nil {
				p.Agent.UpdateConfig(cfg)
			}
		}
	}
	m.mu.Unlock()
	m.emitChange()
}

func (m *WorkspaceManager) newWorkspaceLocked(title, root string, isWT bool, branch, baseRef string, kind PaneKind) (*Workspace, *Pane) {
	id := m.nextWSID
	m.nextWSID++
	ws := &Workspace{
		ID:         id,
		Title:      title,
		Root:       filepath.Clean(root),
		IsWorktree: isWT,
		Branch:     branch,
		BaseRef:    baseRef,
		Panes:      map[int]*Pane{},
		nextTabID:  1,
		Review:     NewReviewController(root, m.backend, m.emitChange),
		Files:      NewFilesController(root, m.backend),
	}
	checkoutRoot := ws.Root
	ws.Review.onCheckout = func(branch string) { m.syncCheckoutBranch(checkoutRoot, branch) }
	return ws, m.newWorkspaceTabLocked(ws, kind)
}

func (m *WorkspaceManager) newWorkspaceTabLocked(ws *Workspace, kind PaneKind) *Pane {
	tab := &WorkspaceTab{ID: ws.nextTabID}
	ws.nextTabID++
	p := m.newPaneLocked(ws, tab, kind)
	tab.Layout = &LayoutNode{PaneID: p.ID}
	tab.ActivePaneID = p.ID
	ws.tabs = append(ws.tabs, tab)
	ws.WorkspaceTab = tab
	return p
}

func (m *WorkspaceManager) paneMuxEnvLocked(wsID, paneID int) []string {
	env := []string{
		fmt.Sprintf("DODO_WORKSPACE_ID=%d", wsID),
		fmt.Sprintf("DODO_PANE_ID=%%%d", paneID),
	}
	if m.daemonID != "" {
		env = append(env, "DODO_DAEMON_ID="+m.daemonID)
	}
	if m.daemonSock != "" {
		env = append(env, "DODO_DAEMON_SOCK="+m.daemonSock)
	}
	if m.inbox != nil && m.inbox.Path() != "" {
		env = append(env, "DODO_INBOX_FILE="+m.inbox.Path())
	}
	return env
}

func (m *WorkspaceManager) newPaneLocked(ws *Workspace, tab *WorkspaceTab, kind PaneKind) *Pane {
	return m.newPaneWithOptsLocked(ws, tab, kind, terminalSpawnOpts{})
}

func (m *WorkspaceManager) newPaneWithOptsLocked(ws *Workspace, tab *WorkspaceTab, kind PaneKind, termOpts terminalSpawnOpts) *Pane {
	id := m.nextPaneID
	m.nextPaneID++
	p := &Pane{
		ID:        id,
		Kind:      kind,
		tab:       tab,
		NextTabID: 1,
	}
	switch kind {
	case PaneAgent:
		p.Agent = NewAgentController(ws.Root, m.cfg, m.backend, ws.Review, m.emitChange)
		wsID := ws.ID
		tabID := tab.ID
		paneID := id
		p.Agent.SetInboxHandler(func(ctx context.Context, req tools.InboxRequest) (string, error) {
			agName := config.NativeAgentID
			if snap := p.Agent.summary(); snap.AgentID != "" {
				agName = snap.AgentID
			}
			return m.handleAgentInboxTool(ctx, wsID, paneID, agName, req)
		})
		p.Agent.SetMuxHooks(m.paneMuxEnvLocked(wsID, paneID), func(evType, detail string) {
			m.publishEvent(daemon.MuxEvent{
				Type:        evType,
				WorkspaceID: wsID,
				TabID:       tabID,
				PaneID:      paneID,
				Detail:      detail,
			})
			switch evType {
			case "agent.permission":
				agID := config.NativeAgentID
				if snap := p.Agent.summary(); snap.AgentID != "" {
					agID = snap.AgentID
				}
				title := "Permission requested"
				if strings.TrimSpace(detail) != "" {
					title = "Permission: " + strings.TrimSpace(detail)
				}
				m.PostInbox(inbox.Message{
					WorkspaceID: wsID,
					PaneID:      paneID,
					From:        agID,
					To:          "*",
					Kind:        "permission",
					Event:       "PermissionRequest",
					Title:       title,
					Body:        strings.TrimSpace(detail),
				})
			case "agent.error":
				agID := config.NativeAgentID
				if snap := p.Agent.summary(); snap.AgentID != "" {
					agID = snap.AgentID
				}
				title := "Agent error"
				if strings.TrimSpace(detail) != "" {
					title = "Error: " + strings.TrimSpace(detail)
				}
				m.PostInbox(inbox.Message{
					WorkspaceID: wsID,
					PaneID:      paneID,
					From:        agID,
					To:          "*",
					Kind:        "error",
					Event:       "Error",
					Title:       title,
					Body:        strings.TrimSpace(detail),
				})
			}
		})
	case PaneTerminal:
		m.spawnTerminalTabWithOptsLocked(ws, p, termOpts)
	case PaneDiff:
		go func() {
			_ = ws.Review.RefreshFromGit(context.Background())
			m.emitChange()
		}()
	case PaneFiles:
		p.Files = NewFilesController(ws.Root, m.backend)
		go func() {
			_ = p.Files.RefreshTree(context.Background())
			m.emitChange()
		}()
	}
	ws.Panes[id] = p
	m.publishEvent(daemon.MuxEvent{
		Type:        "pane.created",
		WorkspaceID: ws.ID,
		TabID:       tab.ID,
		PaneID:      id,
		Detail:      string(kind),
	})
	return p
}

func (m *WorkspaceManager) spawnTerminalTabLocked(ws *Workspace, p *Pane, cmdOverride string) *TerminalTab {
	return m.spawnTerminalTabWithOptsLocked(ws, p, terminalSpawnOpts{Cmd: cmdOverride})
}

func (m *WorkspaceManager) spawnTerminalTabWithOptsLocked(ws *Workspace, p *Pane, spawnOpts terminalSpawnOpts) *TerminalTab {
	tabID := p.NextTabID
	p.NextTabID++
	shell := m.cfg.Shell
	if shell == "" {
		shell = terminal.DefaultShell()
	}
	title := strings.TrimSpace(spawnOpts.Title)
	customTitle := title != ""
	if title == "" {
		title = filepath.Base(shell)
		if title == "" {
			title = "shell"
		}
	}
	dir := strings.TrimSpace(spawnOpts.Dir)
	if dir == "" {
		dir = ws.Root
	} else if !filepath.IsAbs(dir) {
		dir = filepath.Join(ws.Root, dir)
	}
	dir = filepath.Clean(dir)
	tab := &TerminalTab{
		ID:          tabID,
		Title:       title,
		CustomTitle: customTitle,
		Dir:         dir,
	}
	if !m.skipTermPTY {
		env := m.paneMuxEnvLocked(ws.ID, p.ID)
		wsID := ws.ID
		paneID := p.ID
		wsTabID := 0
		if p.tab != nil {
			wsTabID = p.tab.ID
		}
		opts := terminal.StartOptions{
			Shell:           shell,
			Args:            m.cfg.ShellArgs,
			Dir:             dir,
			Width:           100,
			Height:          30,
			ScrollbackLines: m.cfg.TerminalScrollback,
			Env:             env,
			OnOutput: func(chunk []byte) {
				tab.VTMu.Lock()
				if tab.Session != nil {
					tab.Session.Feed(chunk)
				}
				tab.VTMu.Unlock()
				m.publishEvent(daemon.MuxEvent{
					Type:        "pane.output",
					WorkspaceID: wsID,
					TabID:       wsTabID,
					PaneID:      paneID,
				})
				m.emitChange()
			},
			OnBell: func() {
				m.publishEvent(daemon.MuxEvent{
					Type:        "pane.bell",
					WorkspaceID: wsID,
					TabID:       wsTabID,
					PaneID:      paneID,
				})
			},
			OnCommandFinished: func(exitCode int, hasCode bool) {
				clearedExt := p.externalAgent.Swap(nil) != nil
				ev := daemon.MuxEvent{
					Type:        "pane.cmd_done",
					WorkspaceID: wsID,
					TabID:       wsTabID,
					PaneID:      paneID,
				}
				if hasCode {
					ec := exitCode
					ev.ExitCode = &ec
				}
				m.publishEvent(ev)
				if clearedExt {
					m.emitChange()
				}
			},
			OnExited: func(info terminal.ExitInfo) {
				m.mu.Lock()
				tab.Exited = true
				tab.ExitCode = info.Code
				tab.ExitErr = info.Err
				p.SetExternalAgent(nil)
				if info.Code == 0 {
					m.closeTerminalTabLocked(ws, p, tab)
				}
				m.mu.Unlock()
				ec := info.Code
				m.publishEvent(daemon.MuxEvent{
					Type:        "pane.exited",
					WorkspaceID: wsID,
					TabID:       wsTabID,
					PaneID:      paneID,
					ExitCode:    &ec,
				})
				m.emitChange()
			},
		}
		if sess, err := m.backend.StartTerminalWithOptions(context.Background(), opts); err == nil {
			tab.VTMu.Lock()
			tab.Session = sess
			tab.VTMu.Unlock()
			if strings.TrimSpace(spawnOpts.Cmd) != "" {
				_ = sess.SendInput(spawnOpts.Cmd, terminal.InputOptions{Submit: true})
			}
		} else {
			tab.Exited = true
			tab.ExitErr = err
		}
	}
	p.Terms = append(p.Terms, tab)
	p.ActiveTab = len(p.Terms) - 1
	return tab
}

func (m *WorkspaceManager) ActiveWorkspace() *Workspace {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.activeWorkspaceLocked()
}

func (m *WorkspaceManager) activeWorkspaceLocked() *Workspace {
	for _, ws := range m.workspaces {
		if ws.ID == m.activeWSID {
			return ws
		}
	}
	if len(m.workspaces) > 0 {
		m.activeWSID = m.workspaces[0].ID
		return m.workspaces[0]
	}
	return nil
}

// SetWorkspaceBranch records the branch a workspace now has checked out.
func (m *WorkspaceManager) SetWorkspaceBranch(wsID int, branch string) {
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if ws.ID == wsID {
			ws.Branch = branch
		}
	}
	m.mu.Unlock()
	m.emitChange()
}

// ErrSwitchInProgress is returned when a checkout already has a branch switch running.
var ErrSwitchInProgress = errors.New("a branch switch is already running for this checkout")

// ErrReviewRebuild wraps a failure that happened after the checkout itself
// succeeded: the branch changed, but the Diff review could not be rebuilt.
var ErrReviewRebuild = errors.New("switched branch, but the Diff review could not be rebuilt")

// ErrSwitchIncomplete wraps a `git switch` error reported after the checkout
// had already changed (e.g. a failing post-checkout hook) or when the
// resulting HEAD could not be confirmed. The tasks were updated and their
// review baselines rebuilt for the new HEAD anyway.
var ErrSwitchIncomplete = errors.New("git switch reported an error, but the checkout changed")

// ErrCheckoutUnconfirmed accompanies ErrSwitchIncomplete when the branch
// after the failed switch could not be read; task branch labels are left as
// they were.
var ErrCheckoutUnconfirmed = errors.New("the resulting branch could not be confirmed")

// BeginBranchSwitch freezes the Diff review of every task whose checkout is
// root, so no Accept/Reject can write an old baseline while HEAD moves. Call
// it on the UI loop; the returned function runs `git switch` (blocking), then
// updates the branch of all those tasks and rebuilds their review baselines
// from the new HEAD. On failure the reviews are unfrozen unchanged.
//
// Switches are serialized per checkout: while one is running, another call
// for the same root returns ErrSwitchInProgress. The returned function must be
// called exactly once.
func (m *WorkspaceManager) BeginBranchSwitch(root string) (func(ctx context.Context, name string) error, error) {
	root = filepath.Clean(root)
	m.mu.Lock()
	if m.switching[root] {
		m.mu.Unlock()
		return nil, ErrSwitchInProgress
	}
	if m.switching == nil {
		m.switching = map[string]bool{}
	}
	m.switching[root] = true
	var targets []*Workspace
	for _, ws := range m.workspaces {
		if filepath.Clean(ws.Root) == root {
			targets = append(targets, ws)
		}
	}
	m.mu.Unlock()
	for _, ws := range targets {
		ws.Review.BeginRebase()
	}
	return func(ctx context.Context, name string) error {
		defer func() {
			m.mu.Lock()
			delete(m.switching, root)
			m.mu.Unlock()
			m.emitChange()
		}()
		before, beforeErr := m.backend.GitReadStatus(ctx, root)
		switchErr := m.backend.GitSwitchBranch(ctx, root, name)
		after, afterErr := m.backend.GitReadStatus(ctx, root)
		if switchErr != nil {
			// git exits non-zero for failures after the worktree was updated
			// too (post-checkout hooks), so only an unchanged, confirmed HEAD
			// proves the old baselines are still valid.
			unchanged := beforeErr == nil && afterErr == nil && sameCheckout(before, after)
			if unchanged {
				for _, ws := range targets {
					_ = ws.Review.EndRebase(ctx, false)
				}
				return switchErr
			}
		}
		if afterErr == nil && after.Branch != "" {
			m.mu.Lock()
			for _, ws := range targets {
				ws.Branch = after.Branch
			}
			m.mu.Unlock()
		} else if switchErr == nil {
			m.mu.Lock()
			for _, ws := range targets {
				ws.Branch = name
			}
			m.mu.Unlock()
		}
		// Rebuild (or, if git cannot be read, clear) every baseline.
		var rebuildErr error
		for _, ws := range targets {
			if err := ws.Review.EndRebase(ctx, true); err != nil && rebuildErr == nil {
				rebuildErr = err
			}
		}
		var errs []error
		if switchErr != nil {
			errs = append(errs, fmt.Errorf("%w: %v", ErrSwitchIncomplete, switchErr))
			if afterErr != nil {
				errs = append(errs, fmt.Errorf("%w: %v", ErrCheckoutUnconfirmed, afterErr))
			}
		}
		if rebuildErr != nil {
			errs = append(errs, fmt.Errorf("%w: %v", ErrReviewRebuild, rebuildErr))
		}
		return errors.Join(errs...)
	}, nil
}

// syncCheckoutBranch records the branch a status read found for root on every
// task using that checkout, e.g. after a terminal `git switch` or once git can
// be read again after an unconfirmed switch. Branch-keyed PR details follow
// the label automatically. Must not be called with m.mu held.
func (m *WorkspaceManager) syncCheckoutBranch(root, branch string) {
	if branch == "" {
		return
	}
	root = filepath.Clean(root)
	changed := false
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if filepath.Clean(ws.Root) == root && ws.Branch != branch {
			ws.Branch = branch
			changed = true
		}
	}
	m.mu.Unlock()
	if changed {
		m.emitChange()
	}
}

// sameCheckout reports whether two status reads show the same HEAD commit and branch.
func sameCheckout(a, b gitservice.Status) bool {
	return a.Head == b.Head && a.Branch == b.Branch && a.Detached == b.Detached && a.HasCommits == b.HasCommits
}

// WorkspaceBranch returns the branch recorded for a workspace under the manager lock.
func (m *WorkspaceManager) WorkspaceBranch(ws *Workspace) string {
	if ws == nil {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return ws.Branch
}

func (m *WorkspaceManager) Workspaces() []*Workspace {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Workspace, len(m.workspaces))
	copy(out, m.workspaces)
	return out
}

func (m *WorkspaceManager) WorkspaceStatuses() []WorkspaceStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]WorkspaceStatus, 0, len(m.workspaces))
	for _, ws := range m.workspaces {
		st := WorkspaceStatus{
			WorkspaceID: ws.ID,
			Title:       ws.DisplayTitle(),
			Branch:      ws.Branch,
			IsWorktree:  ws.IsWorktree,
			Active:      ws.ID == m.activeWSID,
			PaneCount:   len(ws.Panes),
			TabCount:    len(ws.tabs),
			Tabs:        make([]WorkspaceTabStatus, 0, len(ws.tabs)),
		}
		if ws.Review != nil {
			st.ReviewFiles = ws.Review.Summary().PendingFiles
		}
		for i, tab := range ws.tabs {
			ts := WorkspaceTabStatus{
				ID:     tab.ID,
				Index:  i + 1,
				Title:  tabTitleLocked(ws, tab),
				Active: tab == ws.WorkspaceTab,
				Hidden: len(tab.Hidden),
			}
			for _, pid := range tab.allPaneIDs() {
				p := ws.Panes[pid]
				if p == nil {
					continue
				}
				if p.Agent != nil {
					as := p.Agent.summary()
					if as.TurnActive {
						ts.RunningCount++
						st.RunningCount++
					}
					ts.PermCount += len(as.Permissions)
					st.PermCount += len(as.Permissions)
					if as.State == "error" {
						ts.HasError = true
						st.HasError = true
					}
				}
				if ext := p.ExternalAgentStatus(); ext != nil {
					switch ext.State {
					case "running":
						ts.RunningCount++
						st.RunningCount++
					case "permission":
						ts.PermCount++
						st.PermCount++
					case "error":
						ts.HasError = true
						st.HasError = true
					}
				}
			}
			st.Tabs = append(st.Tabs, ts)
		}
		out = append(out, st)
	}
	return out
}

func (m *WorkspaceManager) GlobalStats() GlobalStats {
	m.mu.RLock()
	var g GlobalStats
	g.Workspaces = len(m.workspaces)
	for _, ws := range m.workspaces {
		g.TotalPanes += len(ws.Panes)
		if ws.Review != nil {
			g.PendingReviews += ws.Review.Summary().PendingFiles
		}
		for _, p := range ws.Panes {
			if p.Agent != nil {
				g.ActiveAgents++
				as := p.Agent.summary()
				if as.TurnActive {
					g.RunningAgents++
				}
				g.PendingPermissions += len(as.Permissions)
			}
			if ext := p.ExternalAgentStatus(); ext != nil {
				g.ActiveAgents++
				switch ext.State {
				case "running":
					g.RunningAgents++
				case "permission":
					g.PendingPermissions++
				}
			}
			if p.Kind == PaneTerminal {
				g.Terminals += len(p.Terms)
			}
		}
	}
	inb := m.inbox
	m.mu.RUnlock()
	if inb != nil {
		g.UnreadInbox = inb.UnreadCount("human", 0)
	}
	return g
}

// SwitchWorkspaceByIndex activates 1-based workspace slot.
func (m *WorkspaceManager) SwitchWorkspaceByIndex(slot int) bool {
	m.mu.Lock()
	if slot < 1 || slot > len(m.workspaces) {
		m.mu.Unlock()
		return false
	}
	m.activeWSID = m.workspaces[slot-1].ID
	m.mu.Unlock()
	m.emitChange()
	return true
}

func (m *WorkspaceManager) SwitchWorkspaceByID(id int) bool {
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if ws.ID == id {
			m.activeWSID = ws.ID
			m.mu.Unlock()
			m.emitChange()
			return true
		}
	}
	m.mu.Unlock()
	return false
}

// CreateSharedWorkspace creates a new workspace sharing the main repository root.
func (m *WorkspaceManager) CreateSharedWorkspace(title string, initialKind PaneKind) (*Workspace, *Pane) {
	if initialKind == "" {
		initialKind = PaneAgent
	}
	// Read git status before taking the lock: it spawns a subprocess and
	// every render path needs m.mu.
	branch := ""
	if st, err := m.backend.GitReadStatus(context.Background(), m.root); err == nil {
		branch = st.Branch
	}
	m.mu.Lock()
	if strings.TrimSpace(title) == "" {
		title = fmt.Sprintf("workspace-%d", m.nextWSID)
	}
	ws, p := m.newWorkspaceLocked(title, m.root, false, branch, "", initialKind)
	m.workspaces = append(m.workspaces, ws)
	m.activeWSID = ws.ID
	wsID := ws.ID
	m.mu.Unlock()
	m.publishEvent(daemon.MuxEvent{Type: "workspace.created", WorkspaceID: wsID, Detail: title})
	m.emitChange()
	return ws, p
}

// CreateWorktreeWorkspace creates a Git worktree on a new branch and opens an isolated workspace for it.
func (m *WorkspaceManager) CreateWorktreeWorkspace(ctx context.Context, name, baseRef string, initialKind PaneKind) (*Workspace, *Pane, error) {
	if initialKind == "" {
		initialKind = PaneAgent
	}
	slug := gitservice.SanitizeWorktreeSlug(name)
	branch := name
	if !strings.Contains(branch, "/") {
		branch = "dodo/" + slug
	}
	wtDir := filepath.Join(m.root, ".worktrees", slug)
	info, err := gitservice.AddWorktree(ctx, m.root, wtDir, branch, baseRef)
	if err != nil {
		return nil, nil, err
	}
	m.mu.Lock()
	ws, p := m.newWorkspaceLocked(slug, info.Path, true, info.Branch, baseRef, initialKind)
	m.workspaces = append(m.workspaces, ws)
	m.activeWSID = ws.ID
	wsID := ws.ID
	m.mu.Unlock()
	m.publishEvent(daemon.MuxEvent{Type: "workspace.created", WorkspaceID: wsID, Detail: slug})
	m.emitChange()
	return ws, p, nil
}

// CloseWorkspace closes a workspace and stops its shells and agents (refuses
// closing the last remaining workspace). It never touches the disk; use
// RemoveWorktree afterwards to delete a worktree workspace's directory.
//
// The closed *Workspace is left untouched: renderers may still hold it while it
// is being detached, so it must not be mutated here.
func (m *WorkspaceManager) CloseWorkspace(wsID int) error {
	m.mu.Lock()
	if len(m.workspaces) <= 1 {
		m.mu.Unlock()
		return fmt.Errorf("cannot close the last workspace")
	}
	idx := -1
	for i, ws := range m.workspaces {
		if ws.ID == wsID {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return fmt.Errorf("workspace %d not found", wsID)
	}
	ws := m.workspaces[idx]
	panes := make([]*Pane, 0, len(ws.Panes))
	for _, p := range ws.Panes {
		panes = append(panes, p)
	}
	m.workspaces = append(m.workspaces[:idx], m.workspaces[idx+1:]...)
	if m.activeWSID == ws.ID {
		nextIdx := idx
		if nextIdx >= len(m.workspaces) {
			nextIdx = len(m.workspaces) - 1
		}
		m.activeWSID = m.workspaces[nextIdx].ID
	}
	m.mu.Unlock()

	for _, p := range panes {
		closePaneResources(p)
	}
	m.publishEvent(daemon.MuxEvent{Type: "workspace.closed", WorkspaceID: ws.ID})
	m.emitChange()
	return nil
}

// ErrWorktreeKept reports that a workspace was closed but its worktree could not be removed.
var ErrWorktreeKept = errors.New("workspace closed, but worktree kept")

// WorktreeChangedError reports that a worktree's uncommitted changes differ from
// the ones the user confirmed discarding, so the forced removal was not run.
type WorktreeChangedError struct {
	Current gitservice.WorktreeSnapshot
}

func (e *WorktreeChangedError) Error() string {
	return fmt.Sprintf("uncommitted changes differ from the confirmed ones (now %d change(s))", e.Current.Len())
}

// RemoveWorktree deletes the directory of an already closed worktree workspace;
// its branch is always kept. With confirmed == nil the removal is safe and git
// refuses a dirty worktree. Otherwise the removal is forced, but only if the
// worktree's changes still equal confirmed, i.e. exactly what the user agreed to
// discard; if not, the returned error wraps a *WorktreeChangedError carrying the
// current changes. Every failure wraps ErrWorktreeKept.
func (m *WorkspaceManager) RemoveWorktree(ctx context.Context, root string, confirmed *gitservice.WorktreeSnapshot) error {
	kept := func(err error) error { return fmt.Errorf("%w: %w", ErrWorktreeKept, err) }
	m.mu.RLock()
	for _, ws := range m.workspaces {
		if filepath.Clean(ws.Root) == filepath.Clean(root) {
			m.mu.RUnlock()
			return kept(fmt.Errorf("workspace %q still uses %s", ws.DisplayTitle(), root))
		}
	}
	m.mu.RUnlock()

	force := confirmed != nil
	if force {
		// Re-read right before removing: shells, agents or the user may have
		// written files since the confirmation was shown.
		current, err := gitservice.SnapshotWorktreeChanges(ctx, root)
		if err != nil {
			return kept(err)
		}
		if !current.Equal(*confirmed) {
			return kept(&WorktreeChangedError{Current: current})
		}
	}
	if err := gitservice.RemoveWorktree(ctx, m.root, root, force, false); err != nil {
		return kept(err)
	}
	return nil
}

func closePaneResources(p *Pane) {
	if p == nil {
		return
	}
	if p.Agent != nil {
		p.Agent.Close()
	}
	for _, t := range p.Terms {
		if t.Session != nil {
			t.Session.Close()
		}
	}
}

// SplitActive splits the active pane along axis and creates a new pane of kind.
func (m *WorkspaceManager) SplitActive(axis SplitAxis, kind PaneKind) (*Pane, error) {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("no active workspace")
	}
	p := m.splitPaneLocked(ws, ws.ActivePane(), axis, kind, 0.50)
	m.mu.Unlock()
	m.emitChange()
	return p, nil
}

func (m *WorkspaceManager) splitPaneLocked(ws *Workspace, target *Pane, axis SplitAxis, kind PaneKind, ratio float64) *Pane {
	return m.splitPaneWithOptsLocked(ws, target, axis, kind, ratio, false, terminalSpawnOpts{})
}

func (m *WorkspaceManager) splitPaneWithOptsLocked(ws *Workspace, target *Pane, axis SplitAxis, kind PaneKind, ratio float64, before bool, termOpts terminalSpawnOpts) *Pane {
	if kind == "" {
		kind = PaneTerminal
	}
	if ratio <= 0 {
		ratio = 0.50
	}
	tab := target.tab
	m.ensureVisibleLocked(target)
	tab.ZoomedPaneID = 0
	p := m.newPaneWithOptsLocked(ws, tab, kind, termOpts)
	tab.Layout.SplitLeafAt(target.ID, axis, p.ID, ratio, before)
	if ws.ID == m.activeWSID && tab.ActivePaneID != 0 && tab.ActivePaneID != p.ID {
		m.lastPaneID = tab.ActivePaneID
	}
	tab.ActivePaneID = p.ID
	return p
}

// CloseActivePane closes the active pane (returns error if it's the last pane in the workspace).
func (m *WorkspaceManager) CloseActivePane() error {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return fmt.Errorf("no active workspace")
	}
	err := m.closePaneLocked(ws, ws.ActivePaneID)
	m.mu.Unlock()
	if err == nil {
		m.emitChange()
	}
	return err
}

// ClosePane closes a specific pane by ID in any workspace.
func (m *WorkspaceManager) ClosePane(paneID int) error {
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if _, ok := ws.Panes[paneID]; ok {
			err := m.closePaneLocked(ws, paneID)
			m.mu.Unlock()
			if err == nil {
				m.emitChange()
			}
			return err
		}
	}
	m.mu.Unlock()
	return fmt.Errorf("pane %%%d not found", paneID)
}

// CloseActiveTerminalTab closes the active tab inside a terminal pane; if it was the
// last tab and another pane exists, closes the terminal pane itself.
func (m *WorkspaceManager) CloseActiveTerminalTab(paneID int) error {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return fmt.Errorf("no active workspace")
	}
	p := ws.Panes[paneID]
	if p == nil || p.Kind != PaneTerminal {
		m.mu.Unlock()
		return fmt.Errorf("terminal pane not found")
	}
	tab := p.ActiveTerminal()
	err := m.closeTerminalTabLocked(ws, p, tab)
	m.mu.Unlock()
	if err == nil {
		m.emitChange()
	}
	return err
}

// RestartActiveTerminalTab replaces an exited terminal tab with a fresh shell.
func (m *WorkspaceManager) RestartActiveTerminalTab(paneID int) {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return
	}
	p := ws.Panes[paneID]
	if p == nil || p.Kind != PaneTerminal {
		m.mu.Unlock()
		return
	}
	if old := p.ActiveTerminal(); old != nil {
		for i, t := range p.Terms {
			if t == old {
				p.Terms = append(p.Terms[:i], p.Terms[i+1:]...)
				if old.Session != nil {
					go old.Session.Close()
				}
				break
			}
		}
	}
	m.spawnTerminalTabLocked(ws, p, "")
	m.mu.Unlock()
	m.emitChange()
}

func (m *WorkspaceManager) closeTerminalTabLocked(ws *Workspace, p *Pane, target *TerminalTab) error {
	if ws == nil || p == nil {
		return fmt.Errorf("terminal pane not found")
	}
	if _, stillExists := ws.Panes[p.ID]; !stillExists {
		return nil
	}
	if len(p.Terms) > 1 && target != nil {
		for i, t := range p.Terms {
			if t == target {
				p.Terms = append(p.Terms[:i], p.Terms[i+1:]...)
				if p.ActiveTab >= len(p.Terms) {
					p.ActiveTab = len(p.Terms) - 1
				}
				if t.Session != nil {
					go t.Session.Close()
				}
				return nil
			}
		}
	}
	if p.tab.hiddenIndex(p.ID) >= 0 || len(p.tab.Layout.LeafIDs()) > 1 {
		return m.closePaneLocked(ws, p.ID)
	}
	return fmt.Errorf("cannot close the only pane in workspace")
}

func (m *WorkspaceManager) closePaneLocked(ws *Workspace, paneID int) error {
	p := ws.Panes[paneID]
	if p == nil {
		return fmt.Errorf("pane %%%d not found", paneID)
	}
	tab := p.tab
	if idx := tab.hiddenIndex(paneID); idx >= 0 {
		tab.Hidden = append(tab.Hidden[:idx], tab.Hidden[idx+1:]...)
		delete(ws.Panes, paneID)
		m.publishEvent(daemon.MuxEvent{Type: "pane.closed", WorkspaceID: ws.ID, TabID: tab.ID, PaneID: paneID})
		go closePaneResources(p)
		return nil
	}
	leaves := tab.Layout.LeafIDs()
	if len(leaves) <= 1 {
		return fmt.Errorf("cannot close the only pane in workspace")
	}
	newRoot, ok := RemoveLeaf(tab.Layout, paneID)
	if !ok || newRoot == nil {
		return fmt.Errorf("pane %%%d not found", paneID)
	}
	delete(ws.Panes, paneID)
	tab.Layout = newRoot
	if tab.ZoomedPaneID == paneID || len(tab.Layout.LeafIDs()) <= 1 {
		tab.ZoomedPaneID = 0
	}
	if tab.ActivePaneID == paneID {
		tab.ActivePaneID = tab.Layout.LeafIDs()[0]
	}
	m.publishEvent(daemon.MuxEvent{Type: "pane.closed", WorkspaceID: ws.ID, TabID: tab.ID, PaneID: paneID})
	go closePaneResources(p)
	return nil
}

func (m *WorkspaceManager) ToggleZoom() bool {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return false
	}
	if ws.ZoomedPaneID == ws.ActivePaneID {
		ws.ZoomedPaneID = 0
	} else {
		ws.ZoomedPaneID = ws.ActivePaneID
	}
	zoomed := ws.ZoomedPaneID != 0
	m.mu.Unlock()
	m.emitChange()
	return zoomed
}

func (m *WorkspaceManager) Navigate(dir NavDir) bool {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil || ws.ZoomedPaneID != 0 {
		m.mu.Unlock()
		return false
	}
	ids := ws.Layout.LeafIDs()
	rects := make(map[int]Rect, len(ids))
	for _, id := range ids {
		if p := ws.Panes[id]; p != nil && p.Rect.W > 0 && p.Rect.H > 0 {
			rects[id] = p.Rect
		}
	}
	nextID, ok := NavigateRects(rects, ws.ActivePaneID, dir)
	if ok {
		if ws.ActivePaneID != 0 && ws.ActivePaneID != nextID {
			m.lastPaneID = ws.ActivePaneID
		}
		ws.ActivePaneID = nextID
		m.publishEvent(daemon.MuxEvent{Type: "pane.focused", WorkspaceID: ws.ID, TabID: ws.WorkspaceTab.ID, PaneID: nextID})
	}
	m.mu.Unlock()
	if ok {
		m.emitChange()
	}
	return ok
}

func (m *WorkspaceManager) ResizeActive(dir NavDir, delta float64) bool {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return false
	}
	ok := ResizePane(ws.Layout, ws.ActivePaneID, dir, delta)
	m.mu.Unlock()
	if ok {
		m.emitChange()
	}
	return ok
}

func (m *WorkspaceManager) FocusPane(paneID int) bool {
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			m.focusPaneLocked(ws, p)
			m.mu.Unlock()
			m.emitChange()
			return true
		}
	}
	m.mu.Unlock()
	return false
}

func (m *WorkspaceManager) focusPaneLocked(ws *Workspace, p *Pane) {
	if aws := m.activeWorkspaceLocked(); aws != nil && aws.ActivePaneID != 0 && aws.ActivePaneID != p.ID {
		m.lastPaneID = aws.ActivePaneID
	}
	m.ensureVisibleLocked(p)
	m.activeWSID = ws.ID
	ws.WorkspaceTab = p.tab
	ws.ActivePaneID = p.ID
	if ws.ZoomedPaneID != p.ID {
		ws.ZoomedPaneID = 0
	}
	m.publishEvent(daemon.MuxEvent{Type: "pane.focused", WorkspaceID: ws.ID, TabID: p.tab.ID, PaneID: p.ID})
}

// AddTerminalTab adds a new shell tab to the active (or first) terminal pane.
func (m *WorkspaceManager) AddTerminalTab() *TerminalTab {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return nil
	}
	p := ws.ActivePane()
	if p == nil || p.Kind != PaneTerminal {
		p = ws.FindPaneByKind(PaneTerminal)
	}
	if p == nil {
		if idx := ws.hiddenIndexByKind(PaneTerminal); idx >= 0 {
			p = ws.Panes[ws.Hidden[idx].PaneID]
			m.ensureVisibleLocked(p)
		}
	}
	if p == nil {
		m.mu.Unlock()
		p = m.FocusKind(PaneTerminal)
		if p == nil {
			return nil
		}
		return p.ActiveTerminal()
	}
	tab := m.spawnTerminalTabLocked(ws, p, "")
	ws.ActivePaneID = p.ID
	m.mu.Unlock()
	m.emitChange()
	return tab
}

// JumpToPendingPermission focuses the first workspace & pane (Agent or Terminal
// with an external agent hook) that has a pending permission request.
func (m *WorkspaceManager) JumpToPendingPermission() (*Workspace, *Pane, *PendingPermission) {
	m.mu.Lock()
	for _, ws := range m.workspaces {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				p := ws.Panes[id]
				if p == nil {
					continue
				}
				if p.Agent != nil {
					snap := p.Agent.summary()
					if len(snap.Permissions) > 0 {
						m.focusPaneLocked(ws, p)
						tab.ZoomedPaneID = 0
						m.mu.Unlock()
						m.emitChange()
						return ws, p, snap.Permissions[0]
					}
				}
				if ext := p.ExternalAgentStatus(); ext != nil && ext.State == "permission" {
					title := ext.Message
					if title == "" {
						title = ext.Agent + " waiting for approval"
					}
					perm := &PendingPermission{
						ID:        fmt.Sprintf("ext-perm-%d", p.ID),
						AgentName: ext.Agent,
						ToolName:  ext.Tool,
						Title:     title,
						CreatedAt: ext.UpdatedAt,
					}
					m.focusPaneLocked(ws, p)
					tab.ZoomedPaneID = 0
					m.mu.Unlock()
					m.emitChange()
					return ws, p, perm
				}
			}
		}
	}
	m.mu.Unlock()
	return nil, nil, nil
}

// Close tears down every agent session, terminal PTY, and backend cleanly.
func (m *WorkspaceManager) Close() {
	m.mu.Lock()
	var panes []*Pane
	for _, ws := range m.workspaces {
		for _, p := range ws.Panes {
			panes = append(panes, p)
		}
		ws.Panes = nil
	}
	m.workspaces = nil
	m.mu.Unlock()
	for _, p := range panes {
		closePaneResources(p)
	}
	if m.backend != nil {
		_ = m.backend.Close()
	}
}
