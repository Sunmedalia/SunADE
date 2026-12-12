package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/skills"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

func (s *Session) emitToolStart(turnID, msgID, id, name string) {
	tKind := "other"
	mcpSrv := ""
	if t, ok := s.registry.Get(name); ok {
		tKind = t.Kind()
		if ma, ok := t.(tools.MCPToolAdapter); ok {
			mcpSrv = ma.Desc.ServerID
		}
	}
	start := Event{
		Kind:       EventToolStart,
		TurnID:     turnID,
		MessageID:  msgID,
		ToolCallID: id,
		ToolName:   name,
		ToolKind:   tKind,
		MCPServer:  mcpSrv,
		Title:      name,
		Status:     "pending",
	}
	s.emit(start)
}

func (s *Session) executeToolBatch(ctx context.Context, turnID, mode string, cfgSnap config.NativeAgentConfig, calls []llm.ContentPart, argErrs []string, doom *DoomLoopDetector, checks *verification) (parts []llm.ContentPart, doomHalt bool, doomNotice string, edited bool) {
	outputs := make([]tools.ToolOutput, len(calls))
	durations := make([]time.Duration, len(calls))
	skipped := make([]bool, len(calls))
	bypass := strings.EqualFold(strings.TrimSpace(mode), "bypass")

	runOne := func(i int, call llm.ContentPart) {
		started := time.Now()
		defer func() {
			durations[i] = time.Since(started)
		}()
		// Pi-style steering: once the user queues a correction, tool calls that
		// have not started yet are skipped. Each still gets a tool_result so the
		// tool_use/tool_result pairing required by providers stays intact.
		if s.hasSteering() {
			skipped[i] = true
			outputs[i] = tools.ToolOutput{
				IsError: true,
				Title:   call.ToolName + " (skipped)",
				Text:    "Skipped due to queued user steering message.",
			}
			return
		}
		if i < len(argErrs) && argErrs[i] != "" {
			outputs[i] = invalidArgsOutput(call.ToolName, argErrs[i])
			return
		}
		t, ok := s.registry.Get(call.ToolName)
		if !ok {
			outputs[i] = tools.ToolOutput{
				IsError: true,
				Title:   call.ToolName,
				Text:    fmt.Sprintf("unknown tool %q", call.ToolName),
			}
			return
		}
		if !tools.AllowedInMode(t, mode, true) {
			outputs[i] = tools.ToolOutput{Metadata: map[string]any{"permissionDenied": true},
				IsError: true,
				Title:   call.ToolName,
				Text:    fmt.Sprintf("tool %q is disabled in %s mode (read-only). Switch to auto mode via /auto (or Shift+Tab) to modify files.", call.ToolName, mode),
			}
			return
		}

		mcpSrv := ""
		if ma, ok := t.(tools.MCPToolAdapter); ok {
			mcpSrv = ma.Desc.ServerID
		}

		sensPolicy := cfgSnap.EffectiveSensitiveFilePolicy()
		reqPerm := cfgSnap.EffectiveRequireCommandPermission()
		if bypass {
			sensPolicy = "allow"
			reqPerm = false
		}

		ec := &tools.ExecContext{
			Host:                     s.host,
			Mode:                     mode,
			AgentName:                s.agentName,
			ScratchDir:               s.scratchDir,
			Reads:                    s.reads,
			SensitiveFilePolicy:      sensPolicy,
			RequireCommandPermission: reqPerm,
			BypassPermissions:        bypass,
			SandboxCommands:          cfgSnap.SandboxCommands,
			AllowSubagent:            true,
			OnStreamTail: func(tail string) {
				s.emit(Event{
					Kind:       EventToolUpdate,
					TurnID:     turnID,
					ToolCallID: call.ToolCallID,
					ToolName:   call.ToolName,
					ToolKind:   t.Kind(),
					MCPServer:  mcpSrv,
					RawInput:   call.Input,
					Status:     "in_progress",
					TermTail:   tail,
				})
			},
			OnPlanUpdate: func(entries []acp.PlanEntry) {
				checks.plan = append([]acp.PlanEntry{}, entries...)
				s.emit(Event{Kind: EventPlanUpdate, TurnID: turnID, Plan: entries})
			},
			RecordWritten: s.cps().RecordWritten,
			SpawnSubagent: func(c context.Context, req tools.SubagentRequest) (string, error) {
				var result SubagentResult
				_, err := s.runSubagentTurn(c, turnID, mode, cfgSnap, req, &result)
				if err != nil && result.Status == "" {
					return "", err
				}
				data, _ := json.Marshal(result)
				return string(data), err
			},
			LoadSkill: func(c context.Context, name string) (string, error) {
				loaded, err := s.LoadSkillBodyForModel(c, name)
				if err != nil {
					return "", err
				}
				return skills.FormatLoadedSkill(loaded), nil
			},
			ReadMCPResource: func(c context.Context, serverID, uri string) (string, string, error) {
				return s.ReadMCPResource(c, serverID, uri)
			},
			InboxHandler: s.inboxHandler,
		}

		outputs[i] = s.runToolGated(ctx, t, call, ec, func() {
			s.emit(Event{
				Kind:       EventToolUpdate,
				TurnID:     turnID,
				ToolCallID: call.ToolCallID,
				ToolName:   call.ToolName,
				ToolKind:   t.Kind(),
				MCPServer:  mcpSrv,
				RawInput:   call.Input,
				Title:      call.ToolName,
				Status:     "in_progress",
			})
		})
	}

	// Execute contiguous read-only / low-risk command runs concurrently (up to 8
	// goroutines) while keeping mutating tool calls strictly serial for
	// deterministic checkpoints & diffs.
	runParallelSafeBatches(ctx, len(calls), func(idx int) bool {
		errMsg := ""
		if idx < len(argErrs) {
			errMsg = argErrs[idx]
		}
		if calls[idx].ToolName == "spawn_subagent" && cfgSnap.MaxCostUSDPerTurn > 0 {
			return false
		}
		return isParallelSafeToolCall(s.registry, calls[idx], errMsg)
	}, func(idx int) {
		if ctx.Err() != nil {
			outputs[idx] = tools.ToolOutput{IsError: true, Text: "cancelled"}
			return
		}
		runOne(idx, calls[idx])
	})

	parts = make([]llm.ContentPart, 0, len(calls))
	for i, call := range calls {
		out := outputs[i]
		status := "completed"
		if out.IsError {
			status = "failed"
		}
		title := out.Title
		if title == "" {
			title = call.ToolName
		}
		tKind := "other"
		mcpSrv := ""
		if t, ok := s.registry.Get(call.ToolName); ok {
			tKind = t.Kind()
			if ma, ok := t.(tools.MCPToolAdapter); ok {
				mcpSrv = ma.Desc.ServerID
			}
		}
		if mcpSrv == "" && out.Metadata != nil {
			if srv, ok := out.Metadata["mcpServer"].(string); ok {
				mcpSrv = srv
			}
		}
		if len(out.Diffs) > 0 && !out.IsError {
			edited = true
			checks.changed(out.Diffs)
		} else if checks.edited && !skipped[i] && call.ToolName == "Bash" {
			checks.observe(out)
		}

		if !skipped[i] {
			t, ok := s.registry.Get(call.ToolName)
			readOnly := ok && t.ReadOnly()
			nudge, halt := doom.ObserveCall(call.ToolName, call.Input, readOnly, len(out.Diffs) > 0, out.IsError, out.Text)
			if halt {
				doomHalt = true
				doomNotice = nudge
			}
			if nudge != "" {
				out.Text += "\n\n" + nudge
			}
		}

		var errorKind string
		if out.IsError {
			switch {
			case skipped[i] || ctx.Err() != nil:
				errorKind = "interrupted"
			case i < len(argErrs) && argErrs[i] != "":
				errorKind = "arguments"
			case out.Metadata["rejectedCommand"] != nil || out.Metadata["permissionDenied"] == true || strings.Contains(out.Title, "denied"):
				errorKind = "permission"
			default:
				errorKind = "execution"
			}
		}
		s.emit(Event{
			Kind:       EventToolDone,
			ErrorKind:  errorKind,
			TurnID:     turnID,
			ToolCallID: call.ToolCallID,
			ToolName:   call.ToolName,
			ToolKind:   tKind,
			MCPServer:  mcpSrv,
			RawInput:   call.Input,
			DurationMs: durations[i].Milliseconds(),
			SpillPath:  out.SpillPath,
			Title:      title,
			Status:     status,
			Locations:  out.Locations,
			Diffs:      out.Diffs,
			TermTail:   out.TermTail,
			Text:       out.Text,
			IsError:    out.IsError,
		})

		parts = append(parts, llm.ContentPart{
			Type:       "tool_result",
			ToolCallID: call.ToolCallID,
			ToolName:   call.ToolName,
			Text:       out.Text,
			IsError:    out.IsError,
		})
	}
	return parts, doomHalt, doomNotice, edited
}

