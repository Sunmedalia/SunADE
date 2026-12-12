package tui

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

type ModalItem struct {
	Label  string
	Detail string
	Badge  string
	Action func()
}

// Modal is the single unified overlay widget powering Command Palette, Quick Open,
// New Workspace/Worktree, Agent/Model/Theme pickers, and API Key setup.
type Modal struct {
	Title       string
	Placeholder string
	Hint        string
	Input       string
	Secret      bool
	Filterable  bool
	Items       []ModalItem
	Visible     []ModalItem
	Selected    int
	OnSubmit    func(input string)

	// Confirm modals accept y/n shortcuts in addition to Enter/Esc.
	Confirm bool

	rect        core.Rect
	mouseSelect bool
	itemRect    core.Rect
	firstItem   int
}

func (m *Modal) refilter() {
	if !m.Filterable {
		m.Visible = m.Items
		return
	}
	q := strings.ToLower(strings.TrimSpace(m.Input))
	if q == "" {
		m.Visible = m.Items
	} else {
		var out []ModalItem
		for _, it := range m.Items {
			hay := strings.ToLower(it.Label + " " + it.Detail + " " + it.Badge)
			if strings.Contains(hay, q) {
				out = append(out, it)
			}
		}
		m.Visible = out
	}
	if m.Selected >= len(m.Visible) {
		m.Selected = max(0, len(m.Visible)-1)
	}
}

func (a *App) openModal(m *Modal) {
	m.refilter()
	a.modal = m
}

func (a *App) drawModal(screenW, screenH int) {
	m := a.modal
	if m == nil {
		return
	}
	w := min(74, screenW-2, max(36, screenW-8))
	listH := min(14, max(0, len(m.Visible)))
	if len(m.Items) > 0 && listH == 0 {
		listH = 1 // show "No matches"
	}
	h := 5 + listH
	if h > screenH-4 {
		h = max(6, screenH-4)
		listH = max(1, h-5)
	}
	x := (screenW - w) / 2
	y := max(1, (screenH-h)/3)
	m.rect = core.Rect{X: x, Y: y, W: w, H: h}
	m.itemRect = core.Rect{}

	a.fill(m.rect, a.styles.Raised)
	inner := a.drawPaneFrame(m.rect, m.Title, "Esc", a.styles.Muted, true, 0)

	// Input field row
	inR := core.Rect{X: inner.X + 1, Y: inner.Y, W: max(0, inner.W-2), H: 1}
	a.fill(inR, a.styles.Surface)
	shown := m.Input
	if m.Secret && len(shown) > 0 {
		shown = strings.Repeat("•", len([]rune(shown)))
	}
	if shown == "" {
		a.put(inR.X+1, inR.Y, max(0, inR.W-2), fitLabel(m.Placeholder, max(0, inR.W-2)), a.styles.Surface.Foreground(a.palette.Muted))
	} else {
		a.put(inR.X+1, inR.Y, max(0, inR.W-2), fitLabel(shown, max(0, inR.W-2)), a.styles.Surface.Foreground(a.palette.FG))
	}
	if a.screen != nil {
		cx := min(inR.X+inR.W-1, inR.X+1+displayWidth(shown))
		a.screen.ShowCursor(cx, inR.Y)
	}

	// Items list
	listY := inner.Y + 2
	if len(m.Items) > 0 {
		if len(m.Visible) == 0 {
			a.put(inner.X+2, listY, max(0, inner.W-4), "No matching items", a.styles.Muted)
		} else {
			start := 0
			if m.Selected >= listH {
				start = m.Selected - listH + 1
			}
			rows := min(listH, len(m.Visible)-start)
			m.itemRect = core.Rect{X: inner.X + 1, Y: listY, W: max(0, inner.W-2), H: rows}
			m.firstItem = start
			for row := 0; row < rows; row++ {
				idx := start + row
				it := m.Visible[idx]
				rowR := core.Rect{X: m.itemRect.X, Y: listY + row, W: m.itemRect.W, H: 1}
				st := a.styles.Raised
				if idx == m.Selected {
					st = a.styles.Selection.Bold(true)
					a.fill(rowR, st)
				}
				bw := 0
				if it.Badge != "" {
					bw = displayWidth(it.Badge) + 2
					a.put(rowR.X+rowR.W-bw, rowR.Y, bw, " "+it.Badge+" ", st.Foreground(a.palette.Accent))
				}
				avail := max(4, rowR.W-bw-2)
				lbl := it.Label
				if it.Detail != "" {
					lbl += "  ·  " + it.Detail
				}
				a.put(rowR.X+1, rowR.Y, avail, fitLabel(lbl, avail), st)
			}
		}
	}

	// Footer hint
	if m.Hint != "" && inner.H >= 3 {
		a.put(inner.X+1, inner.Y+inner.H-1, max(0, inner.W-2), fitLabel(m.Hint, max(0, inner.W-2)), a.styles.Muted)
	}
}

