# `dodo mux` Complete Command & Schema Reference

Global flags (accepted before or after subcommand):
- `--daemon <id>` — target daemon ID or unique prefix
- `--socket <path>` — explicit Unix socket path
- `--dir <path>` — target daemon matching project directory
- `--config <path>` — custom Dodo config path
- `--json` — machine-readable JSON output

## Session & Inspection

| Command | Flags & Notes |
|---|---|
| `dodo mux start [dir]` | `--no-session`. Idempotent headless daemon startup. JSON: `{daemonId, root, socketPath, reused}`. |
| `dodo mux stop [dir]` | `-f/--force`, `--idle` (refuse if attached/busy). Stops target daemon. |
| `dodo mux ls` | `-w/--workspace <ws>`, `--kind <k>`, `--daemons`. JSON: `{daemonId, root, activeWorkspaceId, activePaneId, workspaces[], totalPanes, totalTerminals, totalAgents}`. |
| `dodo mux list-panes` (`lsp`) | Same filters as `ls`; flat pane table (`*` focused, `Z` zoomed, `H` hidden keep-alive). |
| `dodo mux list-workspaces` (`lsw`) | Lists workspaces with branch, pane count, root. |
| `dodo mux list-tabs` (`lst`) | `-w <ws>`. Lists tabs (`@id`, index, title, paneCount, hiddenCount, activePaneId). |
| `dodo mux shell-init <zsh\|bash\|fish>` | Emits idempotent OSC 133 + OSC 7 shell integration script. |

## Screen Perception, Input & Streaming

| Command | Key Flags |
|---|---|
| `dodo mux capture` (`cap`) | `-t <target>`, `-S/--scrollback <N>`, `-n/--last <N>`, `-e/--ansi`, `--raw`, `-J/--join-wrapped`, `--last-cmd`, `--full` (unified diff for diff pane), `--since-hash <hash>`, `--since-seq <n>`, `--json`. |
| `dodo mux send` (`send-keys`) | `-t <target>`, `-l/--literal`, `--paste`, `--enter`/`-E`, `--delay <dur>`, `--stdin`, `--wait-match <re>`, `--wait-idle`, `--wait-permission`, `--stable <dur>`, `--wait-exit`, `--timeout <dur>`, `--capture`, `-J`, `--last-cmd`, `-S <N>`, `-n <N>`. |
| `dodo mux wait` | `-t <target>`, `-m/--match <re>`, `--idle`, `--permission`, `--stable <dur>`, `--exit`, `--interval <dur>`, `--timeout <dur>`, `--capture`, `-J`, `--last-cmd`, `-S <N>`, `-n <N>`. Exit code `124` on timeout (still emits JSON with `reason: "timeout"` when `--json` is set). |
| `dodo mux exec` (`run`) | `-t <target>`, `--timeout <dur>`, `--in-pane`/`--pty`, `--create`, `<cmd...>`. Returns command's exact exit code. |
| `dodo mux events` | `-t <target>`, `--types <csv>`, `--timeout <dur>`, `--json` (NDJSON stream). Event types: `pane.output`, `pane.exited`, `pane.cmd_done`, `pane.bell`, `pane.created`, `pane.closed`, `pane.focused`, `agent.turn_start`, `agent.turn_end`, `agent.permission`, `agent.permission_resolved`, `agent.error`, `workspace.created`, `workspace.closed`. |
| `dodo mux follow` (`watch`, `tail`) | `-t <target>`, `-e/--ansi`, `-S <N>`, `--no-snapshot`, `--timeout <dur>`, `--json`. Streams incremental output deltas until pane exits or timeout. |

## AI Agent & Workbench Control

| Command | Key Flags & Ops |
|---|---|
| `dodo mux permissions` (`perms`) | `-t <target>`, `--json`. Lists `{id, workspaceId, paneId, agentName, toolName, title, detail, risk, canAlways, options[]}`. |
| `dodo mux approve` (`perm`) | `-t <target>`, `--id <perm-id>` (or positional), exactly one of `--allow`, `--always`, `--deny`/`--reject`, `--cancel`. |
| `dodo mux agent <op> [value]` | `-t <target>` (defaults to `agent`). Ops: `cancel`, `mode <auto\|plan\|ask\|review\|bypass>`, `model <provider/model>` (`--provider`), `switch <agent-id>`, `queue [--follow] <prompt>`, `clear`, `compact [focus]`, `rewind [checkpoint-id]`. |
| `dodo mux open <path[:line]>` | `-t <target>`. Opens file in workspace Files read-only preview pane. |

## Layout, Tabs, Hide-Keepalive & Workspaces

