package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"dodo/internal/config"
	gitservice "dodo/internal/git"
	"dodo/internal/terminal"
	"dodo/internal/workspace"
)

// TerminalTab represents one live PTY session inside a Terminal pane.
type TerminalTab struct {
	ID       int
	Title    string
	Dir      string
	VTMu     sync.Mutex
	Session  *terminal.Session
	Exited   bool
	ExitCode int
	ExitErr  error
	Scroll   int // lines scrolled up into scrollback (0 = live bottom)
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

	// Cached last layout rect for mouse hits and mux capture/resize.
	Rect Rect
}

// WorkspaceTab owns one split layout and remembers its focus and zoom.
type WorkspaceTab struct {
	ID            int
	Layout        *LayoutNode
	ActivePaneID  int
	ZoomedPaneID  int
	CompanionKind PaneKind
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

// Workspace represents one isolated development task (either sharing the main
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
	HasError     bool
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
}

// ManagerOptions configures a WorkspaceManager.
type ManagerOptions struct {
	Root        string
	Config      config.Config
	Backend     workspace.Backend
	DaemonID    string
	DaemonSock  string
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
	activeWSID int
	nextWSID   int
	nextPaneID int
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
	return ws, m.newWorkspaceTabLocked(ws, kind)
}

func (m *WorkspaceManager) newWorkspaceTabLocked(ws *Workspace, kind PaneKind) *Pane {
	tab := &WorkspaceTab{ID: ws.nextTabID, CompanionKind: PaneTerminal}
	ws.nextTabID++
	p := m.newPaneLocked(ws, tab, kind)
	tab.Layout = &LayoutNode{PaneID: p.ID}
	tab.ActivePaneID = p.ID
	ws.tabs = append(ws.tabs, tab)
	ws.WorkspaceTab = tab
	return p
}

func (m *WorkspaceManager) newPaneLocked(ws *Workspace, tab *WorkspaceTab, kind PaneKind) *Pane {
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
	case PaneTerminal:
		m.spawnTerminalTabLocked(ws, p, "")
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
	return p
}

func (m *WorkspaceManager) spawnTerminalTabLocked(ws *Workspace, p *Pane, cmdOverride string) *TerminalTab {
	tabID := p.NextTabID
	p.NextTabID++
	shell := m.cfg.Shell
	if shell == "" {
		shell = terminal.DefaultShell()
	}
	title := filepath.Base(shell)
	if title == "" {
		title = "shell"
	}
	tab := &TerminalTab{
		ID:    tabID,
		Title: title,
		Dir:   ws.Root,
	}
	if !m.skipTermPTY {
		env := []string{
			fmt.Sprintf("DODO_WORKSPACE_ID=%d", ws.ID),
			fmt.Sprintf("DODO_PANE_ID=%%%d", p.ID),
		}
		if m.daemonID != "" {
			env = append(env, "DODO_DAEMON_ID="+m.daemonID)
		}
		if m.daemonSock != "" {
			env = append(env, "DODO_DAEMON_SOCK="+m.daemonSock)
		}
		opts := terminal.StartOptions{
			Shell:           shell,
			Args:            m.cfg.ShellArgs,
			Dir:             ws.Root,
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
				m.emitChange()
			},
			OnExited: func(info terminal.ExitInfo) {
				m.mu.Lock()
				tab.Exited = true
				tab.ExitCode = info.Code
				tab.ExitErr = info.Err
				if info.Code == 0 {
					m.closeTerminalTabLocked(ws, p, tab)
				}
				m.mu.Unlock()
				m.emitChange()
			},
		}
		if sess, err := m.backend.StartTerminalWithOptions(context.Background(), opts); err == nil {
			tab.VTMu.Lock()
			tab.Session = sess
			tab.VTMu.Unlock()
			if strings.TrimSpace(cmdOverride) != "" {
				_ = sess.SendInput(cmdOverride, terminal.InputOptions{Submit: true})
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
		}
		if ws.Review != nil {
			st.ReviewFiles = ws.Review.Summary().PendingFiles
		}
		for _, p := range ws.Panes {
			if p.Agent != nil {
				as := p.Agent.Snapshot()
				if as.TurnActive {
					st.RunningCount++
				}
				st.PermCount += len(as.Permissions)
				if as.State == "error" {
					st.HasError = true
				}
			}
		}
		out = append(out, st)
	}
	return out
}

