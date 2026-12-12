package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/core"
)

func (a *App) activeAgent() *core.AgentController {
	ws := a.mgr.ActiveWorkspace()
	if ws == nil {
		return nil
	}
	if p := ws.ActivePane(); p != nil && p.Agent != nil {
		return p.Agent
	}
	return ws.PrimaryAgent()
}

func boolBadge(v bool) string {
	if v {
		return "ON"
	}
	return "OFF"
}

func (a *App) applyEffortPreference(ag *core.AgentController, effort string) {
	norm, ok := config.NormalizeReasoningEffort(effort)
	if !ok {
		a.Toast(fmt.Sprintf("Invalid effort %q (expected off|low|medium|high|max)", effort))
		return
	}
	if err := a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
		na.ReasoningEffort = norm
		return nil
	}); err != nil {
		a.Toast("Save effort failed: " + err.Error())
		return
	}
	if ag != nil {
		_ = ag.SetReasoningEffort(norm)
	}
	lbl := norm
	if lbl == "" {
		lbl = "default"
	}
	a.Toast("Reasoning effort: " + lbl)
}

func (a *App) applyThinkingDisplayPreference(ag *core.AgentController, mode string) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "stream":
		mode = config.ThinkingDisplayStreamCollapse
	case "expand":
		mode = config.ThinkingDisplayExpanded
	case "collapse":
		mode = config.ThinkingDisplayCollapsed
	case "hide", "off":
		mode = config.ThinkingDisplayHidden
	}
	if !config.ValidThinkingDisplay(mode) {
		a.Toast(fmt.Sprintf("Invalid thinking display %q (stream_collapse|expanded|collapsed|hidden)", mode))
		return
	}
	if mode == "" {
		mode = config.ThinkingDisplayStreamCollapse
	}
	if ag != nil {
		if err := ag.SetThinkingDisplay(mode); err != nil {
			a.Toast(err.Error())
			return
		}
	}
	if err := a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
		na.UI.ThinkingDisplay = mode
		return nil
	}); err != nil {
		a.Toast("Saved in memory (disk save failed: " + err.Error() + ")")
		return
	}
	a.Toast("Thinking display: " + mode)
}

