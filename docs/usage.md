# dodo 使用指南

dodo 是终端原生的 AI Agent 工作台。本文按“先建立概念 → 再看界面 → 再看每个面板 → 最后是命令行与配置”的顺序介绍日常用法。快捷键速查也可以看 [README](../README.md#快捷键速查)。

- [核心概念：Workspace → Tab → Pane](#核心概念workspace--tab--pane)
- [界面布局](#界面布局)
- [面板的打开、隐藏与关闭](#面板的打开隐藏与关闭)
- [全局快捷键](#全局快捷键)
- [各面板操作](#各面板操作)
- [鼠标](#鼠标)
- [Agent](#agent)
- [Workspace 与 Git Worktree](#workspace-与-git-worktree)
- [后台守护进程](#后台守护进程)
- [`dodo mux` 自动化](#dodo-mux-自动化)
- [无头运行与 ACP 服务端](#无头运行与-acp-服务端)
- [配置](#配置)

---

## 核心概念：Workspace → Tab → Pane

| 层级 | 含义 | 典型操作 |
|---|---|---|
| **Workspace** | 一项独立的工作，绑定一个目录：共享仓库根目录，或独立的 Git Worktree（独立分支）。每个 Workspace 有自己的 Diff 审阅基线。与命令行、`dodo mux` 中的 *workspace* 一致。 | `Alt+N` 新建，`Alt+1..9` 切换，侧栏 `r` 重命名、`x` 关闭 |
| **Tab** | Workspace 内的一个布局页。每个 Tab 有独立的分屏、焦点与缩放状态，适合把“写代码”和“跑测试”分开摆放。 | `Alt+Shift+N` 新建，`Alt+,` / `Alt+.` 切换 |
| **Pane** | Tab 中的一个面板，共四种：**Agent**、**Terminal**、**Diff**、**Files**（只读）。 | `Alt+A/T/D/F` 打开或聚焦，`Alt+V/S` 自由分屏 |

启动后默认有一个 Workspace（`main`），里面一个 Tab，Tab 里一个 Agent 面板。

## 界面布局

```
◧ Files Diff Term │ Cmd + Tab  ◆ dodo · main  ⎇ main        ZOOM ⠋ 1 active Δ2 ⚠ 1 perm   ← 顶栏
 1 dodo ×  2 Term   + Tab                                                              ← Tab 栏（≥2 个 Tab 时才出现）
┌ WORKSPACES ─┐╭─ ◆ dodo · claude-sonnet-4-5 [auto] ──────── ◫ ⊟ × ╮╭─ ▸ Terminal ─ × ╮
│ 1 main    ● ││                                                    ││                 │
│ 2 fix-auth⠋ ││                 Agent 对话流                       ││                 │
│   ⎇ fix-auth││                                                    │╰─────────────────╯
│             ││ › 输入框                                           │╭─ ◇ Files ─── × ╮
│ + New Work… │╰────────────────────────────────────────────────────╯╰─────────────────╯
 Agent  Enter Send · Alt+Enter Newline · Tab Mode · / Cmd · @ File       Tab 1/2  ^K Commands   ← 底栏
```

**顶栏**（左 → 右）

- `◧`：显示 / 隐藏左侧 Workspace 列表（同 `Ctrl+B`）。
- `Files` `Diff` `Term`：副面板开关。**高亮**表示正在显示；带 `•` 表示**已隐藏但仍在运行**；普通样式表示未打开。点击即在“显示 / 隐藏”之间切换。窄屏时缩写为 `F` `D` `T`。
- `Cmd`：打开命令面板（同 `Ctrl+K`）。
- `+ Tab`：只有一个 Tab 时出现在这里；有多个 Tab 时移到 Tab 栏。
- `⎇ 分支名 ▾`：点击列出当前仓库的全部本地分支（当前分支置顶，标注 `current` / `worktree` / 上游）。可输入过滤；选中其他分支并确认后执行 `git switch`，被其他 worktree 占用的分支不可切换。切换会同步更新所有共用该目录的 Workspace，并按新 HEAD 重建它们的 Diff 审阅基线；重建完成前 Accept / Reject 暂不可用；同一目录同时只能进行一次切换。若 `git switch` 报错（例如 `post-checkout` hook 失败）但 HEAD 实际已改变或无法确认，仍会按实际 checkout 更新 Workspace 并重建（或清空）审阅基线，并单独提示该错误。基线无法安全读取的改动文件（读取失败、二进制或过大）不会进入审阅列表，以免 Reject 误删或覆盖内容，而是在 Diff 面板顶部列出，按 `g` 重试。侧栏 Worktree Workspace 下的分支行同样可点击。命令面板中为 `Git: Local Branches…`。
- 右侧状态：`ZOOM`（当前面板已放大，点击还原）、运行中的 Agent 数、`Δn` 待审阅文件数（点击打开 Diff）、`⚠ n perm` 待审批的权限请求（点击跳转）。

**Tab 栏**：只有一个 Tab 时不显示，把这一行留给内容区。Tab 名称默认取第一个面板（Agent 名称或 `Term` / `Diff` / `Files`），可在命令面板中重命名。活动 Tab 带 `×` 关闭按钮；放不下的 Tab 收进 `Tabs` 选择器。

**侧栏（WORKSPACES）**：每行是一个 Workspace，右侧徽标表示最重要的状态，优先级为：`⚠n` 待审批 > 转圈的运行中 > `✕` 出错 > `Δn` 待审阅 > `●` 空闲。有多个 Tab 时显示 `2▤` 之类的计数；Worktree Workspace 下方显示分支名。终端宽度小于 88 列时侧栏自动隐藏，`Ctrl+B` 可强制显示。

**面板标题栏**：显示面板名称与状态徽标。只有**聚焦的面板**显示拆分按钮 `◫`（向右分屏）和 `⊟`（向下分屏）；`×` 关闭按钮在可关闭的面板上始终显示。

**底栏**：左侧是当前焦点，中间只列出**当前面板**的局部按键，右侧固定显示 `Tab i/N` 和 `^K Commands`。提示消息、`Ctrl+Space` 前缀提示也显示在这里。

## 面板的打开、隐藏与关闭

| 操作 | 方式 | 效果 |
|---|---|---|
| 打开 / 聚焦 | `Alt+T` / `Alt+D` / `Alt+F`，`Alt+A`（Agent） | 未打开则新建并聚焦；已显示则聚焦；已隐藏则原位恢复 |
| 隐藏 | 在已聚焦的面板上再按一次 `Alt+T/D/F`；或点击顶栏高亮按钮；或命令面板 **Hide Pane** | 面板离开布局，但**终端进程、Agent 会话、滚动与选中状态全部保留** |
| 恢复 | 再按一次对应快捷键；点击带 `•` 的顶栏按钮；或命令面板 **Restore Hidden Pane…** | 回到隐藏前的位置和比例；如果原来的相邻面板已关闭，则放到默认的副面板位置 |
| 关闭 | `Alt+W`，或面板标题栏 `×` | 销毁面板，终止其中的 shell 或 Agent 会话。面板中有运行中的 shell 或 Agent 时会先确认，确认框里也可以改选“隐藏” |
| 自由分屏 | `Alt+V`（向右）/ `Alt+S`（向下），或标题栏 `◫` / `⊟` | 弹出选择框，选择新面板类型 |
| 放大 | `Alt+Z` | 当前面板占满内容区，顶栏显示 `ZOOM` |

一个 Tab 至少保留一个可见面板，最后一个面板不能隐藏或关闭。

## 全局快捷键

全局快捷键在任何面板（包括终端 PTY 和 Agent 输入框）中都生效。如果终端没有把 Option 映射为 Alt（macOS 常见），先按 `Ctrl+Space`，再按右列的键。

| 快捷键 | `Ctrl+Space` 后 | 功能 |
|---|---|---|
| `Ctrl+K` / `F1` | `:` 或 `Space` | 命令面板（所有操作的总入口，支持输入过滤） |
| `Ctrl+P` | `o` | Quick Open：模糊搜索文件并在 Files 面板只读打开 |
| `Ctrl+B` | `b` | 显示 / 隐藏 Workspace 列表 |
| `Alt+A` | `a` | 聚焦 Agent 面板 |
| `Alt+T` / `Alt+D` / `Alt+F` | `t` / `d` / `f` | Terminal / Diff / Files：打开 → 聚焦 → 隐藏 → 恢复 |
| `Alt+V` / `Alt+S` | `v` `\` `%` / `s` `-` `"` | 向右 / 向下分屏 |
| `Alt+W` | `x` / `w` | 关闭当前面板 |
| `Alt+Z` | `z` | 放大 / 还原当前面板 |
| `Alt+h/j/k/l` 或 `Alt+方向键` | `h/j/k/l` 或方向键 | 在面板之间移动焦点（向左越过最左侧面板会进入侧栏） |
| `Alt+Shift+h/j/k/l` | — | 调整当前面板大小 |
| `Alt+Shift+N` | `+` | 新建 Tab |
| `Alt+,` / `Alt+.` | `,` / `.` | 上一个 / 下一个 Tab（循环） |
| `Alt+Shift+W` | `&` | 关闭当前 Tab（有运行中的进程时先确认） |
| `Alt+N` | `c` / `n` | 新建 Workspace |
| `Alt+1..9` | `1..9` | 切换到第 n 个 Workspace |
| `Alt+P` | `p` | 跳转到待审批的权限请求（会自动恢复被隐藏的 Agent 面板） |
| `Ctrl+Q` / `Alt+Q` | `q` | 守护进程模式下 detach；前台模式下退出 |

## 各面板操作

### Agent

**输入框**（默认焦点）

| 键 | 功能 |
|---|---|
| `Enter` | 发送；dodo 执行中时作为引导（Steer）调整当前任务 |
| `Ctrl+G` | dodo 执行中时将消息排入队列，在当前任务结束后继续执行 |
| `Alt+Enter` / `Shift+Enter` / `Ctrl+J` | 换行 |
| `Tab` | 切换模式：`auto` → `plan` → `ask` → `review` |
| `/` | 弹出 slash 命令补全；`@` 弹出文件补全（支持 `@path:L10-L30` 与带空格路径 `@"my file.go":L12`）。补全弹窗中 `↑/↓` 选择，`Tab` / `Enter` 确认，`Esc` 关闭 |
| `↑` / `↓` | 多行输入时在行间移动光标；位于首/末行时浏览输入历史 |
| `Ctrl+O` | 一键展开 / 折叠最近一条思考链（无思考块时回退到最近工具项） |
| `Ctrl+C` | Agent 运行中时中断本轮（未送达的队列消息会恢复到输入框）；否则清空输入 |
| `Esc` | 清空输入；输入为空时进入对话滚动模式 |
| `PgUp` / `PgDn` | 滚动对话 |
| `Ctrl+A` / `Ctrl+E` / `Ctrl+U` | 行首 / 行尾 / 清空到行首 |

**权限审批**：Agent 请求执行命令或写文件时，输入框上方出现审批卡片（多行展示详情，多条待审时显示 `1/N`）。输入框为空时按 `a` 允许一次、`A` 本会话总是允许、`r` 拒绝、`Esc` 取消。

**对话滚动模式**：`[` / `]` 在工具分组与思考记录之间选择，`Space` 折叠 / 展开选中项（也可直接点击记录标题原地切换不跳屏），`t` 一键展开 / 折叠全部思考链，`j/k` 逐行，`Ctrl+D` / `Ctrl+U` 翻页，`g` 到顶、`G` 到底，`Esc` / `i` / `Enter` 回到输入框。

### Terminal

终端是真实 PTY，除全局快捷键外的所有按键都直接发给 shell。`Shift+PgUp` / `Shift+PgDn` 浏览回滚缓冲区，任意其他按键回到底部。

shell 以 0 退出时自动关闭该终端会话；非 0 退出时面板保留，按 `r` 重启，按 `Enter` / `Esc` / `q` / `Ctrl+D` 关闭。命令面板 **New Terminal Session** 可在同一个终端面板中再开一个 shell。

### Diff 审阅

Diff 面板汇总当前 Workspace 中 Agent 的改动以及 Git 工作区的改动，左侧是文件列表，右侧是内容。

| 键 | 功能 |
|---|---|
| `Tab` | 在文件列表和内容之间切换焦点（`h` / `l`、`Enter` 也可以） |
| `j/k`、`Ctrl+D/U` | 在文件列表中选择文件；在内容中滚动 |
| `n` / `N` | 下一个 / 上一个 Hunk（跨文件） |
| `a` / `r` | 接受 / 拒绝当前 Hunk。拒绝会把磁盘上的内容还原 |
| `A` / `R` | 接受 / 拒绝整个文件 |
| `v` | 切换 Unified / Side-by-Side |
| `o` | 在 Files 面板中打开当前文件 |
| `p` | 在 `Changes` 与 `Pull Request` 视图之间切换（也可点击面板顶部的标签） |

Diff 审阅基线绑定到当时的 checkout（HEAD 与分支）。如果在终端里提交或切换了分支，下次刷新或执行 Accept / Reject 时会发现 checkout 已变化：审阅按新 HEAD 重建，本次操作被拒绝，所有共用该目录的 Workspace 的分支名同步更新。Git 新增文件的基线优先取 HEAD，HEAD 中没有时取暂存区（stage 0），因此对已暂存的新文件执行 Reject 会恢复为暂存内容，而不是删除文件。Reject 写盘前会核对磁盘内容是否与审阅时一致；工作区文件变为二进制或在刷新后又被修改时会拒绝写入，并提示按 `g` 刷新。

**Pull Request 视图**通过 GitHub CLI（需安装 `gh` 并 `gh auth login`）展示当前分支的 PR：编号、标题、状态（Open / Draft / Merged / Closed）、作者、`head → base`、增删行数与文件数、评论数、Review 结论、可合并状态、CI Checks 明细、各 Reviewer 最新结论和描述正文；下方列出仓库的 Open PR（每次加载最新 30 条，超出时按 `m` 再加载 30 条，或按 `#` 输入编号直接打开任意 PR），点击可查看任一 PR 的详情。每个 Diff 面板独立记住自己正在查看的 PR；切换分支后自动重新获取。命令面板中为 `Git: Pull Request`。

| 键 | 功能 |
|---|---|
| `g` | 重新拉取 PR 信息 |
| `j/k`、`Ctrl+D/U`、鼠标滚轮 | 滚动 |
| `n` / `N` | 查看下一个 / 上一个 Open PR |
| `c` | 回到当前分支的 PR |
| `m` | 加载更多 Open PR |
| `#` | 按编号打开 PR |
| `w` | 在浏览器中打开 PR（`gh pr view --web`） |
| `p` / `Esc` | 返回改动列表 |

### Files（只读）

左侧是文件树，右侧是带语法高亮的代码预览。文件内容只读，不会被修改。

| 位置 | 键 | 功能 |
|---|---|---|
| 文件树 | `j/k` | 移动 |
| | `Enter` / `l` | 展开目录或打开文件 |
| | `h` / `Backspace` | 折叠目录，或跳到上级目录 |
| | `/` | 过滤文件名（`Enter` 确认，`Esc` 清除） |
| | `Esc` | 清除过滤；没有过滤时回到 Agent |
| 代码 | `j/k`、`Ctrl+D/U`、`g` / `G` | 移动、翻页、到首行 / 末行 |
| | `/`、`n` | 文件内搜索、下一个匹配 |
| | `v` | 开始 / 取消行选择 |
| | `Enter` | 把 `@path`（有选区时为 `@path:L1-L2`）插入 Agent 输入框 |
| | `@` | 同上；没有选区时插入当前行 `@path:Ln` |
| | `Esc` / `h` / `Backspace` | 取消选区或搜索，然后回到文件树 |
| 两者 | `Tab` | 在文件树和代码之间切换 |

面板很窄时只显示文件树或代码中的一个，代码视图顶部会显示 `← Files` 按钮，用于返回文件树。

### Workspace 列表（侧栏）

`Alt+h` 从最左侧的面板进入侧栏。`j/k` 选择，`Enter` 切换，`n` 新建，`r` 重命名（留空恢复为分支名 / 目录名），`x` 关闭（会先确认），`Esc` / `l` 返回面板。命令面板中也有 “Rename Workspace”。

### 弹窗

命令面板、Quick Open 等选择类弹窗：直接输入即可过滤，`↑/↓` 选择，`Enter` 执行，`Esc` 关闭，也可以用鼠标点击。确认框支持 `y` 确认、`n` 取消。

## 鼠标

需要配置 `mouseCapture: true`（默认开启）。

- 点击面板即可聚焦；点击顶栏按钮、Tab、侧栏条目、标题栏 `◫ ⊟ ×` 执行对应操作。
- 拖动面板之间的分隔线可以调整比例。
- 滚轮滚动鼠标所在的面板：Agent 对话、终端回滚、Diff 内容；在 Files 面板中，鼠标位于文件树还是代码区就滚动哪一边。
- 点击弹窗外部关闭弹窗。

## Agent

### 切换 Agent、模型与 API Key

- **dodo**（ID `dodo`，旧 ID `dodo-native` 仍兼容）是内置的纯 Go Agent，支持 Anthropic、OpenAI、Gemini、DeepSeek，以及 Ollama 等 OpenAI 兼容服务。
- **ACP Agent**：Claude Code、Codex、Gemini CLI 等，通过 ACP v1 接入，需要在 `PATH` 中安装对应的适配器（如 `claude-agent-acp`、`codex-acp`）。`dodo --doctor` 会检查它们是否可用。
- `/agent` 或命令面板 **Switch Agent** 切换 Agent；`/model` 选择 dodo 的 Provider 与模型；`/apikey` 保存 API Key。

### 模式

| 模式 | 行为 |
|---|---|
| `auto` | 默认。读取、修改文件，普通命令（构建、测试、安装依赖、一般文件操作等）直接执行；只有高危命令需要审批（见下文） |
| `plan` | 只读调研，输出结构化的实施计划 |
| `ask` | 严格只读的问答，不改文件也不执行命令 |
| `review` | 代码审阅 |

输入框中按 `Tab` 循环切换，也可以用 `/mode <name>` 直接设置。配置中还可以把 `nativeAgent.defaultMode` 设为 `bypass`（跳过审批），请谨慎使用。

**auto 模式下需要审批的高危命令**：`sudo` / `su` 等提权；`rm -rf`、删除或覆盖工作区外（根目录、`~`、`/etc`、`/usr` 等系统目录、`..`）的路径；`git push --force`（普通 `git push` 直接执行）、`git reset --hard`、`git rebase`、`git commit --amend`、`git clean -f`、丢弃工作区改动等；`npm/cargo/twine publish`、`gh release/repo delete/pr merge`；`docker system prune/rm -f/push`、`kubectl delete/apply`、`helm`、`terraform apply/destroy`、云资源删除；`DROP TABLE` 等破坏性 SQL；关机重启、`killall`、停用系统服务；`curl … | sh` 或 `bash <(curl …)` 等远程脚本执行；重定向写入工作区外的路径（`/dev/null` 除外）。无法静态判定实际执行内容的写法也按高危处理：命令名来自变量或命令替换（`$CMD …`）、把程序文本管道或重定向给裸解释器（`base64 -d | sh`、`python3 <<EOF`）、命令行内联的解释器代码（`python3 -c`、`node -e`、`perl -pe`、`ruby -e`、`php -r` 等，包括经 `uv run` / `npx` 等转发，以及 `python3.13`、`pythonw`、`py -3.13`、`ruby3.3`、`php8.3` 等带版本号或替代实现的解释器）、会执行命令的 awk（`system()`、管道到命令）与 sed（`e` 命令 / `s///e`）；运行工作区内的脚本或模块（如 `python3 scripts/x.py`、`python3 -m pytest`）不受影响。`bash -c "…"` / `eval "…"` 会解析内层命令后再判定，多行命令会按语句逐条检查，`\` 续行按 shell 规则拼接后再判定。高危命令只能“允许一次”，不提供“总是允许”。如需恢复“普通命令也要审批”的严格策略，设置 `nativeAgent.requireCommandPermission: true`。

### Slash 命令

| 命令 | 功能 |
|---|---|
| `/mode` | 切换或设置模式 |
| `/agent` | 切换 Agent |
| `/model` | 选择 Provider 与模型 |
| `/apikey` | 配置 API Key |
| `/worktree` | 新建 Git Worktree Workspace |
| `/theme` | 切换主题 |
| `/rewind [ID]` | 默认回滚最近的检查点。发现外部修改时停止，若中断则用同一 ID 重试 |
| `/rewind --confirm-legacy ID` | 仅用于缺少写入后哈希的旧检查点。先备份有价值的修改，确认后可能覆盖或删除文件 |
| `/compact` | 压缩对话上下文 |
| `/clear` | 清空对话，开始新会话 |
| `/help` | 在对话中列出快捷键 |

### 引用文件

在输入框中输入 `@` 补全文件路径；或者在 Files 面板中选中若干行后按 `Enter` / `@`，把 `@path:L1-L2` 插入输入框。

### 审阅 Agent 的改动

Agent 写入的文件会进入当前 Workspace 的 Diff 审阅列表，顶栏和侧栏显示 `Δn`。按 `Alt+D` 逐个 Hunk 接受或拒绝。

## Workspace 与 Git Worktree

`Alt+N`（或 `/worktree`、侧栏底部 `+ New Workspace`）提供两种 Workspace：

- **Git Worktree Workspace**（推荐）：在 `<仓库>/.worktrees/<名称>` 下创建独立工作树和 `dodo/<名称>` 分支。终端工作目录、Files 预览与 Diff 基线都限定在这个工作树内，多个 Agent 可以并行修改而互不干扰。
- **Shared Workspace**：与主仓库共享同一目录，适合不需要隔离的辅助工作。

关闭 Worktree Workspace 时，确认框中可以选择 **Close & remove worktree** 同时删除工作树目录（分支保留）。确认框打开后会在后台检查工作树：有未提交改动时，该选项变为 **Close & force-remove worktree**，并列出将丢弃的改动数和文件。强制删除只会丢弃确认框里列出的改动：Workspace 关闭、终端和 Agent 停止后会重新核对一次，如果改动有变化（新增、替换、内容被修改，或暂存了新的版本），工作树会保留，并弹出列出当前改动的新确认框。删除失败时 Workspace 照常关闭，底栏提示工作树被保留的原因。

## 后台守护进程

在 macOS / Linux 上，`dodo .` 默认启动或复用该目录的后台守护进程，再把界面附着上去。关闭终端窗口或按 `Ctrl+Q` 只会 detach，Workspace、终端和 Agent 继续在后台运行；再次执行 `dodo .` 或 `dodo mux attach` 即可回到原样。Windows 上不支持守护进程，始终以前台模式运行。

```sh
dodo --no-daemon .          # 前台运行，退出即结束
dodo --list-daemons         # 列出运行中的守护进程
dodo --kill-daemon .        # 停止当前目录的守护进程（--force 强制）
dodo --kill-all-daemons     # 停止所有守护进程
```

在界面中，命令面板的 **Shutdown Daemon** 会停止守护进程以及其中的所有面板。

## `dodo mux` 自动化

`dodo mux`（别名 `dodo mx`）是类 tmux 的 AI 工作台命令行控制面，支持无头编排、事件驱动等待、OSC 133 Shell Integration、流式订阅与 Agent 远程审批。完整参数见 `dodo mux help`。

```sh
dodo mux start .                                   # 无界面启动（或复用）守护进程
dodo mux stop .                                    # 停止守护进程（-f 强制，--idle 仅空闲时）
dodo mux ls --json                                 # 列出 Workspace、Tab 与面板（含实时 CWD/前台进程/AI Agent 检测）
dodo mux list-panes                                # 表格列出面板；* 聚焦，Z 放大，H 已隐藏
dodo mux split -v -k terminal -c ./api --title srv # 向下分出终端，支持自定义目录、标题、--ratio、-b
dodo mux send -t srv "go test ./..." Enter --wait-idle --capture
dodo mux exec "git status -s"                      # 无状态快速执行，返回干净输出与退出码
dodo mux exec --in-pane -t srv "pwd"               # 在真实终端 Shell 中执行，保留 cd/export/venv 状态
dodo mux capture -t srv -S 200 -J --last-cmd --json # 抓屏（-J 拼接软换行，--last-cmd 仅取上次 OSC 133 命令输出）
dodo mux wait -t agent --idle --permission         # 事件驱动等待空闲或 Agent 权限请求
dodo mux events --json                             # 订阅工作台实时事件流（NDJSON）
dodo mux follow -t srv                             # 流式跟踪终端新增输出
dodo mux shell-init zsh                            # 输出 OSC 133 + OSC 7 Shell 集成脚本
dodo mux permissions --json                        # 列出待审批权限请求
dodo mux approve --allow                           # 远程审批（--allow | --always | --deny | --cancel）
dodo mux agent mode plan                           # 控制 Agent（cancel|mode|model|switch|queue|clear|compact|rewind）
dodo mux open main.go:42                           # 在 Files 只读预览面板打开指定文件
dodo mux hide -t srv && dodo mux show -t srv       # 隐藏保活 / 恢复面板（或 toggle terminal|diff|files|agent）
dodo mux new-tab -k terminal --title logs          # 三层模型 Tab 管理（list-tabs/switch-tab/rename-tab/kill-tab）
dodo mux swap-pane %1 %2                           # 交换面板位置；另有 respawn-pane / rename-pane / rename-workspace
dodo mux kill-pane %4                              # 关闭面板（忙碌的 Agent/终端需传 -f/--force）
dodo mux dump-layout > layout.json                 # 导出声明式布局模板
dodo mux apply --new-workspace layout.json         # 一键重建多 Tab/分屏工作区
dodo mux batch < ops.jsonl                         # 单连接批量执行多条控制 RPC
```

目标（`-t`）写法：留空 / `active` / `.` 表示当前面板（在 dodo 终端与内置/ACP Agent 子进程内默认注入 `$DODO_DAEMON_SOCK` / `$DODO_PANE_ID`）；`%3` 表示面板 ID；`last` / `next` / `prev` / `left` / `right` / `up` / `down` 表示相对/方向定位；`term` / `agent` / `diff` / `files` 会依次检索当前 Tab 可见面板、隐藏保活面板、其他 Tab 与其他 Workspace；`ws:pane` 与 `ws:tab.pane` 支持跨工作区/Tab 精确定位；还支持 `title:`、`cwd:`、`agent:`、`state:busy|idle|perm|hidden` 谓词选择器。

## 无头运行与 ACP 服务端

```sh
dodo --doctor                                   # 检查工具链、内置 dodo 与 ACP Agent
dodo --agent-run "explain main.go"              # 无头运行一次内置 dodo
dodo --agent-run "fix the failing test" \
     --agent-mode auto --agent-auto-approve \
     --agent-max-steps 50 --agent-max-cost 2 --agent-timeout 30m --agent-json
dodo --acp-serve                                # 以 ACP v1 stdio 服务端暴露内置 dodo
```

`--agent-run` 的退出码：`0` 完成，`1` 出错，`2` 取消、达到步数或预算上限、`max_tokens` 或模型拒绝。`--agent-provider` / `--agent-model` 可临时覆盖模型；`--agent-trust-workspace-mcp` 允许启动工作区里 `.dodo/mcp.json` / `.mcp.json` 声明的 MCP 服务器。

## 配置

配置文件：`<UserConfigDir>/dodo/config.json`

- macOS：`~/Library/Application Support/dodo/config.json`
- Linux：`~/.config/dodo/config.json`
- Windows：`%AppData%\dodo\config.json`

可以用 `--config <path>` 指定其他位置。API Key 保存在配置文件旁的 `config.json.agent-secrets.json`（权限 `0600`），可以用 `/apikey` 写入，也可以通过各 Provider 的 `apiKeyEnv` 环境变量提供。在界面中保存的设置（主题、模型、API Key 等）会通知同目录的其他守护进程重新加载；手动编辑配置文件后，需要重启守护进程（`dodo --kill-daemon .` 后再运行 `dodo .`）才会生效。

完整示例见 [`config.example.json`](../config.example.json)。常用字段：

| 字段 | 说明 |
|---|---|
| `theme.name` | 主题，也可以用 `/theme` 或命令面板 **Switch Theme** 切换并保存。内置 `dodo`、`dodo-paper`、`auto`、`terminal-default`，以及 Tokyo Night、Dracula、Nord、Gruvbox、Catppuccin、One Dark、Monokai、Rosé Pine、Solarized、GitHub、Evergarden 等深色 / 浅色主题 |
| `mouseCapture` | 是否捕获鼠标（默认 `true`）。关闭后可以用终端原生的方式选择文字，但点击和拖动不再生效 |
| `activityIcons` | `auto`（默认，按终端能力选择）/ `nerd` / `unicode` / `ascii`；终端字体缺少符号时用 `ascii` |
| `shell` / `shellArgs` | 终端面板使用的 shell |
| `terminalScrollback` | 终端回滚行数（默认 10000） |
| `extraPaths` | 查找外部工具（如 ACP 适配器）时额外搜索的目录 |
| `defaultAgent` | 新 Agent 面板默认使用的 Agent（默认 `dodo`） |
| `agents.<id>` | ACP Agent 定义：`command`、`args`、`sensitiveFilePolicy`（`confirm` / `block` / `allow`）、`permissionTimeoutSec` |
| `nativeAgent.defaultProvider` / `defaultModel` / `defaultMode` | dodo 默认的 Provider、模型与模式 |
| `nativeAgent.providers.<id>` | Provider 定义：`kind`（`anthropic` / `openai-chat` / `openai-responses` / `gemini`）、`baseURL`、`apiKeyEnv`、`defaultModel`、`models`、`headers` |
| `nativeAgent.maxStepsPerTurn` / `maxCostUSDPerTurn` | 每轮步数与费用上限，`0` 表示不限 |
| `nativeAgent.autoCompact` / `compactionThreshold` | 上下文达到阈值时自动压缩 |
| `nativeAgent.backgroundCompaction` | 默认关闭。开启自动压缩且未设置单轮费用上限时，在接近阈值时提前生成摘要。未使用的摘要也可能计费 |
| `nativeAgent.sensitiveFilePolicy` | 访问 `.env*`、`*.pem`、`*.key` 等敏感文件时的策略 |
| `nativeAgent.requireCommandPermission` | `false`（默认）时 auto 模式只对高危命令弹审批；`true` 时构建、测试等普通命令也需审批 |
| `nativeAgent.mcpServers` | MCP 服务器（`stdio` 或 `http`） |
| `nativeAgent.hooks` | 在 `PreToolUse` / `PostToolUse` / `PostEdit` / `Stop` 事件上运行的命令 |
| `nativeAgent.skills` | Skills 开关与额外目录。默认会读取项目内的 `.dodo/skills`、`.claude/skills`、`.agents/skills`，以及 `~/.claude/skills`、`~/.agents/skills` |
| `nativeAgent.ui.thinkingDisplay` | thinking 的显示方式：`stream_collapse`（默认）/ `collapsed` / `expanded` |

`keybindings` 与 `agentReview` 字段目前会被读取，但还没有生效，暂时不必配置。旧版本配置中多余的字段会被忽略，不会报错。
