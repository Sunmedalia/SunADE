package tui

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

type configPageKind uint8

const (
	configPageRoot configPageKind = iota
	configPageModel
	configPageMode
	configPageEffort
	configPageThinking
	configPageAPIKeys
	configPageEndpoints
	configPageProviderDetail
	configPageSafety
	configPageHooks
	configPageTheme
	configPageSessions
)

type configPageFrame struct {
	kind       configPageKind
	providerID string
	selected   int
	scroll     int
	filter     string
	filtering  bool
}

type configInlineEdit struct {
	title       string
	placeholder string
	value       string
	secret      bool
	onSubmit    func(string) bool
}

type configItem struct {
	label      string
	detail     string
	badge      string
	badgeStyle string // "" | "accent" | "success" | "warning" | "muted"
	action     func()
}

type configPaneView struct {
	stack            []configPageFrame
	edit             *configInlineEdit
	remotePID        string
	remoteModels     []llm.RemoteModel
	sessions         []harness.SessionSummary
	sessionsErr      string
	sessionsDone     bool
	harnesses        []config.ExternalHarnessStatus
	harnessesDone    bool
	hookProjectScope bool
	listRect         core.Rect
	firstRow         int
}

func newConfigPaneView() *configPaneView {
	return &configPaneView{
		stack: []configPageFrame{{kind: configPageRoot}},
	}
}

func (v *configPaneView) current() *configPageFrame {
	if len(v.stack) == 0 {
		v.stack = []configPageFrame{{kind: configPageRoot}}
	}
	return &v.stack[len(v.stack)-1]
}

func (v *configPaneView) push(frame configPageFrame) {
	v.edit = nil
	v.stack = append(v.stack, frame)
}

func (v *configPaneView) pop() bool {
	if len(v.stack) <= 1 {
		return false
	}
	v.edit = nil
	v.stack = v.stack[:len(v.stack)-1]
	return true
}

func (a *App) configView(paneID int) *configPaneView {
	v, ok := a.configViews[paneID]
	if !ok {
		v = newConfigPaneView()
		a.configViews[paneID] = v
	}
	return v
}

// openConfigPane opens or focuses the interactive Settings pane in the active tab.
func (a *App) openConfigPane() {
	p := a.mgr.FocusKind(core.PaneConfig)
	if p != nil {
		v := a.configView(p.ID)
		if !v.harnessesDone {
			a.refreshConfigHarnesses(v)
		}
	}
	a.SyncFocusWithActivePane()
}

// openHooksConfigPane opens the Settings pane directly on the Agent Hooks page.
func (a *App) openHooksConfigPane() {
	p := a.mgr.FocusKind(core.PaneConfig)
	if p != nil {
		v := a.configView(p.ID)
		v.edit = nil
		a.refreshConfigHarnesses(v)
		v.stack = []configPageFrame{
			{kind: configPageRoot},
			{kind: configPageHooks},
		}
	}
	a.SyncFocusWithActivePane()
}

func (a *App) refreshConfigHarnesses(v *configPaneView) {
	if v == nil {
		return
	}
	projectDir := ""
	if ws := a.mgr.ActiveWorkspace(); ws != nil {
		projectDir = ws.Root
	}
	detect := a.harnessDetectFn
	if detect == nil {
		detect = config.DetectExternalHarnesses
	}
	v.harnesses = detect(config.HarnessDetectOptions{
		ProjectDir: projectDir,
		Project:    v.hookProjectScope,
		ExtraPaths: a.cfg.ExtraPaths,
	})
	v.harnessesDone = true
}

func shortenHomePath(p string) string {
	if p == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(os.PathSeparator)) {
		return "~" + p[len(home):]
	}
	return p
}

func (f configPageFrame) title() string {
	switch f.kind {
	case configPageRoot:
		return "Settings"
	case configPageModel:
		return "Model & Provider"
	case configPageMode:
		return "Default Mode"
	case configPageEffort:
		return "Reasoning Effort"
	case configPageThinking:
		return "Thinking Display"
	case configPageAPIKeys:
		return "API Keys"
	case configPageEndpoints:
		return "Endpoints"
	case configPageProviderDetail:
		return f.providerID
	case configPageSafety:
		return "Safety & Budgets"
	case configPageHooks:
		return "Agent Hooks"
	case configPageTheme:
		return "Theme"
	case configPageSessions:
		return "Sessions"
	default:
		return "Settings"
	}
}

func (a *App) configBreadcrumb(v *configPaneView) string {
	sep := " › "
	if a.ascii {
		sep = " > "
	}
	parts := make([]string, 0, len(v.stack))
	for _, f := range v.stack {
		parts = append(parts, f.title())
	}
	return strings.Join(parts, sep)
}