func (a *App) openNativeSettingsModal() {
	ag := a.activeAgent()
	na := a.cfg.NativeAgent
	effort := na.ReasoningEffort
	if effort == "" {
		effort = "default"
	}
	provID, _, model := config.ResolveActiveNativeProvider(na, a.cfg.AgentSecrets)
	if ag != nil {
		snap := ag.Snapshot()
		if snap.IsNative && snap.ProviderID != "" {
			provID = snap.ProviderID
			model = snap.Model
			if snap.ReasoningEffort != "" {
				effort = snap.ReasoningEffort
			}
		}
	}
	items := []ModalItem{
		{
			Label:  "Model & Provider",
			Detail: fmt.Sprintf("Active: %s / %s (saved to config.json)", provID, model),
			Badge:  "Model",
			Action: a.openModelPickerModal,
		},
		{
			Label:  "Reasoning Effort",
			Detail: "Thinking budget / effort sent to reasoning models",
			Badge:  effort,
			Action: a.openEffortPickerModal,
		},
		{
			Label:  "Thinking Display",
			Detail: "How thinking chains appear during & after streaming",
			Badge:  na.UI.EffectiveThinkingDisplay(),
			Action: a.openThinkingDisplayModal,
		},
		{
			Label:  "Show Tool Arguments",
			Detail: "Include tool input arguments when expanding tool items",
			Badge:  boolBadge(na.UI.EffectiveShowToolArgs()),
			Action: func() {
				next := !na.UI.EffectiveShowToolArgs()
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
					c.UI.ShowToolArgs = &next
					return nil
				}); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Show tool args: " + boolBadge(next))
				a.openNativeSettingsModal()
			},
		},
		{
			Label:  "Show Timestamps",
			Detail: "Display HH:MM timestamps next to user messages",
			Badge:  boolBadge(na.UI.EffectiveShowTimestamps()),
			Action: func() {
				next := !na.UI.EffectiveShowTimestamps()
				if err := a.persistNativeConfig(func(c *config.NativeAgentConfig) error {
					c.UI.ShowTimestamps = &next
					return nil
				}); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast("Show timestamps: " + boolBadge(next))
				a.openNativeSettingsModal()
			},
		},
		{
			Label:  "API Keys (0600 Secrets)",
			Detail: "Set or clear provider API keys and hot-apply to live sessions",
			Badge:  "Keys",
			Action: a.openAPIKeyModal,
		},
		{
			Label:  "Provider Endpoints & Custom Models",
			Detail: "Edit BaseURL, allowInsecureHTTP (LAN), or add custom model IDs",
			Badge:  "Endpoints",
			Action: a.openProviderEndpointsModal,
		},
		{
			Label:  "Safety, Context & Budgets",
			Detail: "AutoCompact, RepoMap, Sandbox, Sensitive files, Step/Cost limits",
			Badge:  "Safety",
			Action: a.openSafetyBudgetsModal,
		},
		{
			Label:  "Session History",
			Detail: "Browse and resume saved Native Agent conversations in this workspace",
			Badge:  "/sessions",
			Action: a.openSessionsModal,
		},
		{
			Label:  "Reload Config from Disk",
			Detail: "Re-read config.json & secrets and hot-apply to all live sessions",
			Badge:  "Reload",
			Action: func() { a.reloadConfig(true) },
		},
	}
	a.openModal(&Modal{
		Title:       "Native Agent Settings",
		Placeholder: "Filter settings…",
		Hint:        "Preferences are saved to config.json & applied live · Esc close",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) openEffortPickerModal() {
	a.openEffortPicker(nil)
}

func (a *App) openEffortDropdown(anchor core.Rect) {
	a.openEffortPicker(&anchor)
}

func (a *App) openEffortPicker(anchor *core.Rect) {
	ag := a.activeAgent()
	cur := a.cfg.NativeAgent.ReasoningEffort
	if ag != nil {
		cur = ag.Snapshot().ReasoningEffort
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
	var items []ModalItem
	selected := 0
	for i, opt := range options {
		val := opt.id
		lbl := opt.label
		if val == cur {
			lbl = "* " + lbl
			selected = i
		}
		items = append(items, ModalItem{
			Label:  lbl,
			Detail: opt.detail,
			Action: func() { a.applyEffortPreference(ag, val) },
		})
	}
	title := "Reasoning Effort"
	if anchor != nil {
		title = "Effort"
	}
	a.openModal(&Modal{
		Title:       title,
		Placeholder: "Select effort level…",
		Hint:        "* Current · Enter applies live & saves to config.json",
		Items:       items,
		Selected:    selected,
		Dropdown:    anchor != nil,
		Anchor:      anchor,
		mouseSelect: true,
	})
}

func (a *App) openModeDropdown(ag *core.AgentController, anchor *core.Rect) {
	if ag == nil {
		ag = a.activeAgent()
	}
	if ag == nil {
		return
	}
	cur := ag.Snapshot().Mode
	options := []struct {
		id, detail, badge string
	}{
		{"auto", "Auto-approve low-risk commands & edits", ""},
		{"plan", "Read-only planning & analysis", "read-only"},
		{"ask", "Confirm before file edits & commands", "confirm"},
		{"review", "Read-only code review", "read-only"},
		{"bypass", "Skip permission prompts in workspace", "bypass"},
	}
	var items []ModalItem
	selected := 0
	for i, opt := range options {
		val := opt.id
		lbl := opt.id
		if val == cur {
			lbl = "* " + lbl
			selected = i
		}
		items = append(items, ModalItem{
			Label:  lbl,
			Detail: opt.detail,
			Badge:  opt.badge,
			Action: func() { a.changeMode(ag, val) },
		})
	}
	title := "Mode"
	if anchor == nil {
		title = "Select Agent Mode"
	}
	a.openModal(&Modal{
		Title:       title,
		Placeholder: "Select mode…",
		Hint:        "* Current · Tab cycles modes · Esc closes",
		Items:       items,
		Selected:    selected,
		Dropdown:    anchor != nil,
		Anchor:      anchor,
		mouseSelect: true,
	})
}

func (a *App) openThinkingDisplayModal() {
	ag := a.activeAgent()
	cur := a.cfg.NativeAgent.UI.EffectiveThinkingDisplay()
	if ag != nil {
		if td := ag.Snapshot().ThinkingDisplay; td != "" {
			cur = td
		}
	}
	options := []struct {
		id, detail string
	}{
		{config.ThinkingDisplayStreamCollapse, "Show compact 6-line live preview while thinking, then auto-fold to 1-line summary"},
		{config.ThinkingDisplayExpanded, "Keep thinking chains expanded both during and after streaming"},
		{config.ThinkingDisplayCollapsed, "Keep thinking chains collapsed to a single summary line (click or Ctrl+O to expand)"},
		{config.ThinkingDisplayHidden, "Hide thinking chains from transcript (still retained if switched back)"},
	}
	var items []ModalItem
	selected := 0
	for i, opt := range options {
		val := opt.id
		lbl := val
		if val == cur {
			lbl = "* " + lbl
			selected = i
		}
		items = append(items, ModalItem{
			Label:  lbl,
			Detail: opt.detail,
			Action: func() { a.applyThinkingDisplayPreference(ag, val) },
		})
	}
	a.openModal(&Modal{
		Title:       "Thinking Chain Display",
		Placeholder: "Select thinking display mode…",
		Hint:        "* Current · Ctrl+O toggles latest · t toggles all in browse mode",
		Items:       items,
		Selected:    selected,
		mouseSelect: true,
	})
}

func (a *App) openProviderEndpointsModal() {
	providers := a.cfg.NativeAgent.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}
	var items []ModalItem
	for _, pid := range config.SortedProviderIDs(providers) {
		pID := pid
		pc := providers[pid]
		badge := pc.Kind
		if pc.Disabled {
			badge = "disabled"
		}
		detail := pc.BaseURL
		if detail == "" {
			detail = "(default endpoint)"
		}
		if pc.AllowInsecureHTTP {
			detail += " · http-ok"
		}
		items = append(items, ModalItem{
			Label:  pID + " — " + pc.EffectiveName(pID),
			Detail: detail,
			Badge:  badge,
			Action: func() { a.openEditProviderModal(pID) },
		})
	}
	a.openModal(&Modal{
		Title:       "Provider Endpoints & Models",
		Placeholder: "Select provider to configure…",
		Hint:        "Enter edits BaseURL, LAN HTTP, or custom model · Esc back",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) openEditProviderModal(pID string) {
	providers := a.cfg.NativeAgent.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}
	pc := providers[pID]
	items := []ModalItem{
		{
			Label:  "Edit BaseURL",
			Detail: pc.BaseURL,
			Action: func() {
				a.openModal(&Modal{
					Title:       "BaseURL for " + pID,
					Placeholder: "https://api.example.com/v1 (empty resets)",
					Input:       pc.BaseURL,
					Hint:        "Enter saves to config.json & hot-rebuilds provider",
					OnSubmit: func(val string) {
						val = strings.TrimSpace(val)
						if err := a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
							if na.Providers == nil {
								na.Providers = config.DefaultNativeAgentProviders()
							}
							cur := na.Providers[pID]
							if cur.Kind == "" {
								cur = pc
							}
							cur.BaseURL = val
							na.Providers[pID] = cur
							return nil
						}); err != nil {
							a.Toast("Save failed: " + err.Error())
							return
						}
						a.Toast("Updated BaseURL for " + pID)
					},
				})
			},
		},
		{
			Label:  "Allow Insecure HTTP (LAN / Self-hosted)",
			Detail: "Permit plain http:// to non-localhost endpoints (e.g. LAN Ollama/vLLM)",
			Badge:  boolBadge(pc.AllowInsecureHTTP),
			Action: func() {
				next := !pc.AllowInsecureHTTP
				if err := a.persistNativeConfig(func(na *config.NativeAgentConfig) error {
					if na.Providers == nil {
						na.Providers = config.DefaultNativeAgentProviders()
					}
					cur := na.Providers[pID]
					if cur.Kind == "" {
						cur = pc
					}
					cur.AllowInsecureHTTP = next
					na.Providers[pID] = cur
					return nil
				}); err != nil {
					a.Toast("Save failed: " + err.Error())
					return
				}
				a.Toast(fmt.Sprintf("%s allowInsecureHTTP: %s", pID, boolBadge(next)))
				a.openEditProviderModal(pID)
			},
		},
		{
			Label:  "Add & Switch to Custom Model ID…",
			Detail: "Use any model ID supported by " + pID,
			Action: func() { a.openCustomModelModal(a.activeAgent(), pID) },
		},
		{
			Label:  "Fetch Live Models from Provider API",
			Detail: "Query /models endpoint and open Model Picker",
			Action: func() { a.fetchAndOpenModelPicker(pID, nil) },
		},
	}
	a.openModal(&Modal{
		Title:       "Configure Provider: " + pID,
		Placeholder: "Choose setting…",
		Hint:        "Enter edits & persists · Esc close",
		Items:       items,
		mouseSelect: true,
	})
}

