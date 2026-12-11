package ui

import (
	"strings"

	"sunade/internal/config"
)

func parseADEMuxLayout(s string) adeMuxLayout {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case config.ADEMuxLayoutSplitH:
		return adeMuxSplitH
	case config.ADEMuxLayoutSplitV:
		return adeMuxSplitV
	case config.ADEMuxLayoutGrid:
		return adeMuxGrid
	default:
		return adeMuxFocused
	}
}

func formatADEMuxLayout(layout adeMuxLayout) string {
	switch layout {
	case adeMuxSplitH:
		return config.ADEMuxLayoutSplitH
	case adeMuxSplitV:
		return config.ADEMuxLayoutSplitV
	case adeMuxGrid:
		return config.ADEMuxLayoutGrid
	default:
		return config.ADEMuxLayoutFocused
	}
}

func parseADEStageTab(s string) adeStageTab {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case config.ADEStageReview:
		return adeStageReview
	case config.ADEStageCode:
		return adeStageCode
	case config.ADEStageTerminal:
		return adeStageTerminal
	default:
		return adeStageOverview
	}
}

// applyADEConfigDefaults initializes and updates ADE mode and multiplexer
// defaults from a.cfg.ADE without clobbering active or session-restored user
// layout state.
func (a *App) applyADEConfigDefaults() {
	adeWasNil := a.ade == nil
	ade := a.ensureADE()
	ade.autoSwitchReview = a.cfg.ADE.EffectiveAutoSwitchReview()
	if adeWasNil {
		ade.stageTab = parseADEStageTab(a.cfg.ADE.EffectiveDefaultStage())
		ade.agentRatio = clampADEAgentRatio(a.cfg.ADE.EffectiveAgentRatio())
	}

	muxWasNil := a.adeMux == nil
	m := a.ensureADEMux()
	m.maxLanes = a.cfg.ADE.EffectiveMaxActiveLanes()
	if muxWasNil {
		m.layout = parseADEMuxLayout(a.cfg.ADE.EffectiveDefaultMuxLayout())
	}
}

// ApplyStartupWorkspaceMode applies ADE config defaults and initializes
// SunADE's ADE-first workbench layout. In read-only (untrusted) workspaces,
// SunADE remains in ADE layout with agent execution locked until the folder is
// trusted and opens the right stage for safe inspection.
func (a *App) ApplyStartupWorkspaceMode(_ string) {
	restoreStageOpen := a.ade != nil && !a.ade.hasIDESnapshot && !a.ade.stageOpen
	a.applyADEConfigDefaults()
	a.enterADEMode()
	if restoreStageOpen && a.ade != nil && !a.readOnly {
		a.ade.stageOpen = false
	}
}