func (a *App) buildConfigItems(v *configPaneView, paneID int) []configItem {
	cur := v.current()
	ag := a.activeAgent()
	na := a.cfg.NativeAgent
	providers := na.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}

	switch cur.kind {
	case configPageRoot:
		effort := na.ReasoningEffort
		if effort == "" {
			effort = "default"
		}
		mode := na.EffectiveMode()
		provID, _, model := config.ResolveActiveNativeProvider(na, a.cfg.AgentSecrets)
		if ag != nil {
			snap := ag.Snapshot()
			if snap.IsNative {
				if snap.ProviderID != "" {
					provID = snap.ProviderID
					model = snap.Model
				}
				if snap.ReasoningEffort != "" {
					effort = snap.ReasoningEffort
				}
				if snap.Mode != "" {
					mode = snap.Mode
				}
			}
		}
		modeBadgeSt := "accent"
		if mode == "bypass" {
			modeBadgeSt = "warning"
		}
		navGlyph := "›"
		if a.ascii {
			navGlyph = ">"
		}
		modelSummary := model
		if provID != "" && model != "" {
			modelSummary = provID + " / " + model
		}
		return []configItem{
			{
				label:      "Model & Provider",
				detail:     fmt.Sprintf("Active: %s (saved to config.json)", fallback(modelSummary, "not configured")),
				badge:      fallback(model, "select") + " " + navGlyph,
				badgeStyle: "accent",
				action:     func() { v.push(configPageFrame{kind: configPageModel}) },
			},
			{
				label:      "Default Mode",
				detail:     "auto | plan | ask | review | bypass (applies live & saves)",
				badge:      mode + " " + navGlyph,
				badgeStyle: modeBadgeSt,
				action:     func() { v.push(configPageFrame{kind: configPageMode}) },
			},
			{
				label:      "Reasoning Effort",
				detail:     "Thinking budget / effort sent to reasoning models",
				badge:      effort + " " + navGlyph,
				badgeStyle: "accent",
				action:     func() { v.push(configPageFrame{kind: configPageEffort}) },
			},
			{
				label:      "Thinking Display",
				detail:     "How thinking chains appear during & after streaming",
				badge:      na.UI.EffectiveThinkingDisplay() + " " + navGlyph,
				badgeStyle: "muted",
				action:     func() { v.push(configPageFrame{kind: configPageThinking}) },
			},
			{
				label:      "Show Tool Arguments",
				detail:     "Include tool input arguments when expanding tool items",
				badge:      boolBadge(na.UI.EffectiveShowToolArgs()),
				badgeStyle: boolBadgeStyle(na.UI.EffectiveShowToolArgs()),
				action: func() {
					next := !na.UI.EffectiveShowToolArgs()
					if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
						c.UI.ShowToolArgs = &next
						return nil
					}); err != nil {
						a.Toast("Save failed: " + err.Error())
						return
					}
					a.Toast("Show tool args: " + boolBadge(next))
				},
			},
			{
				label:      "Show Timestamps",
				detail:     "Display HH:MM timestamps next to user messages",
				badge:      boolBadge(na.UI.EffectiveShowTimestamps()),
				badgeStyle: boolBadgeStyle(na.UI.EffectiveShowTimestamps()),
				action: func() {
					next := !na.UI.EffectiveShowTimestamps()
					if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
						c.UI.ShowTimestamps = &next
						return nil
					}); err != nil {
						a.Toast("Save failed: " + err.Error())
						return
					}
					a.Toast("Show timestamps: " + boolBadge(next))
				},
			},
			{
				label:      "API Keys (0600 Secrets)",
				detail:     "Set or clear provider API keys and hot-apply to live sessions",
				badge:      "Keys " + navGlyph,
				badgeStyle: "muted",
				action:     func() { v.push(configPageFrame{kind: configPageAPIKeys}) },
			},
			{
				label:      "Provider Endpoints & Custom Models",
				detail:     "Edit BaseURL, allowInsecureHTTP (LAN), or add custom model IDs",
				badge:      "Endpoints " + navGlyph,
				badgeStyle: "muted",
				action:     func() { v.push(configPageFrame{kind: configPageEndpoints}) },
			},
			{
				label:      "Safety, Context & Budgets",
				detail:     "AutoCompact, RepoMap, Sandbox, Sensitive files, Context/Step/Cost limits",
				badge:      "Safety " + navGlyph,
				badgeStyle: "muted",
				action:     func() { v.push(configPageFrame{kind: configPageSafety}) },
			},
			a.rootHooksSummaryItem(v, navGlyph),
			{
				label:      "Theme",
				detail:     "Switch color palette live and persist to config.json",
				badge:      fallback(a.cfg.Theme.Name, "dodo") + " " + navGlyph,
				badgeStyle: "muted",
				action:     func() { v.push(configPageFrame{kind: configPageTheme}) },
			},
			{
				label:      "Session History",
				detail:     "Browse and resume saved Native Agent conversations in this workspace",
				badge:      "Sessions " + navGlyph,
				badgeStyle: "muted",
				action: func() {
					v.sessions = nil
					v.sessionsErr = ""
					v.sessionsDone = false
					if ag != nil {
						s, err := ag.ListSessions(30)
						if err != nil {
							v.sessionsErr = err.Error()
						} else {
							v.sessions = s
						}
					}
					v.sessionsDone = true
					v.push(configPageFrame{kind: configPageSessions})
				},
			},
			{
				label:      "Reload Config from Disk",
				detail:     "Re-read config.json & secrets and hot-apply to all live sessions",
				badge:      "Reload",
				badgeStyle: "accent",
				action:     func() { a.reloadConfig(true) },
			},
		}

	case configPageMode:
		curMode := na.EffectiveMode()
		if ag != nil {
			if m := ag.Snapshot().Mode; m != "" {
				curMode = m
			}
		}
		modes := []struct {
			id, detail, badge, bStyle string
		}{
			{"auto", "Auto-approve low-risk commands & edits (ask on high-risk)", "", ""},
			{"plan", "Read-only planning & analysis (no file edits or commands)", "read-only", "muted"},
			{"ask", "Confirm before file edits & shell commands", "confirm", "muted"},
			{"review", "Read-only code review mode", "read-only", "muted"},
			{"bypass", "Skip interactive permission prompts in workspace (autonomous)", "bypass", "warning"},
		}
		items := make([]configItem, 0, len(modes))
		for _, m := range modes {
			val := m.id
			lbl := m.id
			badge := m.badge
			bStyle := m.bStyle
			if val == curMode {
				lbl = "* " + lbl
				badge = "active"
				bStyle = "success"
				if val == "bypass" {
					bStyle = "warning"
				}
			}
			items = append(items, configItem{
				label:      lbl,
				detail:     m.detail,
				badge:      badge,
				badgeStyle: bStyle,
				action: func() {
					if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
						c.DefaultMode = val
						return nil
					}); err != nil {
						a.Toast("Save mode failed: " + err.Error())
						return
					}
					if ag != nil {
						a.changeMode(ag, val)
					} else {
						a.Toast("Default mode: " + val)
					}
				},
			})
		}
		return items

	case configPageEffort:
		curEffort := na.ReasoningEffort
		if ag != nil {
			curEffort = ag.Snapshot().ReasoningEffort
		}
		options := []struct {
			id, label, detail string
		}{
			{"", "default", "Use provider / model default reasoning behavior"},
			{"off", "off", "Disable or minimize thinking & hide thought summaries"},
			{"low", "low", "Fast lightweight reasoning (~2k token budget)"},
			{"medium", "medium", "Balanced reasoning for everyday coding (~4k token budget)"},
			{"high", "high", "Deep reasoning for complex debugging & architecture (~8k)"},
			{"max", "max", "Maximum reasoning effort (~16k / adaptive max)"},
		}
		items := make([]configItem, 0, len(options))
		for _, opt := range options {
			val := opt.id
			lbl := opt.label
			badge, bStyle := "", ""
			if val == curEffort {
				lbl = "* " + lbl
				badge = "active"
				bStyle = "success"
			}
			items = append(items, configItem{
				label:      lbl,
				detail:     opt.detail,
				badge:      badge,
				badgeStyle: bStyle,
				action:     func() { a.applyEffortPreference(ag, val) },
			})
		}
		return items

	case configPageThinking:
		curTD := na.UI.EffectiveThinkingDisplay()
		if ag != nil {
			if td := ag.Snapshot().ThinkingDisplay; td != "" {
				curTD = td
			}
		}
		options := []struct {
			id, detail string
		}{
			{config.ThinkingDisplayStreamCollapse, "Show compact 6-line live preview while thinking, then auto-fold"},
			{config.ThinkingDisplayExpanded, "Keep thinking chains expanded both during and after streaming"},
			{config.ThinkingDisplayCollapsed, "Keep thinking chains collapsed to a single summary line"},
			{config.ThinkingDisplayHidden, "Hide thinking chains from transcript"},
		}
		items := make([]configItem, 0, len(options))
		for _, opt := range options {
			val := opt.id
			lbl := val
			badge, bStyle := "", ""
			if val == curTD {
				lbl = "* " + lbl
				badge = "active"
				bStyle = "success"
			}
			items = append(items, configItem{
				label:      lbl,
				detail:     opt.detail,
				badge:      badge,
				badgeStyle: bStyle,
				action:     func() { a.applyThinkingDisplayPreference(ag, val) },
			})
		}
		return items

	case configPageModel:
		activePID, _, activeModel := config.ResolveActiveNativeProvider(na, a.cfg.AgentSecrets)
		if ag != nil {
			if snap := ag.Snapshot(); snap.IsNative && snap.ProviderID != "" {
				activePID, activeModel = snap.ProviderID, snap.Model
			}
		}
		var items []configItem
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
			if activePID == pid {
				include(activeModel, 0)
			}
			for _, catID := range catalogModelsForProvider(pid, pc.Kind) {
				include(catID, 0)
			}
			if pid == v.remotePID {
				for _, rm := range v.remoteModels {
					include(rm.ID, rm.ContextWindow)
				}
			}
			_, keySrc := config.ResolveProviderAPIKey(pid, pc, a.cfg.AgentSecrets)
			badge, bStyle := "no key", "muted"
			if keySrc != "" {
				badge, bStyle = "ready", "success"
			} else if pid == "ollama" {
				badge, bStyle = "local", "accent"
			}
			for _, mod := range models {
				pID, mID := pid, mod.ID
				if mID == "" {
					continue
				}
				lbl := pID + " / " + mID
				rowBadge, rowStyle := badge, bStyle
				if pID == activePID && mID == activeModel {
					lbl = "* " + lbl
					rowBadge, rowStyle = "active", "success"
				}
				detail := pc.EffectiveName(pID)
				win := mod.ContextWindow
				if win == 0 {
					win = llm.KnownContextWindow(mID, pc, na.ContextWindow)
				}
				if win > 0 {
					detail = fmt.Sprintf("%s · %s", formatCompactTokens(win), detail)
				}
				items = append(items, configItem{
					label:      lbl,
					detail:     detail,
					badge:      rowBadge,
					badgeStyle: rowStyle,
					action: func() {
						if ag != nil {
							if err := ag.SetNativeProviderModel(pID, mID); err != nil {
								a.Toast(err.Error())
								return
							}
						}
						_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
							c.DefaultProvider = pID
							c.DefaultModel = mID
							return nil
						})
						a.Toast(fmt.Sprintf("Model: %s / %s", pID, mID))
					},
				})
			}
		}
		targetPID := fallback(activePID, "anthropic")
		items = append(items,
			configItem{
				label:      "↻ Fetch live models from " + targetPID + " API…",
				detail:     "Discover latest models dynamically via /models endpoint",
				badge:      "Live",
				badgeStyle: "accent",
				action:     func() { a.fetchConfigPaneModels(paneID, targetPID) },
			},
			configItem{
				label:      "+ Enter custom model ID…",
				detail:     "Add and switch to any model ID for " + targetPID,
				badge:      "Custom",
				badgeStyle: "accent",
				action:     func() { a.startConfigCustomModelEdit(v, ag, targetPID) },
			},
		)
		return items

	case configPageAPIKeys:
		var items []configItem
		for _, pid := range config.SortedProviderIDs(providers) {
			pID := pid
			pc := providers[pid]
			if pc.Disabled {
				continue
			}
			_, keySrc := config.ResolveProviderAPIKey(pID, pc, a.cfg.AgentSecrets)
			badge, bStyle := "missing", "muted"
			if keySrc != "" {
				badge, bStyle = keySrc, "success"
			} else if pID == "ollama" {
				badge, bStyle = "local", "accent"
			}
			items = append(items, configItem{
				label:      pID,
				detail:     pc.EffectiveName(pID),
				badge:      badge,
				badgeStyle: bStyle,
				action: func() {
					v.edit = &configInlineEdit{
						title:       "API Key for " + pID,
						placeholder: "Paste API key (empty clears saved key)…",
						secret:      true,
						onSubmit: func(raw string) bool {
							key := strings.TrimSpace(raw)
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
								return false
							}
							a.mgr.UpdateConfig(a.cfg)
							a.notifyConfigChanged(a.cfg.FilePath)
							if key == "" {
								a.Toast("Cleared saved API key for " + pID)
							} else {
								a.Toast("Saved API key for " + pID + " (applied live)")
							}
							return true
						},
					}
				},
			})
		}
		return items

	case configPageEndpoints:
		navGlyph := "›"
		if a.ascii {
			navGlyph = ">"
		}
		var items []configItem
		for _, pid := range config.SortedProviderIDs(providers) {
			pID := pid
			pc := providers[pid]
			badge, bStyle := pc.Kind+" "+navGlyph, "muted"
			if pc.Disabled {
				badge, bStyle = "disabled", "muted"
			}
			detail := pc.BaseURL
			if detail == "" {
				detail = "(default endpoint)"
			}
			if pc.AllowInsecureHTTP {
				detail += " · http-ok"
			}
			items = append(items, configItem{
				label:      pID + " — " + pc.EffectiveName(pID),
				detail:     detail,
				badge:      badge,
				badgeStyle: bStyle,
				action:     func() { v.push(configPageFrame{kind: configPageProviderDetail, providerID: pID}) },
			})
		}
		return items

	case configPageProviderDetail:
		pID := cur.providerID
		pc := providers[pID]
		return []configItem{
			{
				label:      "Edit BaseURL",
				detail:     fallback(pc.BaseURL, "(default endpoint)"),
				badge:      "Edit",
				badgeStyle: "accent",
				action: func() {
					v.edit = &configInlineEdit{
						title:       "BaseURL for " + pID,
						placeholder: "https://api.example.com/v1 (empty resets)",
						value:       pc.BaseURL,
						onSubmit: func(val string) bool {
							val = strings.TrimSpace(val)
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
								if c.Providers == nil {
									c.Providers = config.DefaultNativeAgentProviders()
								}
								curPC := c.Providers[pID]
								if curPC.Kind == "" {
									curPC = pc
								}
								curPC.BaseURL = val
								c.Providers[pID] = curPC
								return nil
							}); err != nil {
								a.Toast("Save failed: " + err.Error())
								return false
							}
							a.Toast("Updated BaseURL for " + pID)
							return true
						},
					}
				},
			},
			{
				label:      "Allow Insecure HTTP (LAN / Self-hosted)",
				detail:     "Permit plain http:// to non-localhost endpoints (e.g. LAN Ollama/vLLM)",
				badge:      boolBadge(pc.AllowInsecureHTTP),
				badgeStyle: boolBadgeStyle(pc.AllowInsecureHTTP),
				action: func() {
					next := !pc.AllowInsecureHTTP
					if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
						if c.Providers == nil {
							c.Providers = config.DefaultNativeAgentProviders()
						}
						curPC := c.Providers[pID]
						if curPC.Kind == "" {
							curPC = pc
						}
						curPC.AllowInsecureHTTP = next
						c.Providers[pID] = curPC
						return nil
					}); err != nil {
						a.Toast("Save failed: " + err.Error())
						return
					}
					a.Toast(fmt.Sprintf("%s allowInsecureHTTP: %s", pID, boolBadge(next)))
				},
			},
			{
				label:      "Add & Switch to Custom Model ID…",
				detail:     "Use any model ID supported by " + pID,
				badge:      "Custom",
				badgeStyle: "accent",
				action:     func() { a.startConfigCustomModelEdit(v, ag, pID) },
			},
			{
				label:      "Fetch Live Models from Provider API",
				detail:     "Query /models endpoint and open Model list",
				badge:      "Live",
				badgeStyle: "accent",
				action: func() {
					v.push(configPageFrame{kind: configPageModel})
					a.fetchConfigPaneModels(paneID, pID)
				},
			},
		}

	case configPageSafety:
		sens := na.EffectiveSensitiveFilePolicy()
		ctxLbl := "auto"
		if na.ContextWindow > 0 {
			ctxLbl = formatCompactTokens(na.ContextWindow)
		}
		stepLbl := "unlimited"
		if na.MaxStepsPerTurn > 0 {
			stepLbl = strconv.Itoa(na.MaxStepsPerTurn)
		}
		costLbl := "unlimited"
		if na.MaxCostUSDPerTurn > 0 {
			costLbl = fmt.Sprintf("$%.2f", na.MaxCostUSDPerTurn)
		}
		timeoutLbl := fmt.Sprintf("%ds", na.EffectivePermissionTimeoutSec())
		return []configItem{
			{
				label:      "Auto-Compact Context",
				detail:     fmt.Sprintf("Automatically summarize history at %.0f%% context", na.EffectiveCompactionThreshold()*100),
				badge:      boolBadge(na.EffectiveAutoCompact()),
				badgeStyle: boolBadgeStyle(na.EffectiveAutoCompact()),
				action: func() {
					next := !na.EffectiveAutoCompact()
					_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.AutoCompact = &next; return nil })
					a.Toast("Auto-Compact: " + boolBadge(next))
				},
			},
			{
				label:      "Enable Repo Map",
				detail:     "Include compact codebase symbol map in Native Agent context",
				badge:      boolBadge(na.EffectiveEnableRepoMap()),
				badgeStyle: boolBadgeStyle(na.EffectiveEnableRepoMap()),
				action: func() {
					next := !na.EffectiveEnableRepoMap()
					_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.EnableRepoMap = &next; return nil })
					a.Toast("Repo Map: " + boolBadge(next))
				},
			},
			{
				label:      "Sandbox Commands",
				detail:     "Restrict shell execution to workspace sandbox where supported",
				badge:      boolBadge(na.SandboxCommands),
				badgeStyle: boolBadgeStyle(na.SandboxCommands),
				action: func() {
					next := !na.SandboxCommands
					_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.SandboxCommands = next; return nil })
					a.Toast("Sandbox Commands: " + boolBadge(next))
				},
			},
			{
				label:      "Require Command Permission",
				detail:     "Prompt before running shell commands in auto mode",
				badge:      boolBadge(na.EffectiveRequireCommandPermission()),
				badgeStyle: boolBadgeStyle(na.EffectiveRequireCommandPermission()),
				action: func() {
					next := !na.EffectiveRequireCommandPermission()
					_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.RequireCommandPermission = &next; return nil })
					a.Toast("Command Permission: " + boolBadge(next))
				},
			},
			{
				label:      "Sensitive File Policy",
				detail:     "Cycle confirm → block → allow for .env / secrets / SSH files",
				badge:      sens,
				badgeStyle: "accent",
				action: func() {
					next := map[string]string{"confirm": "block", "block": "allow", "allow": "confirm"}[sens]
					if next == "" {
						next = "confirm"
					}
					_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.SensitiveFilePolicy = next; return nil })
					a.Toast("Sensitive File Policy: " + next)
				},
			},
			{
				label:      "Context Window Override",
				detail:     "0 = use model default (or 8192..2000000 tokens)",
				badge:      ctxLbl,
				badgeStyle: "accent",
				action: func() {
					v.edit = &configInlineEdit{
						title:       "Context Window Override",
						placeholder: "0 = auto, or e.g. 200000, 1000000",
						value:       strconv.Itoa(na.ContextWindow),
						onSubmit: func(val string) bool {
							n, err := strconv.Atoi(strings.TrimSpace(val))
							if err != nil || (n != 0 && (n < 8192 || n > 2_000_000)) {
								a.Toast("Enter 0 (auto) or an integer between 8192 and 2000000")
								return false
							}
							if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.ContextWindow = n; return nil }); err != nil {
								a.Toast("Save failed: " + err.Error())
								return false
							}
							if n == 0 {
								a.Toast("Context window override cleared (using model default)")
							} else {
								a.Toast("Context window override: " + formatCompactTokens(n))
							}
							return true
						},
					}
				},
			},
			{
				label:      "Max Steps per Turn",
				detail:     "0 = unlimited (pause turn after N LLM steps)",
				badge:      stepLbl,
				badgeStyle: "accent",
				action: func() {
					v.edit = &configInlineEdit{
						title:       "Max Steps per Turn",
						placeholder: "0 for unlimited (e.g. 25, 50, 100)",
						value:       strconv.Itoa(na.MaxStepsPerTurn),
						onSubmit: func(val string) bool {
							n, err := strconv.Atoi(strings.TrimSpace(val))
							if err != nil || n < 0 || n > config.MaxStepsPerTurnLimit {
								a.Toast("Enter an integer between 0 and 10000")
								return false
							}
							_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.MaxStepsPerTurn = n; return nil })
							a.Toast(fmt.Sprintf("Max steps per turn: %d", n))
							return true
						},
					}
				},
			},
			{
				label:      "Max Cost (USD) per Turn",
				detail:     "0 = unlimited (pause turn when estimated cost exceeds limit)",
				badge:      costLbl,
				badgeStyle: "accent",
				action: func() {
					v.edit = &configInlineEdit{
						title:       "Max Cost USD per Turn",
						placeholder: "0 for unlimited (e.g. 0.50, 2.00)",
						value:       fmt.Sprintf("%.2f", na.MaxCostUSDPerTurn),
						onSubmit: func(val string) bool {
							f, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
							if err != nil || f < 0 || f > 1000 {
								a.Toast("Enter a number between 0 and 1000")
								return false
							}
							_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.MaxCostUSDPerTurn = f; return nil })
							a.Toast(fmt.Sprintf("Max cost per turn: $%.2f", f))
							return true
						},
					}
				},
			},
			{
				label:      "Permission Prompt Timeout (sec)",
				detail:     "0 = default 600s; 30..3600s auto-cancels unanswered prompts",
				badge:      timeoutLbl,
				badgeStyle: "accent",
				action: func() {
					v.edit = &configInlineEdit{
						title:       "Permission Timeout (seconds)",
						placeholder: "0 = default 600s (or 30..3600)",
						value:       strconv.Itoa(na.PermissionTimeoutSec),
						onSubmit: func(val string) bool {
							n, err := strconv.Atoi(strings.TrimSpace(val))
							if err != nil || n < 0 || n > 3600 {
								a.Toast("Enter seconds between 0 and 3600")
								return false
							}
							_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.PermissionTimeoutSec = n; return nil })
							a.Toast(fmt.Sprintf("Permission timeout: %ds", n))
							return true
						},
					}
				},
			},
		}

	case configPageHooks:
		return a.buildHooksConfigItems(v)

	case configPageTheme:
		presets := config.ThemePresets()
		items := make([]configItem, 0, len(presets))
		for _, pr := range presets {
			name := pr.Theme.Name
			lbl := pr.Label
			badge, bStyle := pr.Tone(), "muted"
			if strings.EqualFold(name, a.cfg.Theme.Name) {
				lbl = "* " + lbl
				badge, bStyle = "active", "success"
			}
			items = append(items, configItem{
				label:      lbl,
				detail:     pr.Description,
				badge:      badge,
				badgeStyle: bStyle,
				action:     func() { a.SetTheme(name, true) },
			})
		}
		return items

	case configPageSessions:
		if v.sessionsErr != "" {
			return []configItem{{label: "Failed to list sessions", detail: v.sessionsErr, badge: "error", badgeStyle: "warning"}}
		}
		if len(v.sessions) == 0 {
			return []configItem{{label: "No saved sessions in this workspace", detail: "Start a conversation in dodo to save history"}}
		}
		items := make([]configItem, 0, len(v.sessions))
		for _, s := range v.sessions {
			sid := s.SessionID
			title := s.Title
			if title == "" {
				title = s.PreviewSnippet
			}
			if title == "" {
				title = sid
			}
			detail := fmt.Sprintf("%s · %d msg(s) · %s", s.UpdatedAt.Local().Format("01-02 15:04"), s.MessageCount, s.Model)
			items = append(items, configItem{
				label:      fitLabel(title, 48),
				detail:     detail,
				badge:      s.Mode,
				badgeStyle: "muted",
				action: func() {
					if ag == nil {
						return
					}
					if err := ag.ResumeSession(sid); err != nil {
						a.Toast(err.Error())
						return
					}
					a.Toast("Resumed session " + sid)
				},
			})
		}
		return items
	}
	return nil
}