func (a *App) openCustomModelModal(ag *core.AgentController, pID string) {
	a.openModal(&Modal{
		Title:       "Custom Model ID (" + pID + ")",
		Placeholder: "e.g. deepseek-reasoner, claude-opus-4-6, qwen3:32b…",
		Hint:        "Enter adds model to provider, switches & saves to config.json",
		OnSubmit: func(raw string) {
			mID := strings.TrimSpace(raw)
			if mID == "" {
				return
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
				return
			}
			if ag != nil {
				if err := ag.SetNativeProviderModel(pID, mID); err != nil {
					a.Toast(err.Error())
					return
				}
			}
			a.Toast(fmt.Sprintf("Model: %s / %s", pID, mID))
		},
	})
}

func (a *App) fetchAndOpenModelPicker(targetProvider string, anchor *core.Rect) {
	providers := a.cfg.NativeAgent.Providers
	if len(providers) == 0 {
		providers = config.DefaultNativeAgentProviders()
	}
	pID := targetProvider
	if pID == "" {
		if ag := a.activeAgent(); ag != nil {
			pID = ag.Snapshot().ProviderID
		}
	}
	if pID == "" {
		pID, _, _ = config.ResolveActiveNativeProvider(a.cfg.NativeAgent, a.cfg.AgentSecrets)
	}
	pc, ok := providers[pID]
	if !ok || pc.Disabled {
		a.Toast("No active provider to query models")
		return
	}
	key, _ := config.ResolveProviderAPIKey(pID, pc, a.cfg.AgentSecrets)
	a.Toast("Fetching models from " + pID + "…")
	var anchorCopy *core.Rect
	if anchor != nil {
		c := *anchor
		anchorCopy = &c
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		remote, err := llm.FetchModels(ctx, pID, pc, key, "")
		a.Post(func() {
			if err != nil {
				a.Toast("Fetch models failed: " + err.Error())
				return
			}
			if len(remote) == 0 {
				a.Toast("Provider returned no models")
				return
			}
			a.openModelPickerWithRemote(pID, remote, anchorCopy)
		})
	}()
}

