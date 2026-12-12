# ◆ dodo

![Go](https://img.shields.io/badge/Go-1.26.2%2B-E87A48?logo=go&logoColor=white)
![Platforms](https://img.shields.io/badge/platforms-macOS%20%7C%20Linux%20%7C%20Windows-lightgrey)

**dodo** 是一个终端原生的 AI Agent 工作台：聚焦 **多 Agent 并行（Native + ACP）**、**真实 PTY 终端**、**多文件 Diff 审阅**、**Git Worktree 隔离** 与 **只读代码预览**。纯 Go 编写、零 CGO、单二进制，支持 macOS / Linux / Windows。

## 快速开始

需要 **Go 1.26.2+**：

```sh
git clone https://github.com/Sunmedalia/dodo.git && cd dodo
make build
./dodo .                 # 在当前目录启动工作台
```

也可以 `go install ./cmd/dodo` 安装到 Go bin 目录。建议使用支持 UTF-8、鼠标与真彩色的终端。

完整的界面说明、各面板按键、Agent、`dodo mux` 与配置项见 **[使用指南](docs/usage.md)**。

## 核心能力

| 能力 | 说明 |
|---|---|
| **聚焦工作台布局** | 三层模型 **Workspace → Tab → Pane**：左侧 Workspace 列表（`Ctrl+B` 折叠）、每个 Workspace 内多个 Tab（各自独立分屏，单 Tab 时不占标签栏）、Tab 内 Agent 主区 + 副面板（`Alt+T` 终端 / `Alt+D` Diff 审阅 / `Alt+F` 只读代码），底层保留完整 BSP 分屏 |
| **隐藏保活** | 再按一次 `Alt+T/D/F`（或点顶栏按钮）只是**隐藏**面板：终端进程、滚动与选中状态都保留，再按一次原位恢复；顶栏按钮以 `•` 标记“已隐藏仍在运行”。只有 `Alt+W` / 面板 `×` 才真正关闭 |
| **统一三层快捷键** | Modal → 全局 `Alt+...`（附 `Ctrl+Space` 等价 tmux 前缀，macOS Option 兜底）→ 面板局部键，所有面板零冲突 |
| **内置 Agent：dodo** | 纯 Go Agent Harness，支持 Anthropic / OpenAI / Gemini / DeepSeek / Ollama，内联权限审批、`@file` 与 `/cmd` 补全、检查点回滚 |
| **外部 ACP Agent 编排** | 通过 ACP v1 统一接入 Claude Code、Codex、Gemini CLI，与内置 dodo 共享同一套对话与审阅体验 |
| **多文件 Diff 审阅** | 逐 Hunk (`a`/`r`) 或逐文件 (`A`/`R`) 接受/拒绝 Agent 与 Git 改动，支持 Unified 与 Side-by-Side (`v`) |
| **只读代码预览联动** | 零依赖轻量语法高亮只读查看，支持 `v` 选行 + `Enter` / `@` 直接插入 `@path:L1-L2` 到 Agent 输入框 |
| **Git Worktree 隔离** | `Alt+N` 一键创建共享目录或独立 Git Worktree Workspace，分支、终端目录与 Diff 基线完全隔离 |
| **后台 Daemon 与 `dodo mux`** | macOS/Linux 默认守护进程保活；`dodo mux` 提供类 tmux CLI 控制分屏、发送按键、捕获输出、等待条件与执行命令 |

界面内置 `dodo`（暗色）与 `dodo-paper`（浅色）以及 18+ 社区主题（`Ctrl+K` → Switch Theme）。

## 快捷键速查

所有全局快捷键在任意面板（含终端 PTY 与 Agent 输入框）下均一致生效；如果终端未把 Option 映射为 Alt，可用 `Ctrl+Space` 前缀等价触发。

| 快捷键 | `Ctrl+Space` 前缀 | 功能 |
|---|---|---|
| `Alt+1..9` | `Ctrl+Space 1..9` | 切换 Workspace 1..9 |
| `Alt+N` | `Ctrl+Space c` | 新建 Workspace（共享目录或 Git Worktree） |
| `Alt+Shift+N` | `Ctrl+Space +` | 在当前 Workspace 新建 Tab |
| `Alt+,` / `Alt+.` | `Ctrl+Space ,` / `.` | 上一个 / 下一个 Tab |
| `Alt+Shift+W` | `Ctrl+Space &` | 关闭当前 Tab（有运行中进程时确认） |
| `Alt+A` | `Ctrl+Space a` | 聚焦 Agent 主面板 |
| `Alt+T` | `Ctrl+Space t` | 打开 / 聚焦 / 隐藏（保活）Terminal 副面板 |
| `Alt+D` | `Ctrl+Space d` | 打开 / 聚焦 / 隐藏（保活）Diff Review 副面板 |
| `Alt+F` | `Ctrl+Space f` | 打开 / 聚焦 / 隐藏（保活）Files 只读预览副面板 |
| `Alt+h/j/k/l` | `Ctrl+Space h/j/k/l` | 在可见面板与侧栏之间切换焦点 |
| `Alt+Z` | `Ctrl+Space z` | 放大 / 还原当前面板 |
| `Alt+V` / `Alt+S` | `Ctrl+Space v` / `s` | 向右 / 向下自由分屏 |
| `Alt+W` | `Ctrl+Space x` | 关闭当前面板（销毁；有运行中 shell / Agent 时确认，可改为隐藏） |
| `Alt+P` | `Ctrl+Space p` | 跳转到待审批的 Permission 请求 |
| `Ctrl+K` / `F1` | `Ctrl+Space :` | 打开统一 Command Palette |
| `Ctrl+P` | `Ctrl+Space o` | Quick Open 文件（只读预览） |
| `Ctrl+B` | `Ctrl+Space b` | 折叠 / 展开左侧 Workspace 列表 |
| `Ctrl+Q` | `Ctrl+Space q` | Detach 守护进程（前台模式下退出） |

## 原生 Agent 对话

- 执行中按 `Enter` 调整当前任务，尚未启动的工具会跳过。按 `Ctrl+G` 把消息排到当前任务结束后执行。`Ctrl+C` 中断任务，尚未送达的消息恢复到输入框。
- **思考链展示与推理强度**：`/effort [off|low|medium|high|max]` 控制推理强度；`/thinking [stream_collapse|expanded|collapsed|hidden]` 控制展示策略（默认流式 6 行紧凑预览 + 正文开始即自动折叠为带摘要单行）；随时按 `Ctrl+O` 一键展开/折叠最近思考块（浏览模式下按 `t` 切换全部）。
- **配置中心与热重载**：`/config` 打开 Native Agent 设置中心（模型/Effort/Thinking/API Key/BaseURL 与局域网 `allowInsecureHTTP`/安全与预算/历史会话），偏好改动默认持久化到 `config.json` 并热同步至运行中会话；支持命令面板 **Reload Config** 与 Unix `SIGHUP` 热重载。
- 输入 `@main.go:L10-L30` 或 `@"my file.go":L12` 引用文件。点击输入框上的引用标签可删除。每条消息最多读取 8 个引用、每个最多 300 行，正文总预算 32 KiB，仍受路径和敏感文件策略约束。
- `Esc` 进入记录浏览，`[` 和 `]` 选择工具或思考记录，`Space` 展开或折叠，`G` 回到底部。也可以点击记录标题（原地展开不跳屏）。
- `Tab` 循环切换 auto、plan、ask、review。需要跳过交互审批时显式使用 `/mode bypass`。空闲时用 `/model` 切换原生模型并保留会话（支持动态拉取 `/models` 或输入自定义模型 ID）。
- 内置编辑工具改动文件后，若没有识别到后续测试、构建或静态检查，工作台会提醒模型一次。验证状态只反映识别到的直接命令及其退出结果。复合命令、子代理报告和自定义脚本可能显示为未验证。

## 常用命令

```sh
dodo .                                 # 启动工作台（macOS/Linux 默认由后台守护进程保活）
dodo --no-daemon .                     # 前台运行，不启用守护进程
dodo --list-daemons                    # 查看运行中的守护进程
dodo --kill-daemon .                   # 停止当前目录的守护进程
dodo --doctor                          # 检查工具链、内置 dodo 与 ACP Agent
dodo --agent-run "explain main.go"     # 无头运行内置 dodo
dodo --acp-serve                       # 作为标准 ACP v1 stdio 服务端
```

### `dodo mux`（别名 `dodo mx`）

```sh
dodo mux start .                       # 无界面启动（或复用）项目守护进程
dodo mux ls --json                     # 列出所有 Workspace、Tab 与 Pane（含实时 CWD/前台进程/Agent 探测）
dodo mux split -v -k terminal -c ./api --title srv
dodo mux send -t srv "go test ./..." Enter --wait-idle --capture
dodo mux exec "git status -s"          # 无状态快速执行（加 --in-pane 可在真实终端 Shell 中保留环境执行）
dodo mux capture -t srv -S 200 -J --last-cmd --json
dodo mux events --json                 # 流式订阅工作台实时事件（另支持 follow 跟踪终端输出）
dodo mux permissions && dodo mux approve --allow
dodo mux new-workspace --worktree fix-auth --kind terminal
dodo mux dump-layout > layout.json && dodo mux apply --new-workspace layout.json
dodo mux attach                        # 附着回交互式 TUI
```

## 架构概览

- `internal/core`：无头工作台编排内核（`WorkspaceManager`、`Workspace`、统一 Native/ACP `AgentController`、BSP 布局、`ReviewController`、`FilesController`、`dodo mux` RPC 处理器），完全不依赖终端 UI，可独立竞态单测。
- `internal/tui`：精简表现层与三层输入路由器（`tcell/v3`），包含 Chrome（TopBar / Sidebar / BottomBar）、四大聚焦面板（Agent / Terminal / Diff / Files）与统一 Modal 弹窗。
- 底层引擎：`internal/agent`、`internal/acp`、`internal/terminal`、`internal/review`、`internal/git`、`internal/daemon`、`internal/workspace`、`internal/syntax`、`internal/search`。

## 配置

配置文件位于 `<UserConfigDir>/dodo/config.json`（macOS：`~/Library/Application Support/dodo/`，Linux：`~/.config/dodo/`，Windows：`%AppData%\dodo\`）。完整示例见 [`config.example.json`](config.example.json)，API 密钥保存在配置文件旁、权限为 `0600` 的 `config.json.agent-secrets.json`（也可在应用内用 `/apikey` 配置）。旧版本 `config.json` 中的多余字段会在加载时静默兼容。

## 开发

```sh
make build      # 构建
make check      # go test -race ./... && go vet ./...
```