// isParallelSafeToolCall reports whether call can safely execute concurrently
// with adjacent read-only calls in the same LLM turn. In addition to tools
// declaring ReadOnly()==true, low-risk read-only Bash invocations (which
// never mutate files or trigger interactive permission prompts) are eligible.
func isParallelSafeToolCall(reg *tools.Registry, call llm.ContentPart, argErr string) bool {
	if argErr != "" {
		return true
	}
	t, ok := reg.Get(call.ToolName)
	if !ok {
		return false
	}
	switch call.ToolName {
	case "update_plan":
		return false
	case "Inbox":
		var req tools.InboxRequest
		return json.Unmarshal(call.Input, &req) == nil && (req.Action == "" || req.Action == "list")
	case "spawn_subagent":
		var req tools.SubagentRequest
		return json.Unmarshal(call.Input, &req) == nil && (req.Role == "" || req.Role == "explore" || req.Role == "review")
	}
	if t.ReadOnly() {
		return true
	}
	if call.ToolName == "Bash" {
		var in struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(call.Input, &in) == nil && strings.TrimSpace(in.Command) != "" {
			risk, _ := tools.ClassifyCommandRisk(in.Command)
			return risk == tools.RiskLow
		}
	}
	return false
}

// runParallelSafeBatches runs contiguous spans where isParallel(i) is true
// concurrently (bounded to 8 workers) while executing all other items serially.
func runParallelSafeBatches(ctx context.Context, n int, isParallel func(int) bool, runOne func(int)) {
	for i := 0; i < n; {
		if ctx.Err() != nil {
			runOne(i)
			i++
			continue
		}
		if !isParallel(i) {
			runOne(i)
			i++
			continue
		}
		j := i + 1
		for j < n && isParallel(j) {
			j++
		}
		if j-i == 1 {
			runOne(i)
		} else {
			sem := make(chan struct{}, 8)
			var wg sync.WaitGroup
			for k := i; k < j; k++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()
					runOne(idx)
				}(k)
			}
			wg.Wait()
		}
		i = j
	}
}