func boolBadgeStyle(v bool) string {
	if v {
		return "success"
	}
	return "muted"
}

func (a *App) rootHooksSummaryItem(v *configPaneView, navGlyph string) configItem {
	badge := "Hooks"
	bStyle := "muted"
	if v.harnessesDone {
		hooked, detected, needsRepair := 0, 0, 0
		for _, h := range v.harnesses {
			if h.Hooked {
				hooked++
				if h.NeedsRepair {
					needsRepair++
				}
			}
			if h.Detected {
				detected++
			}
		}
		switch {
		case needsRepair > 0:
			badge = fmt.Sprintf("%d hooked · repair", hooked)
			bStyle = "warning"
		case hooked > 0:
			badge = fmt.Sprintf("%d hooked", hooked)
			bStyle = "success"
		case detected > 0:
			badge = fmt.Sprintf("%d detected", detected)
			bStyle = "accent"
		}
	}
	return configItem{
		label:      "Agent Hooks (Harnesses)",
		detail:     "Detect installed harnesses (Claude, Gemini, Codex, Cursor, OpenCode, Pi, AGY) & install/uninstall hooks",
		badge:      badge + " " + navGlyph,
		badgeStyle: bStyle,
		action: func() {
			a.refreshConfigHarnesses(v)
			v.push(configPageFrame{kind: configPageHooks})
		},
	}
}

