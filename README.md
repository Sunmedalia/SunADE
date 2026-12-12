# ◆ dodo

![Go](https://img.shields.io/badge/Go-1.26.2%2B-E87A48?logo=go&logoColor=white)
![Platforms](https://img.shields.io/badge/platforms-macOS%20%7C%20Linux%20%7C%20Windows-lightgrey)

**dodo** 是一个终端原生的 AI 开发工作台：在同一个 TUI 里自由分屏运行 Coding Agent、终端、代码与 Diff 审阅。纯 Go 编写、零 CGO、单二进制，支持 macOS / Linux / Windows。

## 快速开始

需要 **Go 1.26.2+**：

```sh
git clone https://github.com/Sunmedalia/dodo.git && cd dodo
make build
./dodo .                 # 在当前目录启动工作台
```

也可以 `go install ./cmd/dodo` 安装到 Go bin 目录。建议使用支持 UTF-8、鼠标与真彩色的终端。

## 核心能力

| 能力 | 说明 |
|---|---|
| **自由分屏多路复用** | Agent / Terminal / Code / Review 四类 Pane 任意嵌套分屏（`Alt+d` / `Alt+s` 分屏，`Alt+hjkl` 切换，`Alt+z` 放大，`Alt+Shift+S` 布局预设） |
| **多 Workspace 与 Worktree 隔离** | 共享主工作区或独立 Git Worktree Tab（`Alt+T` / `Alt+Shift+W`），分支、终端目录与 Review 基线互相隔离 |
| **内置 Native Agent** | 纯 Go Agent Harness，支持 Anthropic / OpenAI / Gemini / DeepSeek / Ollama，详见下文 |
| **外部 Agent 编排** | 通过 ACP v1 接入 Claude Code、Codex、Gemini CLI 等外部 Agent |
| **多文件 Diff 审阅** | 逐块 / 逐文件接受或拒绝 Agent 改动，Unified 与 Side-by-Side 视图 |
| **类 tmux CLI** | `dodo mux` 通过后台 Daemon 控制分屏、发送按键、捕获终端输出、等待条件 |
| **开发底座** | 轻量代码编辑器（Tree-sitter 高亮）、跨平台真实 PTY / ConPTY、Git 分支与 Worktree 管理、Remote-SSH |

界面默认使用 `dodo`（暗色）与 `dodo-paper`（浅色）两套主题，另含 18+ 社区配色。

## Native Agent（`dodo-native`）

**模式**：`auto`（可读写、可执行命令）· `plan` / `ask` / `review`（严格只读）。

**工具集**（精简、与 IDE 解耦，直接读写磁盘，Remote-SSH 下同样可用）：

| 工具 | 作用 |
|---|---|
| `ListDir` | 列出一层目录（含隐藏项），用 `offset` / `limit` 分页，每页最多 200 项 |
| `Outline` | 查看语法解析器识别的符号及起止行号，再用 `Read` 定位代码 |
| `Read` | 读取文本文件，输出 `行号<Tab>内容`，用 `offset` / `limit` 分页 |
| `Edit` | 精确字符串替换（`old_string` → `new_string`，需唯一匹配或 `replace_all`） |
| `MultiEdit` | 对同一文件按顺序执行最多 32 个替换，全部匹配后一次保存 |
| `Write` | 新建文件或整体覆盖 |
| `Glob` | 按 glob 查找文件（支持 `**`，遵守忽略规则） |
| `Grep` | 正则搜索内容（ripgrep / RE2），输出文件列表、匹配行或计数 |
| `Bash` | 在工作区执行命令，按风险分级审批，长输出自动截断并落盘 |

此外还有 `update_plan`（任务计划）、`spawn_subagent`（只读子代理）、`load_skill`（按需加载 Skill）。

**写入安全**：`Edit`、`MultiEdit` 和覆盖型 `Write` 要求本会话先 `Read` 过该文件，且之后磁盘内容未变；文件被外部修改时会拒绝写入并提示重新读取。写入保留原文件的 CRLF / BOM，每轮改动自动建立检查点，可用 `/rewind` 回滚。

**Skills & MCP**：自动发现 `.dodo/skills`、`.dodo/rules`、`.dodo/mcp.json`（兼容 `.agents/skills`、`.claude/skills`、`.mcp.json`）。API 密钥保存在权限为 `0600` 的 `.agent-secrets.json`。

**无头运行**：

```sh
dodo --agent-run "explain main.go"     # 无头运行 Native Agent
dodo --acp-serve                       # 作为标准 ACP v1 stdio 服务端
```

## 常用命令

```sh
dodo .                                 # 启动工作台（macOS/Linux 默认由后台守护进程保活）
dodo --no-daemon .                     # 前台运行，不启用守护进程
dodo --remote ssh://devbox/srv/app     # Remote-SSH 远程开发
dodo --list-daemons                    # 查看运行中的守护进程
dodo --kill-daemon .                   # 停止当前目录的守护进程
dodo --doctor                          # 检查工具链、LSP、ACP Agent 与终端能力
```

### `dodo mux`（别名 `dodo mx`）

```sh
dodo mux start .                       # 无界面启动（或复用）项目守护进程
dodo mux ls --json                     # 列出所有 Workspace 与 Pane
dodo mux split -v -k terminal          # 纵向分屏打开终端
dodo mux send -t term "go test ./..." Enter --wait-idle --capture
dodo mux exec "git status -s"          # 执行命令，返回干净输出与真实退出码
dodo mux capture -t term -S 200 --json # 捕获终端屏幕与结构化元数据
dodo mux new-workspace --worktree fix-auth --kind terminal
dodo mux attach                        # 附着回交互式 TUI
```

`wait` 子命令可等待正则匹配、空闲、输出稳定或进程退出，超时返回退出码 `124`。在 dodo 内部终端中会自动注入 `DODO_DAEMON_ID`、`DODO_DAEMON_SOCK`、`DODO_WORKSPACE_ID`、`DODO_PANE_ID`。

## 配置

配置文件位于 `<UserConfigDir>/dodo/config.json`（macOS：`~/Library/Application Support/dodo/`，Linux：`~/.config/dodo/`，Windows：`%AppData%\dodo\`）。完整示例见 [`config.example.json`](config.example.json)，也可在应用内 **Settings** 中修改。

## 文档

- [使用指南（英文）](docs/usage.md)：编辑器、快捷键、ADE 模式、Review、Remote-SSH、自动更新
- [性能说明](docs/performance.md)

## 开发

```sh
make build      # 构建
make check      # go test -race ./... && go vet ./...
```

贡献流程见 [CONTRIBUTING.md](CONTRIBUTING.md)，变更记录见 [CHANGELOG.md](CHANGELOG.md)。