| Command | Key Flags |
|---|---|
| `dodo mux split` (`sp`) | `-t <target>`, `-h` (left/right) / `-v` (top/bottom), `-k/--kind terminal\|agent\|files\|diff`, `-c/--cwd <dir>`, `--title <name>`, `--ratio <0.15..0.85>`, `-b/--before`, `-d/--detach`, `[cmd...]`. Prints `%<paneId>`. |
| `dodo mux new-workspace` | `-n/--title <name>`, `-w/--worktree <slug>`, `--agent <id>`, `--kind <k>`. |
| `dodo mux new-tab` | `-w <ws>`, `-k/--kind <k>`, `--title <name>`, `-d/--detach`. Prints `@<tabId> (%<paneId>)`. |
| `dodo mux switch-tab` | `-w <ws>`, `<@id\|index\|title\|next\|prev>`. |
| `dodo mux rename-tab` | `-w <ws>`, `--tab <spec>`, `<title>`. |
| `dodo mux kill-tab` | `-w <ws>`, `--tab <spec>`, `-f/--force`. |
| `dodo mux hide` / `show` | `[target]` / `-t <target>`. Keep-alive hide / restore. |
| `dodo mux toggle <kind>` | `-w <ws>`, `terminal\|diff\|files\|agent`. |
| `dodo mux focus` (`select-pane`) | `[target]` / `-t <target>`. Restores hidden panes and reveals target tab/workspace. |
| `dodo mux zoom` | `-t <target>`, `--on` / `--off` (default: toggle). |
| `dodo mux resize` | `-t <target>`, `-L\|-R\|-U\|-D`, `--step 0.05`, `-Z` (zoom toggle). |
| `dodo mux layout` | `-w <ws>`, `--tab <spec>`, `main-left\|columns\|rows\|grid` (tmux aliases `main-vertical`, `even-horizontal`, `even-vertical`, `tiled` accepted). |
| `dodo mux swap-pane` | `[-s src] <dst>` or `<src> <dst>`. |
| `dodo mux rename-workspace` | `-w <ws>`, `<title>`. |
| `dodo mux rename-pane` | `-t <target>`, `<title>` (terminal panes). |
| `dodo mux respawn-pane` | `-t <target>`, `-f/--force` (terminal panes). |
| `dodo mux kill-pane` (`killp`) | `[target]` / `-t <target>`, `-f/--force` (required if busy). |
| `dodo mux kill-workspace` (`killw`) | `[target]` / `-t <target>`, `-f/--force`, `--remove-worktree`. |

## Declarative Layouts & Batch RPC

### `dodo mux dump-layout [-w ws]` / `dodo mux apply [-w ws] [--new-workspace] [-f/--force] <file.json|->`
```json
{
  "version": 1,
  "workspace": "api-dev",
  "tabs": [
    {
      "title": "main",
      "active": true,
      "layout": {
        "axis": "horizontal",
        "ratio": 0.55,
        "left": { "kind": "agent", "focused": true },
        "right": {
          "axis": "vertical",
          "ratio": 0.5,
          "left": { "kind": "terminal", "title": "server", "dir": ".", "cmd": "go run ./cmd/server" },
          "right": { "kind": "terminal", "title": "tests", "dir": "." }
        }
      }
    }
  ]
}
```

### `dodo mux batch [--stop-on-error] [--timeout 60s] [file|-]`
Accepts JSONL or a JSON array of `{action, payload}` objects executed sequentially over one daemon connection:
```jsonl
{"action":"mux.split","payload":{"axis":"vertical","kind":"terminal","title":"tests"}}
{"action":"mux.send","payload":{"target":"tests","args":["go test ./...","Enter"],"waitIdle":true,"capture":true}}
```
Action names: `mux.list`, `mux.capture`, `mux.send`, `mux.wait`, `mux.exec`, `mux.split`, `mux.new_workspace`, `mux.focus`, `mux.zoom`, `mux.resize`, `mux.layout`, `mux.kill_pane`, `mux.kill_workspace`, `mux.hide`, `mux.show`, `mux.toggle`, `mux.new_tab`, `mux.list_tabs`, `mux.switch_tab`, `mux.rename_tab`, `mux.kill_tab`, `mux.rename_workspace`, `mux.rename_pane`, `mux.respawn_pane`, `mux.swap_pane`, `mux.permissions`, `mux.approve`, `mux.agent`, `mux.open`, `mux.dump_layout`, `mux.apply_layout`.

## Key JSON Response Fields (`capture --json`)
- Common: `workspaceId`, `tabId`, `paneId`, `kind`, `focused`, `width`, `height`, `cwd`, `title`, `idle`, `feedSeq`, `hash`, `changed`, `text`, `lines[]`
- Terminal: `cursor{x,y,visible}`, `altScreen`, `bracketedPaste`, `foreground`, `detectedAgent{id,name}`, `exited`, `exitCode`, `scrollbackLen`, `shellState` (`prompt|input|running`), `cmdSeq`, `lastExitCode`
- Agent: `agentId`, `agentState`, `agentTurnActive`, `pendingPermissions`, `agent{agentId, agentName, providerId, model, mode, state, turnActive, lastAssistantText, toolCalls[], permissions[], inputTokens, outputTokens, costUsd, verification, lastError, queued[]}`
