---
name: dodo-mux
description: Control and orchestrate Dodo terminal & AI-agent workspaces via `dodo mux` (alias `dodo mx`). Use when an external or inner agent harness needs to run commands in persistent PTYs, split panes/tabs, manage Git worktree workspaces, drive interactive TUIs or peer CLI agents (Claude Code, Codex, Gemini CLI), capture terminal screens or structured agent state, stream live events, approve agent permissions, or apply declarative workspace layouts.
tags: [terminal, multiplexer, tmux, worktree, agent-orchestration, dodo]
user-invocable: true
---

# Dodo Mux (`dodo mux` / `dodo mx`)

Use `dodo mux` to control a running Dodo workbench daemon from any agent harness or script. Always pass `--json` when parsing results programmatically.

## 1. Connect to a Daemon

- **Inside a Dodo terminal or agent pane**: `$DODO_DAEMON_SOCK`, `$DODO_DAEMON_ID`, `$DODO_WORKSPACE_ID`, and `$DODO_PANE_ID` are auto-injected — `dodo mux` connects with zero flags.
- **From an external harness** (Claude Code, Codex, Gemini CLI, Antigravity, scripts):
  1. Ensure a headless daemon is running (idempotent — reuses existing daemon for that directory):
     ```sh
     dodo mux start /path/to/repo --json
     ```
  2. Target it with `--dir /path/to/repo`, `--daemon <id-prefix>`, or `--socket <path>` (if only one daemon is running or `cwd` matches its root, auto-discovery works without flags).
  3. Inspect live workspaces, tabs, panes, foreground processes, and detected CLI agents:
     ```sh
     dodo mux ls --json
     ```

> **Never run `dodo mux attach`** from a non-interactive harness — it requires a real interactive TTY.

## 2. Choose the Right Pattern

| Need | Recommended Command |
|---|---|
| Fast one-off command (clean output + exit code) | `dodo mux exec --dir <repo> --json "<cmd>"` |
| Stateful shell command (keeps `cd`, `export`, venv) | `dodo mux exec --in-pane --create -t <pane> --json "<cmd>"` |
| Background dev server / watcher / interactive TUI | `dodo mux split -v -k terminal --title srv -d` → `send -t srv "<cmd>" Enter --wait-match "<ready-re>" --timeout 30s --capture` |
| Drive a peer CLI agent inside a terminal pane | `dodo mux send -t agent:claude --paste --enter --delay 80ms "<prompt>" --stable 2s --timeout 2m --capture` |
| Drive a Dodo Agent pane (Native / ACP) | `dodo mux send -t agent "<prompt>" --wait-idle --wait-permission --timeout 5m --capture --json` |
| Unblock an Agent waiting on permission | `dodo mux permissions --json` → `dodo mux approve --id <perm-id> --allow` (or `--deny`) |
| Parallel isolated branch work | `dodo mux new-workspace --worktree <slug> --kind terminal --json` |
| Watch without polling | `dodo mux wait` (event-driven, exit `124` on timeout), `dodo mux events --json`, or `dodo mux follow -t <pane>` |
| Bulk multi-step setup in 1 socket round-trip | `dodo mux batch --stop-on-error < ops.jsonl` or `dodo mux apply layout.json` |

## 3. Target Addressing (`-t`)

| Format | Meaning |
|---|---|
| `""` / `active` / `.` | Active pane (or `$DODO_PANE_ID` when inside Dodo) |
| `%3` | Global pane ID (preferred in scripts — unambiguous) |
| `last` / `next` / `prev` | Previously focused pane, or next/prev visible pane |
| `left` / `right` / `up` / `down` | Directional neighbor in current tab |
| `term` / `agent` / `diff` / `files` | First matching kind (searches active tab visible → hidden keep-alive → other tabs → other workspaces) |
| `ws:pane` / `ws:tab.pane` | Scoped by workspace (ID, title, or branch) and optional tab (index, `@id`, or title), e.g. `fix-auth:term`, `1:2.%5` |
| `title:X` / `cwd:X` / `agent:X` / `kind:X` | Predicate selectors (`agent:claude` matches both Agent panes and terminal-hosted CLI agents) |
| `state:busy\|idle\|perm\|hidden\|exited` | State predicate selector |

