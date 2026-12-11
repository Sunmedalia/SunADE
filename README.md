# ◆ dodo

![Go](https://img.shields.io/badge/Go-1.26.2%2B-E87A48?logo=go&logoColor=white)
![Platforms](https://img.shields.io/badge/platforms-macOS%20%7C%20Linux%20%7C%20Windows-lightgrey)

**dodo** 是用纯 Go（零 CGO）编写的 **终端原生 AI 多路复用开发工作台**，单二进制开箱即用，覆盖 **macOS / Linux / Windows**。采用全新 **Warm Editorial Craft** 视觉设计语言（暖岩炭黑 `#121110` + 暖珊瑚陶土 `#E87A48`，附带浅色伴生主题 `dodo-paper`），将统一自由分屏多路复用、类 tmux 命令行自动化、原生 Coding Agent & Harness、ACP v1 外部 Agent 编排与多文件 Diff 审阅融为一体。

## 核心能力

- **Warm Editorial Craft 极简现代 TUI**
  - 1 行顶栏胶囊 Workspace Tab Bar（集成实时运行态 / 权限 / Review 徽章与抽屉/设置/命令入口）+ 1 行底栏状态与快捷键条（含可点击 Git 分支切换）+ 默认隐藏按需唤出的精简双视图抽屉（`Lanes | Files`，`Alt+B`）。
  - 圆角呼吸感 Pane 边框 + 聚焦 Pane 左侧陶土色重焦点竖条（`┃`）+ 聚焦 Agent 顶框内嵌 `Agent` / `New` 快捷入口 + 多分屏右下角 `%ID` 标尺，非聚焦 Agent Composer 自动折叠为 1 行。
  - 默认内置 `dodo`（暗色暖岩炭黑）与 `dodo-paper`（浅色暖麻纸）双套签名主题，以及 18+ 经典社区配色与终端自适应模式。
- **统一自由分屏多路复用（BSP 分屏树 + 多 Workspace Tab）**
  - **Agent / Terminal / Code / Review** 四类核心 ADE 视图作为平等的一等 Pane 自由嵌套分屏（`Alt+d` / `Alt+s`、`Alt+Shift+A/T/R/E`、`Alt+hjkl` 空间导航、`Alt+z` Zoom 缩放、`Alt+Shift+S` 布局预设）。
  - **多 Workspace Tab & Git Worktree 强隔离**：支持 Shared 主工作区与独立 Git Worktree Tab（`Alt+T` / `Alt+Shift+W`），自动隔离分支、PTY 工作目录与 Review 基线。
- **类 tmux 且更优化的 CLI（`dodo mux` / `dodo mx`）**
  - 通过后台 Daemon Unix Socket 提供实时终端/Agent 感知与控制，支持 `capture`（纯文本 / ANSI / scrollback / `--since-hash` 增量轮询 / `--json`）、`send`（tmux 按键记法 + DEC `?2004` Bracketed Paste + Kitty/CSI 编码 + `--wait-idle` / `--wait-match` / `--capture`）、`wait`（原子等待正则/idle/稳定/退出，超时退出码 `124`）、`exec`（哨兵精确捕获 stdout + 退出码）及完整分屏/Workspace 管理。
  - 在 `dodo` 内部终端中自动注入 `DODO_DAEMON_ID` / `DODO_DAEMON_SOCK` / `DODO_WORKSPACE_ID` / `DODO_PANE_ID`，零配置自我感知。
- **内置纯 Go Native Coding Agent & Harness（`dodo-native`）**
  - 支持 Anthropic / OpenAI / Gemini / DeepSeek / Ollama 流式客户端、`auto` / `plan` / `ask` / `review` 模式、自动折叠思考链、分类工具卡片、Tree-sitter RepoMap、上下文自动压缩、历史会话与检查点回滚。
  - **Skills & MCP**：原生发现 `.dodo/skills` / `.dodo/rules` / `.dodo/mcp.json`（兼容 `.agents/skills`、`.claude/skills`、`.mcp.json`）；密钥保存在 `0600` 权限 `.agent-secrets.json`。
  - **无头 CLI 与标准 ACP v1 服务端**：支持 `dodo --agent-run "..."` 与 `dodo --acp-serve`。
- **轻量 ADE 开发底座**
  - 集成多文件 Agent Diff Review、轻量 Code 阅读/编辑器（AVL Piece Tree + Tree-sitter 语法高亮，默认不自动拉起重型 LSP 进程）、跨平台真实 PTY/ConPTY、Git 分支/Worktree 管理与后台 Daemon 保活。

## 从源码构建

需要 **Go 1.26.2+**：

```sh
make build
./dodo .
```

## 常用命令行

```sh
dodo .                                       # 启动工作台（macOS/Linux 默认后台守护进程保活）
dodo --no-daemon .                           # 前台运行，不启用后台守护进程
dodo --remote ssh://devbox/srv/app           # Remote-SSH 远程开发与远端运行 Agent
dodo --list-daemons                          # 查看运行中的后台 dodo 守护进程
dodo --kill-daemon .                         # 停止当前目录后台守护进程
dodo --doctor                                # 检查工具链、LSP、ACP Agent 与终端图标能力
dodo --agent-run "explain main.go"           # 无头运行内置 Native Agent
dodo --acp-serve                             # 作为标准 ACP v1 stdio 服务端运行

# 类 tmux 多路复用控制（dodo mux / dodo mx）
dodo mux start .                             # 无界面后台启动（或复用）项目 daemon
dodo mux ls --json                           # 查看所有 Workspace 与 Pane（含前台进程/AI CLI/idle）
dodo mux split -v -k terminal                # 纵向分屏打开终端
dodo mux send -t term "go test ./..." Enter --wait-idle --capture
dodo mux exec "git status -s"                # 执行命令并返回干净输出与真实退出码
dodo mux capture -t term -S 200 --json       # 捕获终端 VT 屏幕与结构化元数据
dodo mux new-workspace --worktree fix-auth --kind terminal
dodo mux attach                              # 随时附着回交互式 TUI
```

## 验证与测试

```sh
make check
```
