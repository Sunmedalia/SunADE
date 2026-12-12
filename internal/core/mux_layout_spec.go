package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dodo/internal/daemon"
)

func (m *WorkspaceManager) muxDumpLayout(req daemon.MuxTargetRequest) (daemon.MuxLayoutSpec, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := m.findWorkspaceByTargetLocked(req.Target)
	if ws == nil {
		return daemon.MuxLayoutSpec{}, notFoundControl("workspace not found")
	}
	spec := daemon.MuxLayoutSpec{
		Version:   1,
		Workspace: ws.DisplayTitle(),
		Tabs:      make([]daemon.MuxTabLayoutSpec, 0, len(ws.tabs)),
	}
	if ws.IsWorktree {
		spec.Worktree = ws.Branch
	}
	for _, tab := range ws.tabs {
		ts := daemon.MuxTabLayoutSpec{
			Title:  tab.Title,
			Active: tab == ws.WorkspaceTab,
			Layout: dumpLayoutNodeLocked(ws, tab, tab.Layout),
		}
		spec.Tabs = append(spec.Tabs, ts)
	}
	return spec, nil
}

func dumpLayoutNodeLocked(ws *Workspace, tab *WorkspaceTab, n *LayoutNode) *daemon.MuxLayoutNodeSpec {
	if n == nil {
		return nil
	}
	if n.IsLeaf() {
		leaf := &daemon.MuxLayoutNodeSpec{
			Focused: tab.ActivePaneID == n.PaneID,
		}
		if p := ws.Panes[n.PaneID]; p != nil {
			leaf.Kind = string(p.Kind)
			switch p.Kind {
			case PaneTerminal:
				if t := p.ActiveTerminal(); t != nil {
					if t.CustomTitle {
						leaf.Title = t.Title
					}
					cwd := t.Dir
					if t.Session != nil {
						t.VTMu.Lock()
						if t.Session.CWD != "" {
							cwd = t.Session.CWD
						}
						t.VTMu.Unlock()
					}
					if cwd != "" && cwd != ws.Root {
						leaf.Dir = cwd
					}
				}
			case PaneAgent:
				if p.Agent != nil {
					leaf.AgentID = p.Agent.Snapshot().AgentID
				}
			case PaneFiles:
				fc := p.Files
				if fc == nil {
					fc = ws.Files
				}
				if snap := fc.Snapshot(); snap.RelPath != "" {
					leaf.File = snap.RelPath
				}
			}
		}
		return leaf
	}
	axis := "horizontal"
	if n.Axis == SplitVertical {
		axis = "vertical"
	}
	return &daemon.MuxLayoutNodeSpec{
		Axis:  axis,
		Ratio: n.Ratio,
		Left:  dumpLayoutNodeLocked(ws, tab, n.Left),
		Right: dumpLayoutNodeLocked(ws, tab, n.Right),
	}
}

func validateLayoutNodeSpec(n *daemon.MuxLayoutNodeSpec, baseRoot string) error {
	if n == nil {
		return fmt.Errorf("layout node cannot be nil")
	}
	if n.Left != nil || n.Right != nil {
		if n.Left == nil || n.Right == nil {
			return fmt.Errorf("split layout node must specify both left and right")
		}
		if err := validateLayoutNodeSpec(n.Left, baseRoot); err != nil {
			return err
		}
		return validateLayoutNodeSpec(n.Right, baseRoot)
	}
	if n.Kind != "" {
		if _, ok := NormalizePaneKind(strings.ToLower(strings.TrimSpace(n.Kind))); !ok {
			return fmt.Errorf("unknown pane kind %q", n.Kind)
		}
	}
	if d := strings.TrimSpace(n.Dir); d != "" && baseRoot != "" {
		resolved := d
		if !filepath.IsAbs(resolved) {
			resolved = filepath.Join(baseRoot, resolved)
		}
		st, err := os.Stat(filepath.Clean(resolved))
		if err != nil || !st.IsDir() {
			return fmt.Errorf("invalid pane directory %q", n.Dir)
		}
	}
	return nil
}