func (a *App) buildHooksConfigItems(v *configPaneView) []configItem {
	if !v.harnessesDone {
		a.refreshConfigHarnesses(v)
	}
	scope := "user"
	scopeDetail := "Global user settings (~/.claude, ~/.gemini, ~/.codex, ~/.cursor, ~/.pi, ~/.config/opencode) · Enter toggles project"
	if v.hookProjectScope {
		scope = "project"
		wsRoot := "."
		if ws := a.mgr.ActiveWorkspace(); ws != nil && ws.Root != "" {
			wsRoot = shortenHomePath(ws.Root)
		}
		scopeDetail = fmt.Sprintf("Project-local settings (%s) · Enter toggles user", wsRoot)
	}

	items := []configItem{
		{
			label:      "Hook Install Scope",
			detail:     scopeDetail,
			badge:      scope,
			badgeStyle: "accent",
			action: func() {
				v.hookProjectScope = !v.hookProjectScope
				a.refreshConfigHarnesses(v)
				nextScope := "user"
				if v.hookProjectScope {
					nextScope = "project"
				}
				a.Toast("Hook scope: " + nextScope)
			},
		},
	}

	pendingInstall := 0
	hookedCount := 0
	repairCount := 0
	for _, h := range v.harnesses {
		st := h
		if st.SupportsHook {
			if st.Hooked {
				hookedCount++
				if st.NeedsRepair {
					repairCount++
				}
			} else if st.Detected {
				pendingInstall++
			}
			lbl := st.Name
			badge := "install"
			bStyle := "accent"
			if st.Hooked && st.NeedsRepair {
				lbl = "! " + lbl
				badge = "needs repair · manage"
				bStyle = "warning"
			} else if st.Hooked {
				lbl = "* " + lbl
				badge = "hooked · uninstall"
				bStyle = "success"
			} else if !st.Detected {
				badge = "not found · install"
				bStyle = "muted"
			}
			var parts []string
			if st.Hooked && st.NeedsRepair && len(st.HookIssues) > 0 {
				parts = append(parts, st.HookIssues[0])
			} else {
				switch {
				case st.BinaryPath != "":
					parts = append(parts, "installed: "+shortenHomePath(st.BinaryPath))
				case st.ConfigDirHit:
					parts = append(parts, "config dir found")
				default:
					parts = append(parts, "not found in PATH")
				}
			}
			if st.SettingsPath != "" {
				parts = append(parts, a.formatHookDisplayPath(st.SettingsPath))
			}
			items = append(items, configItem{
				label:      lbl,
				detail:     strings.Join(parts, " · "),
				badge:      badge,
				badgeStyle: bStyle,
				action: func() {
					if st.SettingsPath == "" {
						a.Toast("Could not resolve settings path for " + st.Name)
						return
					}
					if st.Hooked && st.NeedsRepair {
						a.openManageRepairHookModal(v, st, scope)
						return
					}
					if st.Hooked {
						a.confirmUninstallSingleHook(v, st, scope)
						return
					}
					a.installSingleHook(v, st)
				},
			})
			continue
		}

		// Detected non-hookable external CLI harness (e.g. OpenCode, Goose, Aider, Antigravity)
		detail := shortenHomePath(st.BinaryPath)
		if st.Note != "" {
			if detail != "" {
				detail += " · " + st.Note
			} else {
				detail = st.Note
			}
		}
		items = append(items, configItem{
			label:      st.Name + " (CLI)",
			detail:     detail,
			badge:      "detected",
			badgeStyle: "muted",
			action: func() {
				if st.ACPAgentID != "" {
					a.Toast(fmt.Sprintf("%s detected — use /agent %s or dodo hook emit --agent %s", st.Name, st.ACPAgentID, st.ID))
					return
				}
				a.Toast(fmt.Sprintf("%s detected (%s)", st.Name, shortenHomePath(st.BinaryPath)))
			},
		})
	}

	if repairCount > 0 {
		items = append(items, configItem{
			label:      fmt.Sprintf("! Repair Outdated Hooks (%d)", repairCount),
			detail:     fmt.Sprintf("Upgrade invalid matchers & resolve dodo binary path in %s scope", scope),
			badge:      "Repair All",
			badgeStyle: "warning",
			action: func() {
				bin, resolved := config.ResolveDodoBinary("")
				repaired, failed := 0, 0
				for _, st := range v.harnesses {
					if !st.SupportsHook || !st.Hooked || !st.NeedsRepair || st.SettingsPath == "" {
						continue
					}
					if _, err := config.InstallExternalHook(st.ID, st.SettingsPath, bin, false); err != nil {
						failed++
					} else {
						repaired++
					}
				}
				a.refreshConfigHarnesses(v)
				if failed > 0 {
					a.Toast(fmt.Sprintf("Repaired %d hook(s), %d failed", repaired, failed))
				} else if !resolved {
					a.Toast(fmt.Sprintf("Repaired %d hook(s) (warning: %q not in PATH)", repaired, bin))
				} else {
					a.Toast(fmt.Sprintf("Repaired %d harness hook(s) using %s", repaired, shortenHomePath(bin)))
				}
			},
		})
	}

	if pendingInstall > 0 {
		items = append(items, configItem{
			label:      fmt.Sprintf("+ Install Hooks for All Detected (%d)", pendingInstall),
			detail:     fmt.Sprintf("Install Dodo hooks for all detected harnesses in %s scope", scope),
			badge:      "Install All",
			badgeStyle: "accent",
			action: func() {
				bin, resolved := config.ResolveDodoBinary("")
				installed, failed := 0, 0
				for _, st := range v.harnesses {
					if !st.SupportsHook || !st.Detected || st.Hooked || st.SettingsPath == "" {
						continue
					}
					if _, err := config.InstallExternalHook(st.ID, st.SettingsPath, bin, false); err != nil {
						failed++
					} else {
						installed++
					}
				}
				a.refreshConfigHarnesses(v)
				if failed > 0 {
					a.Toast(fmt.Sprintf("Installed %d hook(s), %d failed", installed, failed))
				} else if !resolved {
					a.Toast(fmt.Sprintf("Installed hooks for %d harness(es) (warning: %q not in PATH)", installed, bin))
				} else {
					a.Toast(fmt.Sprintf("Installed hooks for %d detected harness(es)", installed))
				}
			},
		})
	}
	if hookedCount > 0 {
		items = append(items, configItem{
			label:      fmt.Sprintf("▶ Test Installed Hooks (%d)", hookedCount),
			detail:     fmt.Sprintf("Verify config schema, dodo binary path, and daemon status in %s scope", scope),
			badge:      "Test",
			badgeStyle: "accent",
			action: func() {
				var hooked []config.ExternalHarnessStatus
				for _, st := range v.harnesses {
					if st.SupportsHook && st.Hooked {
						hooked = append(hooked, st)
					}
				}
				a.openHookDiagnosticsModal(v, hooked)
			},
		})
		items = append(items, configItem{
			label:      fmt.Sprintf("× Uninstall All Dodo Hooks (%d)", hookedCount),
			detail:     fmt.Sprintf("Preview & confirm removing Dodo hooks from all hooked harnesses (%s scope)", scope),
			badge:      "Uninstall All",
			badgeStyle: "warning",
			action: func() {
				a.confirmUninstallAllHooks(v, scope)
			},
		})
	}
	items = append(items, configItem{
		label:      "↻ Rescan Installed Harnesses",
		detail:     "Re-probe PATH, extraPaths, and hook settings files on this machine",
		badge:      "Rescan",
		badgeStyle: "muted",
		action: func() {
			a.refreshConfigHarnesses(v)
			det, hk, rep := 0, 0, 0
			for _, st := range v.harnesses {
				if st.Detected {
					det++
				}
				if st.Hooked {
					hk++
					if st.NeedsRepair {
						rep++
					}
				}
			}
			if rep > 0 {
				a.Toast(fmt.Sprintf("Scanned harnesses: %d detected, %d hooked (%d need repair)", det, hk, rep))
			} else {
				a.Toast(fmt.Sprintf("Scanned harnesses: %d detected, %d hooked", det, hk))
			}
		},
	})

	// Show configured config.json lifecycle hooks (nativeAgent.hooks) with live ON/OFF toggle.
	for i, hk := range a.cfg.NativeAgent.Hooks {
		idx := i
		h := hk
		tool := h.MatchTool
		if tool == "" {
			tool = "*"
		}
		cmdSummary := h.Command
		if len(h.Args) > 0 {
			cmdSummary += " " + strings.Join(h.Args, " ")
		}
		items = append(items, configItem{
			label:      fmt.Sprintf("[dodo] %s (%s)", h.Event, tool),
			detail:     cmdSummary,
			badge:      boolBadge(!h.Disabled),
			badgeStyle: boolBadgeStyle(!h.Disabled),
			action: func() {
				nextDisabled := !h.Disabled
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
					if idx < 0 || idx >= len(c.Hooks) {
						return fmt.Errorf("hook index %d out of range", idx)
					}
					c.Hooks[idx].Disabled = nextDisabled
					return nil
				}); err != nil {
					a.Toast("Save hook failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("Hook %s: %s", h.Event, boolBadge(!nextDisabled)))
			},
		})
	}
	return items
}