func (a *App) openSafetyBudgetsModal() {
	na := a.cfg.NativeAgent
	sens := na.EffectiveSensitiveFilePolicy()
	stepLbl := "unlimited"
	if na.MaxStepsPerTurn > 0 {
		stepLbl = strconv.Itoa(na.MaxStepsPerTurn)
	}
	costLbl := "unlimited"
	if na.MaxCostUSDPerTurn > 0 {
		costLbl = fmt.Sprintf("$%.2f", na.MaxCostUSDPerTurn)
	}
	timeoutLbl := fmt.Sprintf("%ds", na.EffectivePermissionTimeoutSec())
	items := []ModalItem{
		{
			Label:  "Auto-Compact Context",
			Detail: fmt.Sprintf("Automatically summarize history at %.0f%% context", na.EffectiveCompactionThreshold()*100),
			Badge:  boolBadge(na.EffectiveAutoCompact()),
			Action: func() {
				next := !na.EffectiveAutoCompact()
				_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.AutoCompact = &next; return nil })
				a.Toast("Auto-Compact: " + boolBadge(next))
				a.openSafetyBudgetsModal()
			},
		},
		{
			Label:  "Enable Repo Map",
			Detail: "Include compact codebase symbol map in Native Agent context",
			Badge:  boolBadge(na.EffectiveEnableRepoMap()),
			Action: func() {
				next := !na.EffectiveEnableRepoMap()
				_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.EnableRepoMap = &next; return nil })
				a.Toast("Repo Map: " + boolBadge(next))
				a.openSafetyBudgetsModal()
			},
		},
		{
			Label:  "Sandbox Commands",
			Detail: "Restrict shell execution to workspace sandbox where supported",
			Badge:  boolBadge(na.SandboxCommands),
			Action: func() {
				next := !na.SandboxCommands
				_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.SandboxCommands = next; return nil })
				a.Toast("Sandbox Commands: " + boolBadge(next))
				a.openSafetyBudgetsModal()
			},
		},
		{
			Label:  "Require Command Permission",
			Detail: "Prompt before running shell commands in auto mode",
			Badge:  boolBadge(na.EffectiveRequireCommandPermission()),
			Action: func() {
				next := !na.EffectiveRequireCommandPermission()
				_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.RequireCommandPermission = &next; return nil })
				a.Toast("Command Permission: " + boolBadge(next))
				a.openSafetyBudgetsModal()
			},
		},
		{
			Label:  "Sensitive File Policy",
			Detail: "Cycle confirm → block → allow for .env / secrets / SSH files",
			Badge:  sens,
			Action: func() {
				next := map[string]string{"confirm": "block", "block": "allow", "allow": "confirm"}[sens]
				if next == "" {
					next = "confirm"
				}
				_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.SensitiveFilePolicy = next; return nil })
				a.Toast("Sensitive File Policy: " + next)
				a.openSafetyBudgetsModal()
			},
		},
		{
			Label:  "Max Steps per Turn",
			Detail: "0 = unlimited (pause turn after N LLM steps)",
			Badge:  stepLbl,
			Action: func() {
				a.openModal(&Modal{
					Title:       "Max Steps per Turn",
					Placeholder: "0 for unlimited (e.g. 25, 50, 100)",
					Input:       strconv.Itoa(na.MaxStepsPerTurn),
					OnSubmit: func(val string) {
						n, err := strconv.Atoi(strings.TrimSpace(val))
						if err != nil || n < 0 || n > config.MaxStepsPerTurnLimit {
							a.Toast("Enter an integer between 0 and 10000")
							return
						}
						_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.MaxStepsPerTurn = n; return nil })
						a.Toast(fmt.Sprintf("Max steps per turn: %d", n))
					},
				})
			},
		},
		{
			Label:  "Max Cost (USD) per Turn",
			Detail: "0 = unlimited (pause turn when estimated cost exceeds limit)",
			Badge:  costLbl,
			Action: func() {
				a.openModal(&Modal{
					Title:       "Max Cost USD per Turn",
					Placeholder: "0 for unlimited (e.g. 0.50, 2.00)",
					Input:       fmt.Sprintf("%.2f", na.MaxCostUSDPerTurn),
					OnSubmit: func(val string) {
						v, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
						if err != nil || v < 0 || v > 1000 {
							a.Toast("Enter a number between 0 and 1000")
							return
						}
						_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.MaxCostUSDPerTurn = v; return nil })
						a.Toast(fmt.Sprintf("Max cost per turn: $%.2f", v))
					},
				})
			},
		},
		{
			Label:  "Permission Prompt Timeout (sec)",
			Detail: "0 = default 600s; 30..3600s auto-cancels unanswered prompts",
			Badge:  timeoutLbl,
			Action: func() {
				a.openModal(&Modal{
					Title:       "Permission Timeout (seconds)",
					Placeholder: "0 = default 600s (or 30..3600)",
					Input:       strconv.Itoa(na.PermissionTimeoutSec),
					OnSubmit: func(val string) {
						n, err := strconv.Atoi(strings.TrimSpace(val))
						if err != nil || n < 0 || n > 3600 {
							a.Toast("Enter seconds between 0 and 3600")
							return
						}
						_ = a.persistNativeConfig(func(c *config.NativeAgentConfig) error { c.PermissionTimeoutSec = n; return nil })
						a.Toast(fmt.Sprintf("Permission timeout: %ds", n))
					},
				})
			},
		},
	}
	a.openModal(&Modal{
		Title:       "Native Agent Safety & Budgets",
		Placeholder: "Filter…",
		Hint:        "Changes apply live & save to config.json · Esc close",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}

func (a *App) openSessionsModal() {
	ag := a.activeAgent()
	if ag == nil {
		return
	}
	sessions, err := ag.ListSessions(30)
	if err != nil {
		a.Toast("List sessions failed: " + err.Error())
		return
	}
	if len(sessions) == 0 {
		a.Toast("No saved Native Agent sessions in this workspace")
		return
	}
	items := make([]ModalItem, 0, len(sessions))
	for _, s := range sessions {
		sid := s.SessionID
		title := s.Title
		if title == "" {
			title = s.PreviewSnippet
		}
		if title == "" {
			title = sid
		}
		detail := fmt.Sprintf("%s · %d msg(s) · %s", s.UpdatedAt.Local().Format("01-02 15:04"), s.MessageCount, s.Model)
		items = append(items, ModalItem{
			Label:  fitLabel(title, 48),
			Detail: detail,
			Badge:  s.Mode,
			Action: func() {
				if err := ag.ResumeSession(sid); err != nil {
					a.Toast(err.Error())
					return
				}
				a.Toast("Resumed session " + sid)
			},
		})
	}
	a.openModal(&Modal{
		Title:       "Resume Native Agent Session",
		Placeholder: "Filter sessions…",
		Hint:        "Enter resumes conversation history · Esc cancel",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}

func catalogModelsForProvider(pid, kind string) []string {
	var out []string
	for _, m := range llm.BuiltinCatalog() {
		id := m.ID
		match := false
		switch {
		case kind == "anthropic" || pid == "anthropic":
			match = strings.HasPrefix(id, "claude-opus-4-6") || strings.HasPrefix(id, "claude-sonnet-4-6") || strings.HasPrefix(id, "claude-sonnet-4-5") || strings.HasPrefix(id, "claude-haiku-4-5")
		case kind == "gemini" || pid == "gemini":
			match = id == "gemini-3" || id == "gemini-2.5-pro" || id == "gemini-2.5-flash"
		case pid == "deepseek":
			match = id == "deepseek-reasoner" || id == "deepseek-chat"
		case kind == "openai-responses" || pid == "openai":
			match = id == "gpt-5.4" || id == "gpt-5" || id == "gpt-5-mini" || id == "gpt-4.1" || id == "o3" || id == "o4-mini"
		}
		if match {
			out = append(out, id)
		}
	}
	return out
}