func (a *App) activateModalItem(idx int) bool {
	m := a.modal
	if idx < 0 || idx >= len(m.Visible) || m.Visible[idx].Action == nil {
		return false
	}
	a.modal = nil
	m.Visible[idx].Action()
	return true
}

func (a *App) handleModalKey(e *tcell.EventKey, name string) {
	m := a.modal
	if m == nil {
		return
	}
	if m.Confirm {
		switch name {
		case "y":
			a.activateModalItem(0)
			return
		case "n":
			a.modal = nil
			return
		}
	}
	switch name {
	case "escape":
		a.modal = nil
	case "up", "ctrl+p":
		if m.Selected > 0 {
			m.Selected--
		}
	case "down", "ctrl+n":
		if m.Selected+1 < len(m.Visible) {
			m.Selected++
		}
	case "enter":
		if m.Confirm {
			a.activateModalItem(m.Selected)
			return
		}
		if a.activateModalItem(m.Selected) {
			return
		}
		if m.OnSubmit != nil {
			inp := m.Input
			cb := m.OnSubmit
			a.modal = nil
			cb(inp)
		}
	case "backspace":
		if len(m.Input) > 0 {
			r := []rune(m.Input)
			m.Input = string(r[:len(r)-1])
			m.refilter()
		}
	case "ctrl+u":
		if len(m.Input) > 0 {
			m.Input = ""
			m.refilter()
		}
	default:
		if s := e.Str(); s != "" && !m.Confirm && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
			m.Input += s
			m.refilter()
		}
	}
}

// --- Built-in Modals ---

