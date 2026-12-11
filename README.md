# SunADE

![Go](https://img.shields.io/badge/Go-1.26.2%2B-00ADD8?logo=go&logoColor=white)
![Platforms](https://img.shields.io/badge/platforms-macOS%20%7C%20Linux%20%7C%20Windows-lightgrey)

SunADE 是用纯 Go（零 CGO）编写的 **ADE-first（Agentic Development Environment）终端 AI 开发工作台**，单二进制开箱即用，覆盖 **macOS / Linux / Windows**。从 SunBook 独立拆分而来，专注于多路 AI Agent 并发开发、原生 Coding Agent & Harness、ACP v1 外部 Agent 编排与多文件 Diff 审阅工作流。

## 核心能力

- **ADE-first 多路复用工作台（`adeMux`）**
  - 同时运行多路同构或异构 Agent Lane（内置 `sunade-native` + Claude Code / Codex / Gemini CLI / OpenCode / Goose 等外部 ACP Agent）。
  - 支持 **Focused ↔ Split (H/V) ↔ 2×2 Grid** 多视口分屏（`Alt+Shift+S`）、`Alt+1`–`Alt+6` 快速切 Lane、`Ctrl+K M` 单路临时最大化、拖拽调比与多路独立 Content Copy Mode。
  - **Git Worktree 强隔离并行 Lane**：自动创建独立 Worktree 分支、独立 Review 基线与绑定终端，支持安全合并与脏工作树 fail-closed 清理。
  - **Multi-Lane Broadcast**：将同一 Prompt 并发下发至多路 Lane 并展开分屏对照。
  - **跨路统一权限审批浮层（`Ctrl+K P`）**：FIFO 队列集中审批并醒目标注来源 Lane / Worktree。
- **内置纯 Go Native Coding Agent & Harness（`sunade-native`）**
  - 支持 Anthropic / OpenAI / Gemini / DeepSeek / Ollama 流式客户端、`auto` / `plan` / `ask` / `review` 模式、自动折叠思考链、分类工具卡片、Tree-sitter RepoMap、上下文自动压缩、分栏历史会话、检查点回滚、Hooks。
  - **Skills & MCP**：优先发现 `.sunade/skills` / `.sunade/rules` / `.sunade/mcp.json`，同时向后兼容 `.sunbook/`、`.agents/skills`、`.claude/skills` 与 `.mcp.json`；密钥保存在 `0600` 权限 `.agent-secrets.json` 中。
  - **无头 CLI 与标准 ACP v1 服务端**：支持 `sunade --agent-run "..."`（含 `--agent-json`、`--agent-max-steps`、`--agent-max-cost`、`--agent-timeout`）与 `sunade --acp-serve`。
- **右侧 Context Stage 与完整开发底座**
  - **Overview / Review / Code / Terminal** 四视图自由切换与锁定：
    - **Review**：多文件 Agent Diff 审阅流（Unified / Side-by-Side、逐块/逐文件 Accept/Reject/Undo、就地编辑、冲突保护）。
    - **Code**：AVL Piece Tree + Tree-sitter 语法高亮 + Multi-LSP + 外部格式化器。
    - **Terminal**：跨平台真实 PTY / Windows ConPTY 多会话终端。
  - 集成 **Explorer / Workspace Search / Git（Diff/Log/Stash/Branches/Worktree）/ Remote-SSH（远程 Agent/LSP/PTY/Watcher/端口转发）/ 后台 Daemon 守护进程**。
  - **运行时与 SunBook 完全隔离**：独立配置目录（`<UserConfigDir>/SunADE/config.json`）、独立 Daemon Socket（`SUNADE_DAEMON_DIR` / `sa-*`）、独立远端服务端（`~/.sunade-server/`），可与 `sunbook` 在同一项目目录并行运行互不干扰。

## 从源码构建

需要 **Go 1.26.2+** ：

```sh
make build
./sunade .
```

## 常用命令行

```sh
sunade .                                       # 启动 ADE 工作台（macOS/Linux 默认后台守护进程保活）
sunade --no-daemon .                           # 前台运行，不启用后台守护进程
sunade --remote ssh://devbox/srv/app           # Remote-SSH 远程开发与远端运行 Agent
sunade --list-daemons                          # 查看运行中的后台 SunADE 守护进程与活跃 Lane
sunade --kill-daemon .                         # 停止当前目录后台守护进程
sunade --doctor                                # 检查工具链、LSP、ACP Agent 与终端图标能力
sunade --agent-run "explain main.go"           # 无头运行内置 Native Agent
sunade --acp-serve                             # 作为标准 ACP v1 stdio 服务端运行
```

## 验证与测试

```sh
make check
```
