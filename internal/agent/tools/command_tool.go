package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"dodo/internal/acp"
	"dodo/internal/agent"
)

// CommandRisk classifies shell command blast radius for deterministic approval policy.
// The classifier lives in internal/acp so approval memory can enforce the same rules.
type CommandRisk = acp.CommandRisk

const (
	RiskLow    = acp.RiskLow
	RiskMedium = acp.RiskMedium
	RiskHigh   = acp.RiskHigh
)

// ClassifyCommandRisk inspects a shell command string conservatively.
func ClassifyCommandRisk(command string) (CommandRisk, string) {
	return acp.ClassifyCommandRisk(command)
}

// BashTool executes workspace shell commands via HostEnv (local & Remote-SSH).
type BashTool struct{}

func (BashTool) Name() string   { return "Bash" }
func (BashTool) Kind() string   { return "execute" }
func (BashTool) ReadOnly() bool { return false }
func (BashTool) Description() string {
	return "Run a shell command in the workspace root (use `cd dir && ...` for other directories). Long output is head/tail truncated with the full text saved to a file you can Read."
}
func (BashTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"},"timeout":{"type":"integer","description":"Timeout in ms (default 120000, max 600000)"}},"required":["command"]}`)
}

func (BashTool) Execute(ctx context.Context, ec *ExecContext, raw json.RawMessage) ToolOutput {
	var in struct {
		Command   string `json:"command"`
		TimeoutMs int    `json:"timeout"`
	}
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.Command) == "" {
		return ToolOutput{IsError: true, Text: "Bash requires non-empty \"command\"."}
	}
	if ec.Host.ReadOnly() {
		return ToolOutput{IsError: true, Title: "Run: " + in.Command, Text: "Bash is unavailable: the workspace is read-only (untrusted). Ask the user to trust the folder first."}
	}
	cwd := ec.Host.WorkspaceRoot()
	risk, reason := ClassifyCommandRisk(in.Command)
	// Read-only modes (ask, plan, review) strictly forbid shell execution so PathGuard
	// and SensitiveFilePolicy cannot be bypassed via shell arguments or side effects.
	if m := strings.ToLower(strings.TrimSpace(ec.Mode)); m == "ask" || m == "plan" || m == "review" {
		return ToolOutput{
			IsError: true,
			Title:   "Blocked in " + m + " mode: " + in.Command,
			Text:    fmt.Sprintf("Bash is disabled in %s mode (strictly read-only). Use ListDir, Outline, Read, Glob, Grep or spawn_subagent, or switch to Auto mode (/auto).", m),
		}
	}
	// Bypass mode skips interactive confirmation prompts (workspace read-only and
	// PathGuard boundaries above still apply). In auto mode, low- and medium-risk
	// commands (reads, builds, tests, ordinary workspace edits) run directly; only
	// high-risk commands (destructive, privilege escalation, history rewrite,
	// publishing, remote-script execution) prompt. Setting
	// nativeAgent.requireCommandPermission=true also gates medium-risk commands.
	needsPrompt := !ec.BypassPermissions && (risk == RiskHigh || (ec.RequireCommandPermission && risk != RiskLow))
	if needsPrompt {
		rawIn, _ := json.Marshal(map[string]any{
			"command": in.Command,
			"cwd":     cwd,
			"risk":    risk.String(),
			"reason":  reason,
		})
		opts := []acp.PermissionOption{
			{OptionID: "allow_once", Name: "Allow once", Kind: acp.PermissionAllowOnce},
		}
		// High-risk commands never allow persistent allow_always to avoid blind destructive execution.
		if risk != RiskHigh {
			opts = append(opts, acp.PermissionOption{
				OptionID: "allow_always",
				Name:     "Allow always (this exact command)",
				Kind:     acp.PermissionAllowAlways,
			})
		}
		opts = append(opts, acp.PermissionOption{
			OptionID: "reject_once",
			Name:     "Reject",
			Kind:     acp.PermissionRejectOnce,
		})
		title := fmt.Sprintf("Run [%s]: %s", strings.ToUpper(risk.String()), in.Command)
		perm, perr := ec.Host.RequestPermission(ctx, acp.RequestPermissionParams{
			ToolCall: acp.ToolCallSummary{
				ToolCallID: "native-cmd-" + sanitizeTag(in.Command),
				Title:      title,
				Kind:       "execute",
				RawInput:   rawIn,
			},
			Options: opts,
		})
		if perr != nil || perm.Outcome.Outcome != acp.OutcomeSelected || strings.HasPrefix(perm.Outcome.OptionID, "reject") {
			return ToolOutput{
				IsError:  true,
				Metadata: map[string]any{"rejectedCommand": in.Command},
				Title:    "Command rejected: " + in.Command,
				Text:     "Command execution was rejected by the user. Do not retry the same command without modifying your approach or asking the user.",
			}
		}
	}

	timeout := time.Duration(in.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	timeout = min(timeout, 600*time.Second)

	var tailBuf strings.Builder
	res, err := ec.Host.RunHostCommand(ctx, agent.CommandRequest{
		Command:   in.Command,
		CWD:       cwd,
		Timeout:   timeout,
		Sandbox:   ec.SandboxCommands,
		OutputCap: 512 * 1024,
	}, func(chunk []byte) {
		if ec.OnStreamTail == nil || len(chunk) == 0 {
			return
		}
		tailBuf.Write(chunk)
		s := tailBuf.String()
		if len(s) > 2048 {
			s = s[len(s)-2048:]
			tailBuf.Reset()
			tailBuf.WriteString(s)
		}
		ec.OnStreamTail(lastNLines(ansi.Strip(s), 6))
	})
	if err != nil {
		return ToolOutput{
			IsError: true,
			Title:   "Run: " + in.Command,
			Text:    fmt.Sprintf("Command failed to start: %v", err),
		}
	}

	cleanOut := ansi.Strip(res.Output)
	shaped, spill := ShapeOutput(cleanOut, ec.ScratchDir, "cmd", 16*1024)
	var sb strings.Builder
	fmt.Fprintf(&sb, "Command: %s\nExit code: %d (elapsed: %s", in.Command, res.ExitCode, res.Duration.Round(time.Millisecond))
	if res.TimedOut {
		sb.WriteString(", TIMED OUT")
	}
	sb.WriteString(")\n")
	if strings.TrimSpace(shaped) != "" {
		sb.WriteString("\nOutput:\n")
		sb.WriteString(shaped)
	} else {
		sb.WriteString("\n(no output)")
	}
	return ToolOutput{
		Metadata:  map[string]any{"executedCommand": in.Command, "cwd": cwd, "exitCode": res.ExitCode, "timedOut": res.TimedOut},
		IsError:   res.ExitCode != 0 || res.TimedOut,
		Title:     fmt.Sprintf("Run: %s (exit %d)", in.Command, res.ExitCode),
		Text:      sb.String(),
		TermTail:  lastNLines(cleanOut, 8),
		SpillPath: spill,
	}
}

func lastNLines(s string, n int) string {
	if s == "" || n <= 0 {
		return ""
	}
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