func (a *App) installSingleHook(v *configPaneView, st config.ExternalHarnessStatus) {
	bin, resolved := config.ResolveDodoBinary("")
	res, err := config.InstallExternalHook(st.ID, st.SettingsPath, bin, false)
	if err != nil {
		a.Toast("Install failed: " + err.Error())
		return
	}
	a.refreshConfigHarnesses(v)
	if res.AlreadyInstalled {
		a.Toast(st.Name + " hook already installed and up to date")
		return
	}
	msg := fmt.Sprintf("Installed %s hooks (%s)", st.Name, a.formatHookDisplayPath(res.Path))
	if res.Updated > 0 && res.Added == 0 {
		msg = fmt.Sprintf("Repaired %d %s hook(s) (%s)", res.Updated, st.Name, a.formatHookDisplayPath(res.Path))
	} else if res.Updated > 0 {
		msg = fmt.Sprintf("Installed %d & repaired %d %s hook(s) (%s)", res.Added, res.Updated, st.Name, a.formatHookDisplayPath(res.Path))
	}
	if !resolved {
		msg += fmt.Sprintf(" · warning: %q not in PATH", bin)
	}
	a.Toast(msg)
}

func (a *App) openManageRepairHookModal(v *configPaneView, st config.ExternalHarnessStatus, scope string) {
	lines := []string{
		fmt.Sprintf("Target: %s (%s scope)", st.Name, scope),
		fmt.Sprintf("File:   %s", a.formatHookDisplayPath(st.SettingsPath)),
		"Detected issue(s):",
	}
	for _, issue := range st.HookIssues {
		lines = append(lines, "  ! "+issue)
	}
	a.openModal(&Modal{
		Title:     "Manage " + st.Name + " Hooks",
		BodyLines: lines,
		Hint:      "Enter select · Esc cancel",
		Items: []ModalItem{
			{
				Label:  "Repair / Upgrade Hooks",
				Detail: "Fix invalid matchers, missing events, and resolve dodo binary path",
				Badge:  "Repair",
				Action: func() {
					a.installSingleHook(v, st)
				},
			},
			{
				Label:  "Test Hook Diagnostics",
				Detail: "Check settings file, binary path, and daemon reachability",
				Badge:  "Test",
				Action: func() {
					a.openHookDiagnosticsModal(v, []config.ExternalHarnessStatus{st})
				},
			},
			{
				Label:  "Uninstall Hooks…",
				Detail: "Preview entries to remove and confirm",
				Badge:  "Uninstall",
				Action: func() {
					a.confirmUninstallSingleHook(v, st, scope)
				},
			},
			{
				Label:  "Cancel",
				Badge:  "Esc",
				Action: func() {},
			},
		},
		NoBack:      true,
		mouseSelect: true,
	})
}