func invalidArgsOutput(toolName, reason string) tools.ToolOutput {
	return tools.ToolOutput{
		IsError: true,
		Title:   toolName + " (invalid arguments)",
		Text: fmt.Sprintf("Tool %q was NOT executed: %s. Resend the call with arguments as a single valid JSON object matching the tool's input schema.",
			toolName, reason),
	}
}

func (s *Session) recordBeforeWrite(absPath string, prev agent.DiskText) error {
	return s.cps().RecordBeforeWrite(absPath, prev)
}

// runToolGated executes one tool call through the shared deterministic gate
// used by both the main loop and subagents: PreToolUse hooks (deny / ask with
// host permission), execution, then PostEdit / PostToolUse hook feedback.
func (s *Session) runToolGated(ctx context.Context, t tools.Tool, call llm.ContentPart, ec *tools.ExecContext, onStart func()) tools.ToolOutput {
	var rawMap map[string]any
	_ = json.Unmarshal(call.Input, &rawMap)
	hooks := s.currentHooks()
	dec := hooks.RunEvent(ctx, "PreToolUse", call.ToolName, rawMap)
	switch dec.Decision {
	case "allow":
	case "ask":
		if !ec.BypassPermissions && !s.confirmHookAsk(ctx, t, call, dec) {
			reason := dec.Reason
			if reason == "" {
				reason = "approval requested by hook was not granted"
			}
			return tools.ToolOutput{
				IsError: true,
				Title:   call.ToolName + " (not approved)",
				Text:    "Blocked by PreToolUse hook (approval denied): " + reason,
			}
		}
	default: // "deny" and anything unexpected fail closed
		return tools.ToolOutput{
			IsError: true,
			Title:   call.ToolName + " (blocked by hook)",
			Text:    "Blocked by PreToolUse hook: " + dec.Reason,
		}
	}

	if onStart != nil {
		onStart()
	}
	out := t.Execute(ctx, ec, call.Input)

	// PostEdit & PostToolUse hooks append deterministic feedback back into observation.
	if !out.IsError && len(out.Diffs) > 0 {
		if pd := hooks.RunEvent(ctx, "PostEdit", call.ToolName, map[string]any{"path": out.Diffs[0].Path}); pd.Feedback != "" {
			out.Text += "\n\n[PostEdit Hook]\n" + pd.Feedback
		}
	}
	if pd := hooks.RunEvent(ctx, "PostToolUse", call.ToolName, map[string]any{"isError": out.IsError, "title": out.Title}); pd.Feedback != "" {
		out.Text += "\n\n[PostToolUse Hook]\n" + pd.Feedback
	}
	return out
}

// confirmHookAsk asks the host/user to approve a tool call that a PreToolUse
// hook flagged with decision "ask". Only an explicit allow_once selection passes.
func (s *Session) confirmHookAsk(ctx context.Context, t tools.Tool, call llm.ContentPart, dec HookDecision) bool {
	rawIn, _ := json.Marshal(map[string]any{
		"hook":   "PreToolUse",
		"tool":   call.ToolName,
		"reason": dec.Reason,
		"input":  json.RawMessage(nonEmptyJSON(call.Input)),
	})
	title := fmt.Sprintf("Hook requests approval for %s", call.ToolName)
	if dec.Reason != "" {
		title += ": " + dec.Reason
	}
	res, err := s.host.RequestPermission(ctx, acp.RequestPermissionParams{
		ToolCall: acp.ToolCallSummary{
			ToolCallID: call.ToolCallID,
			Title:      title,
			Kind:       t.Kind(),
			RawInput:   rawIn,
		},
		Options: []acp.PermissionOption{
			{OptionID: "allow_once", Name: "Allow once", Kind: acp.PermissionAllowOnce},
			{OptionID: "reject_once", Name: "Reject", Kind: acp.PermissionRejectOnce},
		},
	})
	return err == nil && res.Outcome.Outcome == acp.OutcomeSelected && res.Outcome.OptionID == "allow_once"
}

func nonEmptyJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || !json.Valid(raw) {
		return json.RawMessage("null")
	}
	return raw
}