func (a *App) openCommandPalette() {
	items := []ModalItem{
		{Label: "Toggle Terminal", Detail: "Open / focus / hide (kept alive) the terminal pane", Badge: "Alt+T", Action: func() {
			a.togglePane(core.PaneTerminal)
		}},
		{Label: "Toggle Diff Review", Detail: "Open / focus / hide multi-file Agent & Git diff review", Badge: "Alt+D", Action: func() {
			a.togglePane(core.PaneDiff)
		}},
		{Label: "Toggle Files (Read-Only)", Detail: "Open / focus / hide read-only file browser & viewer", Badge: "Alt+F", Action: func() {
			a.togglePane(core.PaneFiles)
		}},
		{Label: "Git: Local Branches…", Detail: "List local branches and switch this workspace's checkout", Action: a.openBranchModal},
		{Label: "Git: Pull Request", Detail: "Show the current branch's PR, checks, reviews and open PRs (gh)", Action: a.openPRView},
		{Label: "Hide Pane", Detail: "Hide the focused pane but keep it running", Action: a.hideActivePane},
		{Label: "Restore Hidden Pane…", Detail: "Bring back a hidden pane of this tab", Action: a.openHiddenPanesModal},
		{Label: "Close Pane", Detail: "Destroy the focused pane (stops its shell / agent)", Badge: "Alt+W", Action: a.closeActivePane},
		{Label: "Quick Open File", Detail: "Fuzzy open a file into Read-Only preview", Badge: "Ctrl+P", Action: func() {
			a.openQuickOpenModal()
		}},
		{Label: "New Tab", Detail: "Open a new tab with its own layout in this workspace", Badge: "Alt+Shift+N", Action: a.newWorkspaceTab},
		{Label: "Next Tab", Detail: "Switch to the next tab of this workspace", Badge: "Alt+.", Action: func() { a.cycleWorkspaceTab(1) }},
		{Label: "Previous Tab", Detail: "Switch to the previous tab of this workspace", Badge: "Alt+,", Action: func() { a.cycleWorkspaceTab(-1) }},
		{Label: "Switch Tab…", Detail: "Choose a tab in this workspace", Action: a.openWorkspaceTabsModal},
		{Label: "Rename Tab", Detail: "Name the current tab (empty restores auto name)", Action: a.openRenameTabModal},
		{Label: "Close Tab", Detail: "Close the current tab and all of its panes", Badge: "Alt+Shift+W", Action: a.closeActiveTab},
		{Label: "New Workspace", Detail: "Start an isolated workspace in a shared root or Git worktree", Badge: "Alt+N", Action: func() {
			a.openNewWorkspaceModal()
		}},
		{Label: "Rename Workspace", Detail: "Name the current workspace (empty restores auto name)", Action: func() {
			if ws := a.mgr.ActiveWorkspace(); ws != nil {
				a.openRenameWorkspaceModal(ws.ID)
			}
		}},
		{Label: "Close Workspace", Detail: "Close the current workspace and all of its tabs", Action: func() {
			if ws := a.mgr.ActiveWorkspace(); ws != nil {
				a.closeWorkspace(ws.ID)
			}
		}},
		{Label: "New Terminal Session", Detail: "Add a shell session inside the terminal pane", Action: func() {
			a.mgr.AddTerminalTab()
			a.SyncFocusWithActivePane()
		}},
		{Label: "Native Agent Settings…", Detail: "Model, reasoning effort, thinking display, endpoints, safety & budgets", Badge: "/config", Action: a.openNativeSettingsModal},
		{Label: "Switch Agent", Detail: "Choose built-in dodo or an external ACP Agent (Claude/Codex/Gemini)", Action: func() {
			a.openAgentPickerModal()
		}},
		{Label: "Configure Model / Provider", Detail: "Select dodo LLM provider & model (saved to config.json)", Action: func() {
			a.openModelPickerModal()
		}},
		{Label: "Set Reasoning Effort…", Detail: "Configure off / low / medium / high / max reasoning budget", Badge: "/effort", Action: a.openEffortPickerModal},
		{Label: "Set Thinking Display…", Detail: "stream_collapse / expanded / collapsed / hidden", Badge: "/thinking", Action: a.openThinkingDisplayModal},
		{Label: "Toggle Latest Thinking Block", Detail: "Expand or collapse the most recent thinking chain", Badge: "Ctrl+O", Action: func() {
			if ag := a.activeAgent(); ag != nil {
				ag.ToggleLatestThinking()
			}
		}},
		{Label: "Set Provider API Key", Detail: "Save or clear API key in 0600 .agent-secrets.json", Action: func() {
			a.openAPIKeyModal()
		}},
		{Label: "Resume Saved Session…", Detail: "Continue a previous Native Agent conversation in this workspace", Badge: "/sessions", Action: a.openSessionsModal},
		{Label: "Reload Config", Detail: "Reload config.json & secrets and hot-apply to live sessions", Action: func() {
			a.reloadConfig(true)
		}},
		{Label: "Switch Theme", Detail: "dodo (dark), dodo-paper (light), and 18+ presets", Action: func() {
			a.openThemePickerModal()
		}},
		{Label: "Jump to Pending Permission", Detail: "Focus the agent waiting for approval", Badge: "Alt+P", Action: func() {
			a.jumpToPermission()
		}},
		{Label: "Split Right (Choose Pane…)", Detail: "Split horizontally with Agent / Terminal / Diff / Files", Badge: "Alt+V", Action: func() {
			a.openSplitPickerModal(core.SplitHorizontal)
		}},
		{Label: "Split Down (Choose Pane…)", Detail: "Split vertically with Agent / Terminal / Diff / Files", Badge: "Alt+S", Action: func() {
			a.openSplitPickerModal(core.SplitVertical)
		}},
		{Label: "Toggle Pane Zoom", Detail: "Maximize or restore active pane", Badge: "Alt+Z", Action: a.toggleZoom},
		{Label: "Toggle Workspace Sidebar", Detail: "Show or hide the left workspace list", Badge: "Ctrl+B", Action: a.toggleSidebar},
	}
	if ag := a.activeAgent(); ag != nil {
		items = append(items,
			ModalItem{Label: "Agent: Clear Conversation", Detail: "Reset current Agent session", Action: func() {
				if err := ag.Clear(); err != nil {
					a.Toast(err.Error())
					return
				}
				a.Toast("Conversation cleared")
			}},
			ModalItem{Label: "Agent: Rewind Last Checkpoint", Detail: "Undo last dodo file edits", Action: func() {
				go func() {
					msg, err := ag.Rewind(context.Background())
					a.Post(func() {
						if err != nil {
							a.Toast(err.Error())
						} else {
							a.Toast(msg)
						}
					})
				}()
			}},
		)
	}
	if a.daemon != nil {
		items = append(items,
			ModalItem{Label: "Detach from Daemon", Detail: "Leave workspaces running in background", Badge: "Ctrl+Q", Action: func() {
				a.detachReq = true
			}},
			ModalItem{Label: "Shutdown Daemon", Detail: "Stop background daemon and all panes", Action: func() {
				a.RequestQuit()
			}},
		)
	} else {
		items = append(items, ModalItem{Label: "Quit dodo", Detail: "Exit workbench", Badge: "Ctrl+Q", Action: func() {
			a.RequestQuit()
		}})
	}

	a.openModal(&Modal{
		Title:       "Command Palette",
		Placeholder: "Type a command…",
		Hint:        "↑/↓ navigate · Enter run · Esc close",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) openWorkspaceTabsModal() {
	wsID, tabs := a.mgr.WorkspaceTabs()
	items := make([]ModalItem, 0, len(tabs))
	selected := 0
	for i, tab := range tabs {
		if tab.Active {
			selected = i
		}
		detail := ""
		if tab.Hidden > 0 {
			detail = fmt.Sprintf("%d hidden", tab.Hidden)
		}
		items = append(items, ModalItem{
			Label:  tab.Label(),
			Detail: detail,
			Action: func() {
				a.switchWorkspaceTab(wsID, tab.ID)
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Switch Tab",
		Placeholder: "Filter tabs…",
		Hint:        "Click or Enter to switch · Alt+, / Alt+. cycle · Esc cancels",
		Filterable:  true,
		Items:       items,
		Selected:    selected,
		mouseSelect: true,
	})
}

func (a *App) openRenameTabModal() {
	a.openModal(&Modal{
		Title:       "Rename Tab",
		Placeholder: "Tab name (empty = auto)…",
		Hint:        "Enter saves · Esc cancels",
		OnSubmit:    a.mgr.RenameWorkspaceTab,
	})
}

// openRenameWorkspaceModal renames a workspace; an empty name restores the auto name.
func (a *App) openRenameWorkspaceModal(wsID int) {
	a.openModal(&Modal{
		Title:       "Rename Workspace",
		Placeholder: "Workspace name (empty = branch / folder name)…",
		Hint:        "Enter saves · Esc cancels",
		OnSubmit: func(name string) {
			a.mgr.RenameWorkspace(wsID, name)
		},
	})
}

func (a *App) openHiddenPanesModal() {
	hidden := a.mgr.HiddenPanes()
	if len(hidden) == 0 {
		a.Toast("No hidden panes in this tab")
		return
	}
	items := make([]ModalItem, 0, len(hidden))
	for i := len(hidden) - 1; i >= 0; i-- {
		h := hidden[i]
		items = append(items, ModalItem{
			Label:  paneKindLabel(h.Kind),
			Detail: fmt.Sprintf("pane %%%d · kept alive", h.PaneID),
			Action: func() {
				a.mgr.RestorePane(h.PaneID)
				a.SyncFocusWithActivePane()
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Restore Hidden Pane",
		Placeholder: "Filter…",
		Hint:        "Enter restores to its previous slot · Esc cancels",
		Filterable:  true,
		Items:       items,
		mouseSelect: true,
	})
}

// openConfirmModal asks before a destructive action. Extra items offer alternative actions.
func (a *App) openConfirmModal(title, detail, yesLabel string, onYes func(), extra ...ModalItem) {
	items := []ModalItem{{Label: yesLabel, Detail: detail, Badge: "y", Action: onYes}}
	items = append(items, extra...)
	items = append(items, ModalItem{Label: "Cancel", Badge: "n", Action: func() {}})
	a.openModal(&Modal{
		Title:       title,
		Placeholder: detail,
		Hint:        "y / Enter confirm · n / Esc cancel",
		Items:       items,
		Confirm:     true,
		mouseSelect: true,
	})
}

func paneKindLabel(kind core.PaneKind) string {
	switch kind {
	case core.PaneAgent:
		return "Agent"
	case core.PaneTerminal:
		return "Terminal"
	case core.PaneDiff:
		return "Diff Review"
	case core.PaneFiles:
		return "Files"
	}
	return string(kind)
}

func (a *App) openQuickOpenModal() {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil || ws.Files == nil {
		return
	}
	files := ws.Files.AllFiles()
	items := make([]ModalItem, 0, len(files))
	for _, rel := range files {
		r := rel
		items = append(items, ModalItem{
			Label: r,
			Action: func() {
				fp := a.mgr.FocusKind(core.PaneFiles)
				if fp == nil {
					return
				}
				fc := paneFilesCtrl(ws, fp)
				_ = fc.OpenFile(context.Background(), r)
				fv := a.filesView(fp.ID)
				fv.focusTree = false
				fv.codeLine = 0
				fv.codeScroll = 0
				fv.selAnchor = -1
				a.focus = FocusFiles
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Quick Open File (Read-Only)",
		Placeholder: "Filter workspace files…",
		Hint:        "Enter opens file in Read-Only preview · Esc cancels",
		Filterable:  true,
		Items:       items,
	})
}

func (a *App) openSplitPickerModal(axis core.SplitAxis) {
	dirLbl := "Right"
	if axis == core.SplitVertical {
		dirLbl = "Down"
	}
	a.openModal(&Modal{
		Title:       "Split " + dirLbl + " — Choose Pane Type",
		Placeholder: "Select pane type…",
		Hint:        "Click or Enter to split · Esc cancels",
		Filterable:  true,
		mouseSelect: true,
		Items: []ModalItem{
			{Label: "Terminal Pane", Detail: "Live PTY shell in current workspace", Badge: "term", Action: func() {
				_, _ = a.mgr.SplitActive(axis, core.PaneTerminal)
				a.SyncFocusWithActivePane()
			}},
			{Label: "Files Pane (Read-Only)", Detail: "Independent file browser & syntax viewer", Badge: "files", Action: func() {
				_, _ = a.mgr.SplitActive(axis, core.PaneFiles)
				a.SyncFocusWithActivePane()
			}},
			{Label: "Diff Review Pane", Detail: "Multi-file Hunk Diff review", Badge: "diff", Action: func() {
				_, _ = a.mgr.SplitActive(axis, core.PaneDiff)
				a.SyncFocusWithActivePane()
			}},
			{Label: "Agent Pane", Detail: "Additional concurrent AI Agent session", Badge: "agent", Action: func() {
				_, _ = a.mgr.SplitActive(axis, core.PaneAgent)
				a.SyncFocusWithActivePane()
			}},
		},
	})
}

func (a *App) openNewWorkspaceModal() {
	a.openModal(&Modal{
		Title:       "New Workspace",
		Placeholder: "Choose isolation mode…",
		Hint:        "Git Worktree isolates branch, files, terminal cwd & diff review",
		Filterable:  true,
		Items: []ModalItem{
			{
				Label:  "New Git Worktree Workspace",
				Detail: "Create an isolated branch & directory under .worktrees/",
				Badge:  "Recommended",
				Action: func() {
					a.openModal(&Modal{
						Title:       "Create Git Worktree",
						Placeholder: "Branch / workspace name (e.g. fix-auth)…",
						Hint:        "Enter creates worktree & opens Agent · Esc cancels",
						OnSubmit: func(name string) {
							name = strings.TrimSpace(name)
							if name == "" {
								return
							}
							go func() {
								ws, _, err := a.mgr.CreateWorktreeWorkspace(context.Background(), name, "", core.PaneAgent)
								a.Post(func() {
									if err != nil {
										a.Toast("Worktree error: " + err.Error())
										return
									}
									a.SyncFocusWithActivePane()
									a.Toast("Created worktree: " + ws.Branch)
								})
							}()
						},
					})
				},
			},
			{
				Label:  "New Shared Workspace",
				Detail: "Share the current repository root with a fresh Agent & Terminal",
				Action: func() {
					ws, _ := a.mgr.CreateSharedWorkspace("", core.PaneAgent)
					a.SyncFocusWithActivePane()
					a.Toast("Created workspace: " + ws.DisplayTitle())
				},
			},
		},
	})
}

func (a *App) openAgentPickerModal() {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil || ws.PrimaryAgent() == nil {
		return
	}
	ag := ws.PrimaryAgent()
	if p := ws.ActivePane(); p != nil && p.Agent != nil {
		ag = p.Agent
	}
	items := []ModalItem{
		{
			Label:  config.NativeAgentID,
			Detail: "Built-in Go Agent (Anthropic / OpenAI / Gemini / DeepSeek / Ollama)",
			Badge:  "Built-in",
			Action: func() {
				if err := ag.SwitchAgent(config.NativeAgentID); err != nil {
					a.Toast(err.Error())
				}
			},
		},
	}
	for _, id := range config.SortedAgentIDs(a.cfg.Agents) {
		ac := a.cfg.Agents[id]
		if ac.Disabled {
			continue
		}
		aid := id
		name := ac.Name
		if name == "" {
			name = id
		}
		items = append(items, ModalItem{
			Label:  name,
			Detail: ac.Command,
			Badge:  "ACP",
			Action: func() {
				if err := ag.SwitchAgent(aid); err != nil {
					a.Toast(err.Error())
				}
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Switch Agent",
		Placeholder: "Filter agents…",
		Hint:        "Enter switches the active agent of this workspace",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) openModelPickerModal() {
	a.openModelPickerWithRemote("", nil)
}

func (a *App) openModelPickerWithRemote(remotePID string, remote []llm.RemoteModel) {
	ag := a.activeAgent()
	if ag == nil {
		return
	}
	snap := ag.Snapshot()
	providers := a.cfg.NativeAgent.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}
	var items []ModalItem
	selected := 0
	for _, pid := range config.SortedProviderIDs(providers) {
		pc := providers[pid]
		if pc.Disabled {
			continue
		}
		models := append([]config.ModelConfig(nil), pc.Models...)
		include := func(id string, ctxWin int) {
			if id == "" {
				return
			}
			for _, m := range models {
				if strings.EqualFold(m.ID, id) {
					return
				}
			}
			models = append(models, config.ModelConfig{ID: id, ContextWindow: ctxWin})
		}
		include(pc.DefaultModel, 0)
		if snap.ProviderID == pid {
			include(snap.Model, 0)
		}
		for _, catID := range catalogModelsForProvider(pid, pc.Kind) {
			include(catID, 0)
		}
		if pid == remotePID {
			for _, rm := range remote {
				include(rm.ID, rm.ContextWindow)
			}
		}
		_, keySrc := config.ResolveProviderAPIKey(pid, pc, a.cfg.AgentSecrets)
		badge := "no key"
		if keySrc != "" {
			badge = "ready"
		}
		if pid == "ollama" && keySrc == "" {
			badge = "local"
		}
		for _, mod := range models {
			pID, mID := pid, mod.ID
			if mID == "" {
				continue
			}
			label := pID + " / " + mID
			if pID == snap.ProviderID && mID == snap.Model {
				label = "* " + label
				selected = len(items)
			}
			detail := pc.EffectiveName(pID)
			win := mod.ContextWindow
			if win == 0 {
				win = llm.KnownContextWindow(mID, pc, a.cfg.NativeAgent.ContextWindow)
			}
			if win > 0 {
				detail = fmt.Sprintf("%dk · %s", win/1000, detail)
			}
			items = append(items, ModalItem{Label: label, Detail: detail,
				Badge: badge,
				Action: func() {
					if err := ag.SetNativeProviderModel(pID, mID); err != nil {
						a.Toast(err.Error())
						return
					}
					_ = a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
						na.DefaultProvider = pID
						na.DefaultModel = mID
						return nil
					})
					a.Toast(fmt.Sprintf("Model: %s / %s", pID, mID))
				},
			})
		}
	}
	curPID := snap.ProviderID
	if curPID == "" {
		curPID, _, _ = config.ResolveActiveNativeProvider(a.cfg.NativeAgent, a.cfg.AgentSecrets)
	}
	items = append(items,
		ModalItem{
			Label:  "↻ Fetch live models from " + curPID + " API…",
			Detail: "Discover latest models dynamically via /models endpoint",
			Badge:  "Live",
			Action: func() { a.fetchAndOpenModelPicker(curPID) },
		},
		ModalItem{
			Label:  "+ Enter custom model ID…",
			Detail: "Add and switch to any model ID for " + curPID,
			Badge:  "Custom",
			Action: func() { a.openCustomModelModal(ag, curPID) },
		},
	)
	a.openModal(&Modal{
		Title:       "Select LLM Provider & Model",
		Placeholder: "Filter models…",
		Hint:        "* Current model · Enter selects & saves to config.json",
		Filterable:  true,
		mouseSelect: true,
		Selected:    selected,
		Items:       items,
	})
}

func (a *App) openAPIKeyModal() {
	providers := a.cfg.NativeAgent.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}
	var items []ModalItem
	for _, pid := range config.SortedProviderIDs(providers) {
		pID := pid
		pc := providers[pid]
		if pc.Disabled {
			continue
		}
		_, keySrc := config.ResolveProviderAPIKey(pID, pc, a.cfg.AgentSecrets)
		badge := "missing"
		if keySrc != "" {
			badge = keySrc
		} else if pID == "ollama" {
			badge = "local"
		}
		items = append(items, ModalItem{
			Label:  pID,
			Detail: pc.EffectiveName(pID),
			Badge:  badge,
			Action: func() {
				a.openModal(&Modal{
					Title:       "Set API Key for " + pID,
					Placeholder: "Paste API key (empty clears saved key)…",
					Hint:        "Saved securely to 0600 .agent-secrets.json & hot-applied · Esc cancels",
					Secret:      true,
					OnSubmit: func(key string) {
						key = strings.TrimSpace(key)
						if a.cfg.FilePath == "" {
							a.cfg.FilePath = config.Path()
						}
						if a.cfg.AgentSecrets == nil {
							a.cfg.AgentSecrets = map[string]string{}
						}
						if key == "" {
							delete(a.cfg.AgentSecrets, pID)
						} else {
							a.cfg.AgentSecrets[pID] = key
						}
						if err := config.SaveAgentSecrets(a.cfg.FilePath, a.cfg.AgentSecrets); err != nil {
							a.Toast("Save key failed: " + err.Error())
							return
						}
						a.mgr.UpdateConfig(a.cfg)
						a.notifyConfigChanged(a.cfg.FilePath)
						if key == "" {
							a.Toast("Cleared saved API key for " + pID)
						} else {
							a.Toast("Saved API key for " + pID + " (applied live)")
						}
					},
				})
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Configure Provider API Key",
		Placeholder: "Select provider…",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) openThemePickerModal() {
	presets := config.ThemePresets()
	items := make([]ModalItem, 0, len(presets))
	for _, pr := range presets {
		name := pr.Theme.Name
		items = append(items, ModalItem{
			Label:  pr.Label,
			Detail: pr.Description,
			Badge:  pr.Tone(),
			Action: func() {
				a.SetTheme(name, true)
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Switch Theme",
		Placeholder: "Filter themes…",
		Hint:        "Enter applies & saves theme to config.json",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}