func (a *App) confirmUninstallSingleHook(v *configPaneView, st config.ExternalHarnessStatus, scope string) {
	plan, err := config.PlanUninstallExternalHook(st.ID, st.SettingsPath)
	if err != nil {
		a.Toast("Uninstall preview failed: " + err.Error())
		return
	}
	if plan.NotFound || plan.Removed == 0 {
		a.refreshConfigHarnesses(v)
		a.Toast("No removable Dodo hooks found for " + st.Name)
		return
	}
	lines := []string{
		fmt.Sprintf("Target: %s (%s scope)", st.Name, scope),
		fmt.Sprintf("File:   %s", a.formatHookDisplayPath(plan.Path)),
		fmt.Sprintf("Will remove %d Dodo hook(s):", plan.Removed),
	}
	lines = append(lines, wrapHookEventLines(plan.RemovedEvents, 64)...)
	if cmd := uniqueHookCommandsSummary(plan.RemovedEntries); cmd != "" {
		lines = append(lines, "Command: "+cmd)
	}
	if plan.PreservedUser {
		lines = append(lines, "(Other user settings & custom hooks will be preserved.)")
	}
	if plan.SkippedCombined > 0 {
		lines = append(lines, fmt.Sprintf("Note: %d combined shell command(s) will be kept untouched.", plan.SkippedCombined))
	}

	a.openConfirmDetailsModal(
		"Confirm Uninstall: "+st.Name+" Hooks",
		lines,
		fmt.Sprintf("Yes, remove %d hook(s)", plan.Removed),
		func() {
			res, uErr := config.UninstallExternalHook(st.ID, st.SettingsPath)
			if uErr != nil {
				a.Toast("Uninstall failed: " + uErr.Error())
				return
			}
			a.refreshConfigHarnesses(v)
			if res.Removed == 0 {
				a.Toast("No Dodo hook removed for " + st.Name)
				return
			}
			dispPath := a.formatHookDisplayPath(res.Path)
			evSummary := strings.Join(res.RemovedEvents, ", ")
			a.Toast(fmt.Sprintf("Uninstalled %s (%d hook(s)) from %s [%s]", st.Name, res.Removed, dispPath, evSummary))
			summaryLines := []string{
				fmt.Sprintf("Deleted %d Dodo hook(s) for %s:", res.Removed, st.Name),
				fmt.Sprintf("File: %s", dispPath),
				"Removed events:",
			}
			summaryLines = append(summaryLines, wrapHookEventLines(res.RemovedEvents, 64)...)
			if res.PreservedUser {
				summaryLines = append(summaryLines, "(Other user settings & custom hooks were preserved.)")
			}
			a.openInfoModal("Uninstalled "+st.Name+" Hooks", summaryLines)
		},
	)
}

func (a *App) confirmUninstallAllHooks(v *configPaneView, scope string) {
	type plannedHarness struct {
		status config.ExternalHarnessStatus
		plan   config.UninstallHookResult
	}
	var planned []plannedHarness
	var skipped []string
	totalEntries := 0
	for _, st := range v.harnesses {
		if !st.SupportsHook || !st.Hooked || st.SettingsPath == "" {
			continue
		}
		plan, err := config.PlanUninstallExternalHook(st.ID, st.SettingsPath)
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s: %v", st.Name, err))
			continue
		}
		if plan.Removed == 0 {
			continue
		}
		planned = append(planned, plannedHarness{status: st, plan: plan})
		totalEntries += plan.Removed
	}
	if len(planned) == 0 {
		if len(skipped) > 0 {
			a.Toast("Cannot auto-uninstall: " + skipped[0])
		} else {
			a.Toast("No removable Dodo hooks found")
		}
		return
	}

	lines := []string{
		fmt.Sprintf("Will remove %d Dodo hook(s) across %d file(s) (%s scope):", totalEntries, len(planned), scope),
	}
	for _, item := range planned {
		lines = append(lines, fmt.Sprintf("  • %s — %s (%d: %s)",
			item.status.Name,
			a.formatHookDisplayPath(item.plan.Path),
			item.plan.Removed,
			strings.Join(item.plan.RemovedEvents, ", "),
		))
	}
	for _, sk := range skipped {
		lines = append(lines, "  ! Skipped "+sk)
	}
	lines = append(lines, "(Other user settings & custom hooks will be preserved.)")

	a.openConfirmDetailsModal(
		fmt.Sprintf("Confirm Uninstall All (%d harness(es))", len(planned)),
		lines,
		fmt.Sprintf("Yes, remove %d hook(s) from %d file(s)", totalEntries, len(planned)),
		func() {
			var deletedLines []string
			var failedLines []string
			removedFiles := 0
			removedEntries := 0
			for _, item := range planned {
				res, err := config.UninstallExternalHook(item.status.ID, item.status.SettingsPath)
				if err != nil {
					failedLines = append(failedLines, fmt.Sprintf("  ! %s: %v", item.status.Name, err))
					continue
				}
				if res.Removed > 0 {
					removedFiles++
					removedEntries += res.Removed
					deletedLines = append(deletedLines, fmt.Sprintf("  • %s — %s (%d: %s)",
						item.status.Name,
						a.formatHookDisplayPath(res.Path),
						res.Removed,
						strings.Join(res.RemovedEvents, ", "),
					))
				}
			}
			a.refreshConfigHarnesses(v)
			if len(failedLines) > 0 {
				a.Toast(fmt.Sprintf("Uninstalled %d hook(s) from %d file(s), %d failed", removedEntries, removedFiles, len(failedLines)))
			} else {
				a.Toast(fmt.Sprintf("Uninstalled %d Dodo hook(s) from %d file(s)", removedEntries, removedFiles))
			}
			summary := []string{
				fmt.Sprintf("Removed %d Dodo hook(s) from %d file(s):", removedEntries, removedFiles),
			}
			summary = append(summary, deletedLines...)
			summary = append(summary, failedLines...)
			summary = append(summary, "(Other user settings & custom hooks were preserved.)")
			a.openInfoModal("Uninstall Complete", summary)
		},
	)
}

func (a *App) openHookDiagnosticsModal(v *configPaneView, targets []config.ExternalHarnessStatus) {
	a.refreshConfigHarnesses(v)
	byID := map[string]config.ExternalHarnessStatus{}
	for _, h := range v.harnesses {
		byID[h.ID] = h
	}
	var lines []string
	if a.daemon != nil {
		lines = append(lines, "[OK] Dodo daemon active (external hooks can reach this session)")
	} else {
		lines = append(lines, "! Running without daemon (--no-daemon): external hooks cannot connect")
	}
	for _, orig := range targets {
		st := orig
		if refreshed, ok := byID[orig.ID]; ok {
			st = refreshed
		}
		if !st.Hooked {
			lines = append(lines, fmt.Sprintf("! %s: not installed (%s)", st.Name, a.formatHookDisplayPath(st.SettingsPath)))
			continue
		}
		if st.NeedsRepair && len(st.HookIssues) > 0 {
			lines = append(lines, fmt.Sprintf("[FAIL] %s (%s): %s", st.Name, a.formatHookDisplayPath(st.SettingsPath), st.HookIssues[0]))
		} else {
			lines = append(lines, fmt.Sprintf("[OK] %s (%s): %d event(s) healthy", st.Name, a.formatHookDisplayPath(st.SettingsPath), len(st.HookEvents)))
		}
	}
	lines = append(lines, "(Tip: run `dodo hook test claude` in terminal for a full live round-trip.)")
	a.openInfoModal("Agent Hook Diagnostics", lines)
}