func (m *WorkspaceManager) GlobalStats() GlobalStats {
	m.mu.RLock()
	defer m.mu.RUnlock()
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
				as := p.Agent.Snapshot()
				if as.TurnActive {
					g.RunningAgents++
				}
				g.PendingPermissions += len(as.Permissions)
			}
			if p.Kind == PaneTerminal {
				g.Terminals += len(p.Terms)
			}
		}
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
	m.mu.Lock()
	branch := ""
	if st, err := m.backend.GitReadStatus(context.Background(), m.root); err == nil {
		branch = st.Branch
	}
	if strings.TrimSpace(title) == "" {
		title = fmt.Sprintf("task-%d", m.nextWSID)
	}
	ws, p := m.newWorkspaceLocked(title, m.root, false, branch, "", initialKind)
	m.workspaces = append(m.workspaces, ws)
	m.activeWSID = ws.ID
	m.mu.Unlock()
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
	m.mu.Unlock()
	m.emitChange()
	return ws, p, nil
}

// CloseWorkspace closes a workspace (refuses closing the last remaining workspace).
func (m *WorkspaceManager) CloseWorkspace(wsID int, removeWorktree bool) error {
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
	panes := ws.Panes
	ws.Panes = nil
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
	if removeWorktree && ws.IsWorktree {
		_ = gitservice.RemoveWorktree(context.Background(), m.root, ws.Root, false, false)
	}
	m.emitChange()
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

// ToggleCompanion implements the effortless Primary + Companion workflow:
// - If kind is already visible and focused -> closes the companion pane (returning to full-width Agent).
// - If kind is already visible in another pane -> focuses it.
// - If another companion pane (Terminal/Diff/Files) exists -> switches that companion pane to kind (or focuses it).
// - If only Agent is open -> opens kind side-by-side (54% Agent | 46% Companion).
func (m *WorkspaceManager) ToggleCompanion(kind PaneKind) *Pane {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return nil
	}
	ws.ZoomedPaneID = 0
	if kind == PaneAgent {
		if ap := ws.FindPaneByKind(PaneAgent); ap != nil {
			ws.ActivePaneID = ap.ID
			m.mu.Unlock()
			m.emitChange()
			return ap
		}
		// Ensure an agent pane exists.
		ap := m.newPaneLocked(ws, ws.WorkspaceTab, PaneAgent)
		ws.Layout.SplitLeaf(ws.ActivePaneID, SplitHorizontal, ap.ID, 0.50)
		ws.ActivePaneID = ap.ID
		m.mu.Unlock()
		m.emitChange()
		return ap
	}

	ws.CompanionKind = kind
	existing := ws.FindPaneByKind(kind)
	if existing != nil {
		if ws.ActivePaneID == existing.ID && len(ws.Layout.LeafIDs()) > 1 {
			// Already focused on this companion pane -> hide it cleanly to return to focused Agent.
			m.closePaneLocked(ws, existing.ID)
			m.mu.Unlock()
			m.emitChange()
			return ws.ActivePane()
		}
		ws.ActivePaneID = existing.ID
		if kind == PaneDiff {
			go func() {
				_ = ws.Review.RefreshFromGit(context.Background())
				m.emitChange()
			}()
		}
		m.mu.Unlock()
		m.emitChange()
		return existing
	}

	// Open kind as its own first-class Pane without overwriting other open panes:
	// - If only 1 pane is open -> split horizontally (54% Primary | 46% New Pane)
	// - If >= 2 panes are open -> split the last non-agent pane vertically so Agent
	//   keeps full height on the left and Term / Diff / Files stack cleanly on the right
	//   without being squeezed into narrow vertical slivers.
	leaves := ws.Layout.LeafIDs()
	targetID := ws.ActivePaneID
	axis := SplitHorizontal
	ratio := 0.54
	if len(leaves) == 1 {
		targetID = leaves[0]
	} else {
		axis = SplitVertical
		ratio = 0.50
		// Prefer splitting the last non-agent pane so Agent stays tall on the left.
		for i := len(leaves) - 1; i >= 0; i-- {
			if p := ws.Panes[leaves[i]]; p != nil && p.Kind != PaneAgent {
				targetID = p.ID
				break
			}
		}
	}
	newP := m.newPaneLocked(ws, ws.WorkspaceTab, kind)
	ws.Layout.SplitLeaf(targetID, axis, newP.ID, ratio)
	ws.ActivePaneID = newP.ID
	m.mu.Unlock()
	m.emitChange()
	return newP
}