## 4. Standard Workflows

### A. Spawn a Terminal, Run Tests, Capture Clean Output
```sh
PANE=$(dodo mux split -v -k terminal -c ./api --title tests -d)
dodo mux send -t "$PANE" "go test ./..." Enter --wait-idle --timeout 2m --capture -J
```
- Use `-J` (`--join-wrapped`) so long URLs, stack traces, or JSON lines do not wrap across rows.
- If the shell loaded `eval "$(dodo mux shell-init zsh)"` (or `bash`/`fish`), add `--last-cmd` to capture **only** the last command's output cleanly, and inspect `lastExitCode` in `--json`.
- For repeated checks, pass `--since-seq <feedSeq>` or `--since-hash <hash>` so unchanged screens return empty text (`changed: false`).

### B. Supervise a Dodo Agent Pane (with Permission Loop)
```sh
dodo mux send -t agent "Fix the failing unit test in auth.go" \
  --wait-idle --wait-permission --timeout 5m --capture --json
```
Check `.wait.reason` in the JSON response:
- `"idle"` → turn finished; read `.capture.agent.lastAssistantText`, `.capture.agent.toolCalls`, `.capture.agent.verification`.
- `"permission"` → agent blocked on approval; inspect `dodo mux permissions --json`, evaluate safety, run `dodo mux approve --id <id> --allow` (or `--deny`), then resume waiting with `dodo mux wait -t agent --idle --permission --capture --json`.
- Exit code `124` → timed out; inspect `.capture` or interrupt with `dodo mux agent -t agent cancel`.

### C. Parallel Git Worktree Execution
```sh
WS_JSON=$(dodo mux new-workspace --worktree fix-auth --kind terminal --json)
dodo mux exec -t fix-auth:term --in-pane --json "git status -s && go test ./..."
# Clean up when finished (use --remove-worktree to also delete clean worktree dir):
dodo mux kill-workspace fix-auth --remove-worktree
```

### D. Event-Driven Observation (Avoid Sleep/Poll Loops)
```sh
# Wait for server readiness or process exit:
dodo mux wait -t srv --match "listening on :8080" --exit --timeout 30s --capture

# Stream workbench events as NDJSON:
dodo mux events --types pane.exited,pane.cmd_done,agent.permission --timeout 60s --json

# Tail live output deltas from a pane:
dodo mux follow -t srv --no-snapshot --timeout 30s
```

### E. Keep-Alive Hide/Restore & Declarative Layouts
- Hide a pane without killing its process: `dodo mux hide -t srv`; restore later with `dodo mux show -t srv` (or `dodo mux toggle terminal`).
- Snapshot and recreate multi-tab/split environments:
  ```sh
  dodo mux dump-layout > .dodo-layout.json
  dodo mux apply --new-workspace .dodo-layout.json
  ```

## 5. Rules & Guardrails for Harnesses

1. **Always pin `%<paneId>`** returned by `split` / `ls --json` for subsequent `send` / `wait` / `capture` / `kill-pane` calls so focus changes never hijack your target.
2. **Use `--paste --enter`** (not bare positional text) when sending multi-line text, code blocks, or prompts to interactive TUIs so embedded newlines do not prematurely submit.
3. **Respect busy protection**: `kill-pane`, `kill-workspace`, `kill-tab`, `respawn-pane`, and `apply` refuse to destroy busy agents or running foreground commands (`code: "busy"`). Inspect with `capture` first; only pass `-f`/`--force` when intentionally terminating active work.
4. **Always bound waits with `--timeout`** and handle exit code `124` explicitly.
5. **Prefer `exec` over `send`** for non-interactive commands unless you need persistent shell state (`exec --in-pane`) or an interactive PTY (`send` + `wait`).

For the full list of subcommands, flags, batch JSONL format, and JSON response fields, read [references/commands.md](references/commands.md).