func (a *App) formatHookDisplayPath(p string) string {
	if p == "" {
		return ""
	}
	if a.mgr != nil {
		if ws := a.mgr.ActiveWorkspace(); ws != nil && ws.Root != "" {
			prefix := ws.Root
			if !strings.HasSuffix(prefix, string(os.PathSeparator)) {
				prefix += string(os.PathSeparator)
			}
			if strings.HasPrefix(p, prefix) {
				return "./" + strings.TrimPrefix(p, prefix)
			}
		}
	}
	short := shortenHomePath(p)
	if len(short) <= 56 {
		return short
	}
	// Preserve the trailing config dir + filename (e.g. "…/.claude/settings.json").
	sep := string(os.PathSeparator)
	parts := strings.Split(short, sep)
	if len(parts) >= 3 {
		tail := strings.Join(parts[len(parts)-2:], sep)
		return "…" + sep + tail
	}
	return short
}

func wrapHookEventLines(events []string, maxWidth int) []string {
	if len(events) == 0 {
		return nil
	}
	var lines []string
	cur := "  • "
	for i, ev := range events {
		sep := ""
		if cur != "  • " {
			sep = ", "
		}
		if cur != "  • " && len(cur)+len(sep)+len(ev) > maxWidth {
			lines = append(lines, cur)
			cur = "  • " + ev
		} else {
			cur += sep + ev
		}
		if i == len(events)-1 {
			lines = append(lines, cur)
		}
	}
	return lines
}

func uniqueHookCommandsSummary(entries []config.RemovedHookEntry) string {
	var cmds []string
	seen := map[string]bool{}
	for _, e := range entries {
		c := strings.TrimSpace(e.Command)
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		cmds = append(cmds, c)
	}
	if len(cmds) == 0 {
		return ""
	}
	if len(cmds) == 1 {
		return cmds[0]
	}
	return fmt.Sprintf("%s (+%d more)", cmds[0], len(cmds)-1)
}

func (a *App) startConfigCustomModelEdit(v *configPaneView, ag *core.AgentController, pID string) {
	v.edit = &configInlineEdit{
		title:       "Custom Model ID (" + pID + ")",
		placeholder: "e.g. deepseek-reasoner, claude-opus-4-6, qwen3:32b…",
		onSubmit: func(raw string) bool {
			mID := strings.TrimSpace(raw)
			if mID == "" {
				return false
			}
			if err := a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
				if na.Providers == nil {
					na.Providers = config.DefaultNativeAgentProviders()
				}
				pc := na.Providers[pID]
				exists := false
				for _, m := range pc.Models {
					if strings.EqualFold(m.ID, mID) {
						exists = true
						break
					}
				}
				if !exists {
					pc.Models = append(pc.Models, config.ModelConfig{ID: mID})
				}
				na.Providers[pID] = pc
				na.DefaultProvider = pID
				na.DefaultModel = mID
				return nil
			}); err != nil {
				a.Toast("Save model failed: " + err.Error())
				return false
			}
			if ag != nil {
				if err := ag.SetNativeProviderModel(pID, mID); err != nil {
					a.Toast(err.Error())
					return false
				}
			}
			a.Toast(fmt.Sprintf("Model: %s / %s", pID, mID))
			return true
		},
	}
}

func (a *App) fetchConfigPaneModels(paneID int, targetProvider string) {
	providers := a.cfg.NativeAgent.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}
	pc, ok := providers[targetProvider]
	if !ok || pc.Disabled {
		a.Toast("No active provider to query models")
		return
	}
	key, _ := config.ResolveProviderAPIKey(targetProvider, pc, a.cfg.AgentSecrets)
	a.Toast("Fetching models from " + targetProvider + "…")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		remote, err := llm.FetchModels(ctx, targetProvider, pc, key, "")
		a.Post(func() {
			if err != nil {
				a.Toast("Fetch models failed: " + err.Error())
				return
			}
			if len(remote) == 0 {
				a.Toast("Provider returned no models")
				return
			}
			v := a.configView(paneID)
			v.remotePID = targetProvider
			v.remoteModels = remote
			a.Toast(fmt.Sprintf("Loaded %d model(s) from %s", len(remote), targetProvider))
		})
	}()
}

func filterConfigItems(items []configItem, q string) []configItem {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return items
	}
	out := make([]configItem, 0, len(items))
	for _, it := range items {
		hay := strings.ToLower(it.label + " " + it.detail + " " + it.badge)
		if strings.Contains(hay, q) {
			out = append(out, it)
		}
	}
	return out
}