// FocusKind ensures a pane of kind is open and focused without toggling it closed.
func (m *WorkspaceManager) FocusKind(kind PaneKind) *Pane {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return nil
	}
	if p := ws.FindPaneByKind(kind); p != nil {
		ws.ZoomedPaneID = 0
		ws.ActivePaneID = p.ID
		m.mu.Unlock()
		m.emitChange()
		return p
	}
	m.mu.Unlock()
	return m.ToggleCompanion(kind)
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
	if kind == "" {
		kind = PaneTerminal
	}
	if ratio <= 0 {
		ratio = 0.50
	}
	tab := target.tab
	tab.ZoomedPaneID = 0
	p := m.newPaneLocked(ws, tab, kind)
	tab.Layout.SplitLeaf(target.ID, axis, p.ID, ratio)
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

// ToggleKindPresence opens kind if absent, or closes the first pane of kind if present
// (used by TopBar pill clicks so clicking T:Term / D:Diff / F:Files always cleanly toggles).
func (m *WorkspaceManager) ToggleKindPresence(kind PaneKind) {
	m.mu.Lock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		m.mu.Unlock()
		return
	}
	if existing := ws.FindPaneByKind(kind); existing != nil && len(ws.Layout.LeafIDs()) > 1 {
		_ = m.closePaneLocked(ws, existing.ID)
		m.mu.Unlock()
		m.emitChange()
		return
	}
	m.mu.Unlock()
	m.ToggleCompanion(kind)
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
	if len(p.tab.Layout.LeafIDs()) > 1 {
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
	if tab.ZoomedPaneID == paneID {
		tab.ZoomedPaneID = 0
	}
	if tab.ActivePaneID == paneID {
		tab.ActivePaneID = tab.Layout.LeafIDs()[0]
	}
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
		ws.ActivePaneID = nextID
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
	m.activeWSID = ws.ID
	ws.WorkspaceTab = p.tab
	ws.ActivePaneID = p.ID
	if ws.ZoomedPaneID != p.ID {
		ws.ZoomedPaneID = 0
	}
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

// JumpToPendingPermission focuses the first workspace & agent pane that has a pending permission request.
func (m *WorkspaceManager) JumpToPendingPermission() (*Workspace, *Pane, *PendingPermission) {
	m.mu.Lock()
	for _, ws := range m.workspaces {
		for _, tab := range ws.tabs {
			for _, id := range tab.Layout.LeafIDs() {
				p := ws.Panes[id]
				if p != nil && p.Agent != nil {
					snap := p.Agent.Snapshot()
					if len(snap.Permissions) > 0 {
						m.focusPaneLocked(ws, p)
						tab.ZoomedPaneID = 0
						m.mu.Unlock()
						m.emitChange()
						return ws, p, snap.Permissions[0]
					}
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