func (m *WorkspaceManager) muxApplyLayout(ctx context.Context, req daemon.MuxApplyLayoutRequest) (daemon.MuxApplyLayoutResponse, error) {
	spec := req.Spec
	if len(spec.Tabs) == 0 {
		return daemon.MuxApplyLayoutResponse{}, invalidControl("layout spec requires at least one tab")
	}
	validateRoot := m.root
	if !req.NewWorkspace {
		m.mu.RLock()
		existingWS := m.findWorkspaceByTargetLocked(req.Workspace)
		if existingWS != nil {
			validateRoot = existingWS.Root
		}
		m.mu.RUnlock()
		if existingWS == nil {
			return daemon.MuxApplyLayoutResponse{}, notFoundControl("workspace not found")
		}
	}
	for i, ts := range spec.Tabs {
		checkRoot := validateRoot
		if req.NewWorkspace && strings.TrimSpace(spec.Worktree) != "" {
			checkRoot = "" // worktree directory does not exist yet
		}
		if err := validateLayoutNodeSpec(ts.Layout, checkRoot); err != nil {
			return daemon.MuxApplyLayoutResponse{}, invalidControl(fmt.Sprintf("tab %d: %v", i+1, err))
		}
	}

	var ws *Workspace
	var err error
	if req.NewWorkspace {
		if strings.TrimSpace(spec.Worktree) != "" {
			ws, _, err = m.CreateWorktreeWorkspace(ctx, spec.Worktree, "", PaneAgent)
			if err != nil {
				return daemon.MuxApplyLayoutResponse{}, invalidControl(err.Error())
			}
			if title := strings.TrimSpace(spec.Workspace); title != "" {
				m.RenameWorkspace(ws.ID, title)
			}
		} else {
			ws, _ = m.CreateSharedWorkspace(spec.Workspace, PaneAgent)
		}
	}

	type postOpenFile struct {
		fc   *FilesController
		path string
	}
	type postSwitchAgent struct {
		ag      *AgentController
		agentID string
	}
	var toClose []*Pane
	var filesToOpen []postOpenFile
	var agentsToSwitch []postSwitchAgent

	m.mu.Lock()
	if !req.NewWorkspace {
		ws = m.findWorkspaceByTargetLocked(req.Workspace)
		if ws == nil {
			m.mu.Unlock()
			return daemon.MuxApplyLayoutResponse{}, notFoundControl("workspace not found")
		}
		if !req.Force {
			for _, oldPane := range ws.Panes {
				if busy, reason := paneBusyForMuxLocked(oldPane); busy {
					m.mu.Unlock()
					return daemon.MuxApplyLayoutResponse{}, busyControl(reason)
				}
			}
		}
	} else {
		// Verify the freshly created workspace is still registered under lock.
		stillPresent := false
		for _, cur := range m.workspaces {
			if cur == ws {
				stillPresent = true
				break
			}
		}
		if !stillPresent {
			m.mu.Unlock()
			return daemon.MuxApplyLayoutResponse{}, notFoundControl("workspace was closed during layout apply")
		}
	}
	// Snapshot existing panes to tear down cleanly outside the lock.
	for _, oldPane := range ws.Panes {
		toClose = append(toClose, oldPane)
	}
	ws.Panes = map[int]*Pane{}
	ws.tabs = nil
	ws.WorkspaceTab = nil
	ws.nextTabID = 1

	var buildNode func(tab *WorkspaceTab, ns *daemon.MuxLayoutNodeSpec) *LayoutNode
	buildNode = func(tab *WorkspaceTab, ns *daemon.MuxLayoutNodeSpec) *LayoutNode {
		if ns.Left != nil && ns.Right != nil {
			axis := SplitHorizontal
			if strings.EqualFold(strings.TrimSpace(ns.Axis), "vertical") {
				axis = SplitVertical
			}
			ratio := ns.Ratio
			if ratio <= 0 {
				ratio = 0.50
			}
			return &LayoutNode{
				Axis:  axis,
				Ratio: clampRatio(ratio),
				Left:  buildNode(tab, ns.Left),
				Right: buildNode(tab, ns.Right),
			}
		}
		kind := PaneTerminal
		if ns.Kind != "" {
			if k, ok := NormalizePaneKind(strings.ToLower(strings.TrimSpace(ns.Kind))); ok {
				kind = k
			}
		}
		p := m.newPaneWithOptsLocked(ws, tab, kind, terminalSpawnOpts{
			Dir:   ns.Dir,
			Title: ns.Title,
			Cmd:   ns.Cmd,
		})
		if ns.Focused || tab.ActivePaneID == 0 {
			tab.ActivePaneID = p.ID
		}
		if kind == PaneAgent && strings.TrimSpace(ns.AgentID) != "" && p.Agent != nil {
			agentsToSwitch = append(agentsToSwitch, postSwitchAgent{ag: p.Agent, agentID: strings.TrimSpace(ns.AgentID)})
		}
		if kind == PaneFiles && strings.TrimSpace(ns.File) != "" {
			fc := p.Files
			if fc == nil {
				fc = ws.Files
			}
			filesToOpen = append(filesToOpen, postOpenFile{fc: fc, path: strings.TrimSpace(ns.File)})
		}
		return &LayoutNode{PaneID: p.ID}
	}

	var activeTab *WorkspaceTab
	for _, ts := range spec.Tabs {
		tab := &WorkspaceTab{
			ID:    ws.nextTabID,
			Title: strings.TrimSpace(ts.Title),
		}
		ws.nextTabID++
		tab.Layout = buildNode(tab, ts.Layout)
		if tab.ActivePaneID == 0 {
			if leaves := tab.Layout.LeafIDs(); len(leaves) > 0 {
				tab.ActivePaneID = leaves[0]
			}
		}
		ws.tabs = append(ws.tabs, tab)
		if ts.Active || activeTab == nil {
			activeTab = tab
		}
	}
	ws.WorkspaceTab = activeTab
	m.activeWSID = ws.ID
	wi, tasks := m.wsInfoWithInspectLocked(ws)
	m.mu.Unlock()

	for _, old := range toClose {
		go closePaneResources(old)
	}
	for _, sw := range agentsToSwitch {
		_ = sw.ag.SwitchAgent(sw.agentID)
	}
	for _, fo := range filesToOpen {
		_ = fo.fc.OpenFile(ctx, fo.path)
	}
	applyInspectTasks([]*daemon.MuxWorkspaceInfo{&wi}, tasks)
	m.emitChange()
	return daemon.MuxApplyLayoutResponse{OK: true, Workspace: wi}, nil
}