func (a *App) drawConfigPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	v := a.configView(p.ID)
	cur := v.current()

	title := "⚙ Config"
	if a.ascii {
		title = "* Config"
	}
	badge := "Esc close"
	if v.edit != nil || cur.filtering || cur.filter != "" || len(v.stack) > 1 {
		badge = "Esc back"
	}
	closable := ws != nil && len(ws.Layout.LeafIDs()) > 1
	inner := a.drawWorkbenchPaneFrame(r, title, badge, a.styles.Muted, focused, closable, p.ID)
	if inner.W < 8 || inner.H < 4 {
		return
	}

	// 1. Breadcrumb / back navigation header bar
	hdrR := core.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: 1}
	a.fill(hdrR, a.styles.Surface)
	hx := inner.X + 1
	if len(v.stack) > 1 {
		backLbl := " ← Back "
		if a.ascii {
			backLbl = " <- Back "
		}
		bw := a.drawPill(hx, inner.Y, backLbl, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		a.registerClick(core.Rect{X: hx, Y: inner.Y, W: bw, H: 1}, func() {
			a.mgr.FocusPane(p.ID)
			a.SyncFocusWithActivePane()
			v.pop()
		})
		hx += bw + 1
	}
	crumb := a.configBreadcrumb(v)
	availHdr := max(0, inner.X+inner.W-hx-1)
	a.put(hx, inner.Y, availHdr, fitLabel(crumb, availHdr), a.styles.Surface.Bold(true))

	y := inner.Y + 1
	bottomLimit := inner.Y + inner.H - 1 // reserve 1 row for bottom hint

	// Reserve inline editor card at bottom when active
	editH := 0
	if v.edit != nil && bottomLimit-y >= 5 {
		editH = 4
	}
	allItems := a.buildConfigItems(v, p.ID)
	availRowsNoSearch := max(1, bottomLimit-editH-y)
	autoSearch := cur.kind == configPageModel && len(allItems) > availRowsNoSearch

	// Search / filter bar (shown automatically on overflow in Model & Provider, or when filtering)
	if (cur.filtering || cur.filter != "" || autoSearch) && y < bottomLimit-editH-1 {
		fR := core.Rect{X: inner.X, Y: y, W: inner.W, H: 1}
		barSt := a.styles.Surface
		if cur.filtering {
			barSt = a.styles.Raised
		}
		a.fill(fR, barSt)
		prefix := "⌕ "
		if a.ascii {
			prefix = "/ "
		}
		pw := a.put(fR.X+1, fR.Y, max(0, fR.W-2), prefix, barSt.Foreground(a.palette.Accent))
		textX := fR.X + 1 + pw
		textAvail := max(0, fR.X+fR.W-1-textX)
		if cur.filter != "" {
			a.put(textX, fR.Y, textAvail, fitLabel(cur.filter, textAvail), barSt.Foreground(a.palette.FG))
		} else {
			ph := "Search models… (/ to search)"
			if cur.filtering {
				if cur.kind == configPageModel {
					ph = "Search models…"
				} else {
					ph = "Filter…"
				}
			}
			a.put(textX, fR.Y, textAvail, fitLabel(ph, textAvail), barSt.Foreground(a.palette.Muted))
		}
		a.registerClick(fR, func() {
			a.mgr.FocusPane(p.ID)
			a.SyncFocusWithActivePane()
			v.edit = nil
			cur.filtering = true
		})
		if focused && cur.filtering && v.edit == nil && a.screen != nil && a.modal == nil {
			cx := min(fR.X+fR.W-1, textX+displayWidth(cur.filter))
			a.screen.ShowCursor(cx, fR.Y)
		}
		y++
	}

	listBottom := bottomLimit - editH
	listH := max(1, listBottom-y)

	// 2. Settings items list
	visible := filterConfigItems(allItems, cur.filter)
	if cur.selected >= len(visible) {
		cur.selected = max(0, len(visible)-1)
	}
	if cur.selected < 0 {
		cur.selected = 0
	}
	if cur.selected < cur.scroll {
		cur.scroll = cur.selected
	}
	if cur.selected >= cur.scroll+listH {
		cur.scroll = cur.selected - listH + 1
	}
	maxScroll := max(0, len(visible)-listH)
	if cur.scroll > maxScroll {
		cur.scroll = maxScroll
	}

	hasSB := len(visible) > listH && inner.W > 12
	contentW := inner.W
	if hasSB {
		contentW--
	}
	v.listRect = core.Rect{X: inner.X, Y: y, W: contentW, H: listH}
	v.firstRow = cur.scroll

	if len(visible) == 0 {
		a.put(inner.X+2, y, max(0, contentW-3), "No matching settings", a.styles.Muted)
	} else {
		sep := "  ·  "
		if a.ascii {
			sep = "  |  "
		}
		rows := min(listH, len(visible)-cur.scroll)
		for row := 0; row < rows; row++ {
			idx := cur.scroll + row
			it := visible[idx]
			rowY := y + row
			rowR := core.Rect{X: inner.X, Y: rowY, W: contentW, H: 1}
			st := a.styles.Base
			if idx == cur.selected {
				st = a.styles.Selection.Bold(true)
				a.fill(rowR, st)
			}
			bw := 0
			if it.badge != "" {
				bw = displayWidth(it.badge) + 2
				bSt := st.Foreground(a.palette.Muted)
				switch it.badgeStyle {
				case "accent":
					bSt = st.Foreground(a.palette.Accent)
				case "success":
					bSt = st.Foreground(a.palette.Success).Bold(true)
				case "warning":
					bSt = st.Foreground(a.palette.Warning).Bold(true)
				}
				if bw < contentW-6 {
					a.put(rowR.X+rowR.W-bw, rowY, bw, " "+it.badge+" ", bSt)
				} else {
					bw = 0
				}
			}
			avail := max(4, contentW-bw-3)
			lw := displayWidth(it.label)
			if it.detail != "" && lw+displayWidth(sep)+4 < avail {
				a.put(rowR.X+2, rowY, avail, fitLabel(it.label, avail), st)
				detSt := st.Foreground(a.palette.Muted)
				if idx == cur.selected {
					detSt = st
				}
				a.put(rowR.X+2+lw, rowY, avail-lw, fitLabel(sep+it.detail, avail-lw), detSt)
			} else {
				a.put(rowR.X+2, rowY, avail, fitLabel(it.label, avail), st)
			}

			clickIdx := idx
			clickAction := it.action
			a.registerClick(rowR, func() {
				a.mgr.FocusPane(p.ID)
				a.SyncFocusWithActivePane()
				v.edit = nil
				cur.filtering = false
				cur.selected = clickIdx
				if clickAction != nil {
					clickAction()
				}
			})
		}
		if hasSB {
			a.drawScrollbar(inner.X+inner.W-1, y, listH, len(visible), cur.scroll, listH)
		}
	}

	// 3. Inline editor panel (when editing text/number/secret)
	if editH > 0 && v.edit != nil {
		ey := listBottom
		g := a.glyphs()
		a.put(inner.X, ey, inner.W, strings.Repeat(g.h, inner.W), a.styles.BorderFocus)
		a.fill(core.Rect{X: inner.X, Y: ey + 1, W: inner.W, H: editH - 1}, a.styles.Raised)
		a.put(inner.X+1, ey+1, max(0, inner.W-2), fitLabel(v.edit.title, max(0, inner.W-2)), a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
		inR := core.Rect{X: inner.X + 1, Y: ey + 2, W: max(0, inner.W-2), H: 1}
		a.fill(inR, a.styles.Surface)
		shown := v.edit.value
		if v.edit.secret && len(shown) > 0 {
			shown = strings.Repeat("•", len([]rune(shown)))
		}
		if shown == "" {
			a.put(inR.X+1, inR.Y, max(0, inR.W-2), fitLabel(v.edit.placeholder, max(0, inR.W-2)), a.styles.Surface.Foreground(a.palette.Muted))
		} else {
			a.put(inR.X+1, inR.Y, max(0, inR.W-2), fitLabel(shown, max(0, inR.W-2)), a.styles.Surface.Foreground(a.palette.FG))
		}
		if focused && a.screen != nil && a.modal == nil {
			cx := min(inR.X+inR.W-1, inR.X+1+displayWidth(shown))
			a.screen.ShowCursor(cx, inR.Y)
		}
		a.put(inner.X+1, ey+3, max(0, inner.W-2), fitLabel("Enter save · Esc cancel edit", max(0, inner.W-2)), a.styles.Raised.Foreground(a.palette.Muted))
	}

	// 4. Footer hint line
	hint := "j/k move · Enter select · / filter · Esc close"
	if v.edit != nil {
		hint = "Editing value · Enter save · Esc back to " + cur.title()
	} else if cur.filtering {
		hint = "Filtering · Enter keep · Esc clear"
	} else if len(v.stack) > 1 {
		hint = "j/k move · Enter select · / filter · Esc back"
	}
	a.put(inner.X+1, bottomLimit, max(0, inner.W-2), fitLabel(hint, max(0, inner.W-2)), a.styles.Muted)
}

func (a *App) handleConfigKey(e *tcell.EventKey, name string) {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil {
		return
	}
	p := ws.ActivePane()
	if p == nil || p.Kind != core.PaneConfig {
		return
	}
	v := a.configView(p.ID)
	cur := v.current()

	// 1. Inline editor active: Esc steps back to the current config page.
	if v.edit != nil {
		switch name {
		case "escape":
			v.edit = nil
		case "enter":
			ed := v.edit
			if ed.onSubmit == nil || ed.onSubmit(ed.value) {
				v.edit = nil
			}
		case "backspace":
			if len(v.edit.value) > 0 {
				r := []rune(v.edit.value)
				v.edit.value = string(r[:len(r)-1])
			}
		case "ctrl+u":
			v.edit.value = ""
		default:
			if s := e.Str(); s != "" && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
				v.edit.value += s
			}
		}
		return
	}

	allItems := a.buildConfigItems(v, p.ID)
	visible := filterConfigItems(allItems, cur.filter)

	// 2. Inline filter typing active: Esc clears filter first.
	if cur.filtering {
		switch name {
		case "escape":
			cur.filtering = false
			cur.filter = ""
			cur.selected = 0
			cur.scroll = 0
		case "enter":
			cur.filtering = false
		case "up", "ctrl+p":
			if cur.selected > 0 {
				cur.selected--
			}
		case "down", "ctrl+n":
			if cur.selected+1 < len(visible) {
				cur.selected++
			}
		case "backspace":
			if len(cur.filter) > 0 {
				r := []rune(cur.filter)
				cur.filter = string(r[:len(r)-1])
				cur.selected = 0
				cur.scroll = 0
			} else {
				cur.filtering = false
			}
		case "ctrl+u":
			cur.filter = ""
			cur.selected = 0
			cur.scroll = 0
		default:
			if s := e.Str(); s != "" && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
				cur.filter += s
				cur.selected = 0
				cur.scroll = 0
			}
		}
		return
	}

	// 3. Normal list navigation: Esc steps back one level (filter -> parent page -> close pane).
	switch name {
	case "escape":
		if cur.filter != "" {
			cur.filter = ""
			cur.selected = 0
			cur.scroll = 0
			return
		}
		if v.pop() {
			return
		}
		if a.mgr.CanClosePane(p.ID) {
			a.closePane(p.ID)
		}
	case "backspace", "h", "left":
		v.pop()
	case "/":
		cur.filtering = true
	case "j", "down", "ctrl+n":
		if cur.selected+1 < len(visible) {
			cur.selected++
		}
	case "k", "up", "ctrl+p":
		if cur.selected > 0 {
			cur.selected--
		}
	case "g", "home":
		cur.selected = 0
		cur.scroll = 0
	case "G", "end":
		if len(visible) > 0 {
			cur.selected = len(visible) - 1
		}
	case "enter", "space", "l", "right":
		if cur.selected >= 0 && cur.selected < len(visible) && visible[cur.selected].action != nil {
			visible[cur.selected].action()
		}
	}
}
