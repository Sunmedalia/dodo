<div align="center">

# dodo

多 Agent 并行 · 真实 PTY 终端 · 多文件 Diff 审阅 · Git Worktree 隔离

[![Release](https://img.shields.io/github/v/release/Sunmedalia/dodo?color=2563EB)](https://github.com/Sunmedalia/dodo/releases/latest)
[![Go](https://img.shields.io/badge/Go-1.26.2%2B-E87A48?logo=go&logoColor=white)](go.mod)
[![Platforms](https://img.shields.io/badge/platforms-macOS%20%7C%20Linux%20%7C%20Windows-64748B)](#快速开始)
[![CGO](https://img.shields.io/badge/CGO-free-2E8B57)](#快速开始)

[快速开始](#快速开始) · [核心能力](#核心能力) · [快捷键](#快捷键速查) · [Dodo Bot](#dodo-bot框架操作助手) · [Agent 群聊](#agent-群聊与-group-mcp) · [多项目控制台](#多项目控制台) · [多 Agent 编排](#多-agent-编排) · [外部 Agent 协议](#外部-agent-协作技能与协议) · [`dodo mux`](#dodo-mux) · [配置](#配置) · [使用指南](docs/usage.md)

</div>

---

<p align="center">
  <img src="docs/images/workbench-v2.svg" alt="dodo 工作台" width="860" />
</p>

上图为 v0.1.11 在 136 × 32 模拟终端渲染的示例会话（三视图侧栏、双面板分屏与底部状态栏）。[查看改版前的同一场景](docs/images/workbench-before.svg)

<table>
  <tr>
    <td align="center" width="50%">
      <img src="docs/images/sidebar-agents.svg" alt="Agents 侧栏按状态排序与权限提醒" /><br />
      <sub><strong>Agents 视图</strong>：按待审批 → 运行中 → 空闲排序，顶部与底栏同步提示权限请求</sub>
    </td>
    <td align="center" width="50%">
      <img src="docs/images/menu-unified.svg" alt="统一分组 Menu 菜单与跨项目提醒" /><br />
      <sub><strong>分组 Menu ▴</strong>：<code>Panes / Create / Workbench</code> 分组、动态快捷键、恢复隐藏面板与跨项目提醒</sub>
    </td>
  </tr>
</table>

**dodo** 把多个 AI Agent、真实终端、代码改动审阅与 Git Worktree 收进同一个终端界面。它以 **纯 Go、零 CGO、单二进制** 交付，在 macOS、Linux、Windows 上开箱即用。

## 为什么是 dodo

- **并行而不混乱**：每个 Workspace 都有独立的分支、终端目录与 Diff 基线，多个 Agent 同时工作互不干扰。
- **默认原生终端 + 编排外部 CLI + 轻量 Dodo Bot**：启动默认打开真实 PTY 终端，并行运行 Claude Code、Codex、Gemini CLI、Pi、OpenCode 或自建外部 CLI Agent，并通过 `dodo hook`、`dodo mcp group`、`dodo inbox` 与 `dodo run` 桥接；同时按需提供轻量 **Dodo Bot**（`Alt+B` / `dodo bot`），只操作 Dodo 框架本身而不修改业务代码。
- **改动可控**：每一处 Agent 或 Git 改动都经过逐 Hunk / 逐文件的审阅，接受或拒绝由你决定。
- **可脚本化**：`dodo mux` 提供类 tmux 的命令行接口，方便自动化与 Agent 之间的协作。

## 快速开始

在终端中运行对应的命令，按提示选择是否配置 PATH 和安装 Agent Skill。

**macOS / Linux**

```sh
curl -fsSL https://raw.githubusercontent.com/Sunmedalia/dodo/main/install.sh | sh
```

**Windows x64（PowerShell）**

```powershell
irm https://raw.githubusercontent.com/Sunmedalia/dodo/main/install.ps1 | iex
```

安装后重新打开终端，在项目目录运行 `dodo .` 启动工作台（默认打开终端面板）。[安装指南](docs/usage.md#安装与升级)

在终端面板中可直接运行已安装的 Claude Code、Codex、Gemini CLI、Pi、OpenCode 或任意自建外部 CLI Agent（使用各自的登录和配置），或按 `Alt+B` 呼出轻量 **Dodo Bot** 用自然语言编排工作区、分屏、群聊与任务。

按 `Ctrl+K` 搜索 **Toggle Zen Mode** 进入专注模式，再次执行即可恢复。原版暖色主题可以在 **Switch Theme** 中选择 `dodo-classic`。

## 核心能力

| 能力 | 说明 |
|---|---|
| **三层工作台与拖拽分屏** | **Workspace → Tab → Pane**：左侧支持 **`Spaces` / `Agents` / `Groups` 三视图侧栏**（`Ctrl+B` 折叠）——顶行一键标签切换（带实时状态徽标）+ 上下文快捷按钮（`⊞`/`⊟`、`⌕`、`+`），窄宽自动降级下拉；行首 `▸`/`▾` 折叠与防误触仅聚焦 `×`；悬停滚轮与交互式滚动条；底部自适应多按钮操作坞；智能点击焦点分流与拖拽预览停靠/分屏 |
| **统一分组 `Menu ▴` 菜单** | 底栏菜单分为 **`Panes` / `Create` / `Workbench`** 三组并动态显示真实快捷键；统一 `Agent` / `Files` / `Diff` / `Term` / `Inbox` / `Groups` / `Settings` / `Floating Term` 开关与返回语义；内置 `Restore Hidden`、`+ Space`、`Switch Project`（侧栏折叠后仍可切换并显示跨项目提醒）、`Tasks`、`Layout Presets` 与 `Switch Theme` |
| **隐藏保活** | 再按一次面板快捷键只是**隐藏**：终端进程、滚动与选中状态全部保留，再按原位恢复；只有 `Alt+W` 或面板 `×` 才真正关闭 |
| **统一快捷键** | Modal → 全局 `Alt+…` → 面板局部键三层路由，所有面板零冲突；`Ctrl+Space` 作为 tmux 风格前缀兜底 |
| **轻量 Dodo Bot** | 按 `Alt+B`（`^B b`）或运行 `dodo bot "<指令>"` 呼出专注操作 Dodo 框架的 LLM 助手：支持工作区/Tab/分屏控制、多 Agent 编排、群聊/Inbox 协作与状态观测，严禁直接读写项目源码或执行任意 Shell；破坏性操作默认弹窗/交互确认 |
| **外部 CLI 桥接与 Inbox** | 在 PTY 终端中运行 Claude Code、Codex、Gemini CLI、Cursor、AGY、Pi、OpenCode 等，通过 `dodo hook` 与 `dodo inbox` 实时同步状态、隔离投递、权限提醒与跨 Harness 协作 |
| **Agent 群聊与 Group MCP** | 按 `Alt+G` 加入或创建讨论，支持并行/顺序/独立评审、`/council` 与 `/critique` 匿名交叉互评、`@file:L1-L2` 代码引用、`/decision` 置顶决策、`/presets` 预设、`/archive` 归档、时间线搜索分页、`/task` Worktree 结果回传与内置 **`dodo mcp group`**。参见[群聊指南](docs/groups.md)与[Group MCP 桥接](docs/group-mcp.md) |
| **多 Agent 任务编排** | `dodo run` / `task` / `worker` / `gate` / `workflow` 支持持久化 Run、任务 DAG 依赖、决策门、Worktree 集成以及定时/CI 触发工作流 |
| **多文件 Diff 审阅** | 逐 Hunk（`a`/`r`）或逐文件（`A`/`R`）接受或拒绝改动，支持 Unified 与 Side-by-Side（`v`） |
| **只读代码预览** | 轻量语法高亮，`v` 选行后按 `Enter` 或 `@` 即可把 `@path:L1-L2` 插入 Agent 输入框 |
| **Git Worktree 隔离** | `Alt+N` 一键创建共享目录或独立 Worktree 的 Workspace，分支、终端与 Diff 基线完全隔离 |
| **守护进程与 `dodo mux`** | macOS / Linux 默认由后台守护进程保活；`dodo mux` 可控制分屏、发送按键、捕获输出、等待条件并执行命令 |
| **主题** | 按 `Ctrl+K` → **Switch Theme** 预览 [Dodo Dark、Mint、Iris、Frost](docs/images/themes.png)、Tokyo Night、Catppuccin Mocha 和 GitHub Light，也可选择 Auto、Terminal Default 或自定义主题 |

## 快捷键速查

全局快捷键在任何面板（包括终端 PTY 与 Agent 输入框）中均一致生效。若终端未把 Option 映射为 Alt，可使用 `Ctrl+Space` 前缀等价触发。

**Workspace 与 Tab**

| 快捷键 | 前缀 | 功能 |
|---|---|---|
| `Alt+1..9` | `Ctrl+Space 1..9` | 切换到第 1–9 个 Workspace |
| `Alt+N` | `Ctrl+Space c` | 新建 Workspace（共享目录或 Git Worktree） |
| `Alt+Shift+N` | `Ctrl+Space +` | 在当前 Workspace 新建 Tab |
| `Alt+,` / `Alt+.` | `Ctrl+Space ,` / `.` | 上一个 / 下一个 Tab |
| `Alt+Shift+W` | `Ctrl+Space &` | 关闭当前 Tab（有运行中进程时确认） |
| `Ctrl+B` | `Ctrl+Space b` | 折叠 / 展开 Workspace 列表 |

**面板**

| 快捷键 | 前缀 | 功能 |
|---|---|---|
| `Alt+B`（非输入态） | `^B b` | 呼出 / 隐藏 Dodo Bot（框架操作助手） |
| `Alt+T` | `^B t` | 打开 / 聚焦 / 隐藏 Terminal 面板 |
| `Alt+D` | `Ctrl+Space d` | 打开 / 聚焦 / 隐藏 Diff 审阅面板 |
| `Alt+F` | `Ctrl+Space f` | 打开 / 聚焦 / 隐藏 Files 只读预览 |
| `Alt+I` | `Ctrl+Space i` | 打开 / 切换 Agent Inbox |
| `Alt+G` | `Ctrl+Space Shift+G` | 打开 / 切换 Agent 群聊 |
| `Alt+Space` | `Ctrl+Space Shift+P` | 开关悬浮终端（Floating Scratchpad） |
| `Alt+h/j/k/l` | `Ctrl+Space h/j/k/l` | 在可见面板与侧栏之间切换焦点 |
| `Alt+Z` | `Ctrl+Space z` | 放大 / 还原当前面板 |
| `Alt+V` / `Alt+S` | `Ctrl+Space v` / `s` | 向右 / 向下分屏 |
| `Alt+W` | `Ctrl+Space x` | 关闭当前面板（有运行中进程时确认，可改为隐藏） |
| `Alt+P` | `Ctrl+Space p` | 跳转到待审批的 Permission 请求 |

**侧边栏导航**（焦点位于侧边栏时）

| 快捷键 | 功能 |
|---|---|
| `Tab` / `Shift+Tab` | 循环切换 `Spaces` / `Agents` / `Groups` 视图 |
| `j` / `k`、`g` / `Shift+G`、`PgUp` / `PgDn` | 移动光标、跳至首/尾、翻页 |
| `Space` / `h` / `l` | 展开 / 折叠树节点（在非 Spaces 视图按 `h` 切回上一视图） |
| `/` | 按当前视图快速检索（跳转 Pane / 查找 Agent / 切换 Group） |
| `n` / `t` / `r` / `x` | 新建（空间/Tab/群组）、新建 Tab、重命名（Groups 编辑主题）、关闭或删除 |
| `a` | 在 `Groups` 视图切换显示已归档群组 |

**其他**

| 快捷键 | 前缀 | 功能 |
|---|---|---|
| `Ctrl+K` / `F1` | `Ctrl+Space :` | 打开统一 Command Palette |
| `Ctrl+P` | `Ctrl+Space o` | Quick Open 文件（只读预览） |
| `Ctrl+Space m` / `e` / `y` | — | 搜索切换项目 / 轮换到上一个或下一个运行中项目 |
| `Ctrl+Space g` | — | 锁定 / 解锁终端按键透传 |
| `Ctrl+Q` | `Ctrl+Space q` | Detach 守护进程（前台模式下退出） |

## Dodo Bot（框架操作助手）

Dodo 已完全移除内置编码 Agent，默认直接打开真实终端，并将所有 Dodo 框架操作能力收敛为一个独立的轻量 **Dodo Bot**：

- **职责边界清晰**：Dodo Bot **只**调用 Dodo 框架工具（Workspace/Tab/Pane 布局、外部 CLI 启动、Orchestration Run/Task/Gate、Group 群聊与 Inbox、只读状态观测），**不**提供任何读写业务源码或任意命令执行工具，非常适合搭配外部 CLI Agent（或后续自建 Rust Agent）使用。
- **两级安全确认**：查询与常规工作台操作直接执行；破坏性操作（`dodo_kill_workspace`、`dodo_kill_pane(force=true)`、`dodo_run_script`、`dodo_run_integrate`、`dodo_gate_resolve`）默认暂停等待确认（TUI 中按 `y`/`n`，CLI 中交互确认或加 `--yes`）。
- **多协议配置**：支持 `openai-chat`、`openai-responses`、`anthropic`、`gemini` 四种流式协议。可在 TUI 的 **Settings → Bot**、配置文件的 `bot` 节点或 `dodo config bot-key set` 中配置。

## 常用命令

```sh
dodo .                                 # 启动工作台（默认打开 Terminal，macOS/Linux 默认守护进程保活）
dodo --no-daemon .                     # 前台运行，不启用守护进程
dodo --list-daemons                    # 查看运行中的守护进程
dodo --kill-daemon .                   # 停止当前目录的守护进程
dodo --doctor                          # 检查工具链与外部 CLI Hook
dodo bot "列出所有面板并向右分屏打开终端"  # 通过 CLI 调用 Dodo Bot 操作框架
dodo bot --read-only "总结当前运行中的任务"
dodo config bot-key set                # 将 Bot API Key 存入 0600 旁路密钥文件
dodo-server --root .                   # 独立启动纯无头后端守护进程（make build-all）
dodo-tui .                             # 独立启动结构化 RPC 前端连接后端（make build-all）
```

## 多项目控制台

在 macOS 或 Linux 的本地工作台点击底栏 **Menu → + Project** 并输入另一个项目的目录（支持同级目录浏览、Tab 补全与即时校验）。侧栏展开时点击**左上角项目下拉按钮**即可切换（附带其他项目的待审批/错误/运行提醒徽标）；侧栏收起时可通过底栏 **Menu → Switch Project**（同样展示跨项目提醒徽标）切换，也可以随时按 `Ctrl+Space m` 搜索、`Ctrl+Space e` / `y` 轮换。每个项目保留自己的 daemon，切换后原项目的终端和 Agent 继续运行。参见[多项目切换](docs/usage.md#多项目切换)。

## Agent 群聊与 Group MCP

<p align="center">
  <img src="docs/images/group-chat.svg" alt="dodo Agent 群聊与成员侧栏" width="860" />
</p>

<p align="center"><sub>左侧 <code>Groups</code> 侧栏、中间 <code>#arch-review</code> 讨论与置顶决策、右侧在线成员 <code>Members</code> 栏</sub></p>

按 `^B M` 打开多 Agent 群聊，使用 `/add` 接入已安装的外部 CLI 或运行中的 Pane：

- **协作与评审**：支持 `parallel`、`sequential` 与 `independent` 三种派发模式，提供 `/council` 与 `/critique` 匿名交叉互评、`/summarize` 按轮汇总、`/decision` 置顶关键决策、`/task` 派生独立 Git Worktree 任务并回传结果。
- **上下文与生命周期**：消息支持 `@file:L1-L2` 代码引用附件（含敏感路径过滤）；成员关闭后保留模型/思考深度/角色配置支持一键重开；提供 `/presets` 群组预设、成员热编辑、`/archive` 归档恢复（侧栏按 `a` 切换）以及时间线分页、搜索与消息操作。
- **内置 Group MCP（`dodo mcp group`）**：零外部依赖的本地 stdio MCP 桥接，暴露 `group_reply`、`group_read`、`group_members`、`group_decisions`、`group_round`、`group_search` 工具。运行时按 `$DODO_PANE_UID` 严格隔离成员身份，并在独立盲审/匿名互评期间自动禁用读工具。通过 `dodo mcp print-config --client claude|codex|gemini|cursor|opencode` 可一键生成客户端配置。

详见[群聊指南](docs/groups.md)、[群聊 Agent 启动选项](docs/group-agents.md)与[Group MCP 桥接](docs/group-mcp.md)。

## 多 Agent 编排

运行 `dodo mux start .`，再用 `dodo worker start --agent codex --task "检查最近一次提交" --json` 派遣独立 Worker。按 `Ctrl+K` 搜索 **Tasks** 查看进度、处理决策或跳转到终端。参见[编排指南](docs/orchestration.md)和[并行审阅示例](.dodo/workflows/review.yaml)。

## 外部 Agent 协作技能与协议

Dodo 提供语言无关的外部 Agent 接入协议（PTY/OSC、`DODO_*` 环境变量、`dodo hook`、`dodo mcp group`、`dodo inbox`、`dodo run/task/worker/gate` 与 Daemon Socket RPC），方便 Claude Code、Codex、Gemini CLI、Pi、OpenCode 以及任意自建外部 Agent（如 Rust Agent）接入。

从 v0.1.2 起，Dodo 将协作 Skill 合并为一个 [`dodo` Skill](.agents/skills/dodo/)。Agent 先读取 `SKILL.md`，再按任务打开 `references/` 中的文档。安装内容取决于[所选发布版本](#快速开始)。

| 模块文档 | 用途 |
|---|---|
| [`SKILL.md`](.agents/skills/dodo/SKILL.md) | 统一总入口、模块路由表、核心约定与受管 Worker 速查 |
| [`references/mux.md`](.agents/skills/dodo/references/mux.md) / [`mux-commands.md`](.agents/skills/dodo/references/mux-commands.md) | 通过 `dodo mux` 控制守护进程、PTY 分屏、Worktree、事件流与交互式 CLI |
| [`references/hooks.md`](.agents/skills/dodo/references/hooks.md) / [`hooks-protocol.md`](.agents/skills/dodo/references/hooks-protocol.md) | 通过 `dodo hook` 安装、校验与管理外部 Agent 生命周期 Hook 与协议细节 |
| [`references/inbox.md`](.agents/skills/dodo/references/inbox.md) / [`inbox-protocol.md`](.agents/skills/dodo/references/inbox-protocol.md) | 通过 `dodo inbox` 在多 Agent / 多 Pane 间异步收发消息与交接任务 |
| [`references/group.md`](.agents/skills/dodo/references/group.md) | 群组回复、显式交接、按轮查看与安全限制 |
| [`references/orchestration.md`](.agents/skills/dodo/references/orchestration.md) | 通过 `dodo run` / `task` / `worker` / `gate` / `workflow` 编排与回报任务 |

## `dodo mux`

`dodo mux`（别名 `dodo mx`）是工作台的命令行接口，适合脚本、CI 与 Agent 之间的协作。

```sh
dodo mux start .                                   # 无界面启动（或复用）项目守护进程
dodo mux ls --json                                 # 列出 Workspace、Tab、Pane 及实时 CWD / 前台进程 / Agent 状态
dodo mux new-tab --agent pi                       # 在新标签页启动已安装 Hook 的 Pi
dodo mux split -x --agent codex                   # 在右侧分屏启动 Codex，改用 -v 向下分屏
dodo mux split -v -k terminal -c ./api --title srv # 垂直分屏并打开终端
dodo mux send -t srv "go test ./..." Enter --wait-idle --capture
dodo mux exec "git status -s"                      # 无状态快速执行（加 --in-pane 可在真实 Shell 中执行）
dodo mux capture -t srv -S 200 -J --last-cmd --json
dodo mux events --json                             # 订阅工作台实时事件
dodo mux new-workspace --worktree fix-auth --kind terminal
dodo mux dump-layout > layout.json && dodo mux apply --new-workspace layout.json
dodo mux attach                                    # 重新附着到交互式 TUI
```

## 架构

dodo 采用**前后端彻底解耦**与**独立可组合二进制**架构，并通过 `python3 scripts/check_arch.py` 强制守护包边界：

```
┌─────────────────────────────────────┐   ┌──────────────────────────────────────┐
│  独立结构化前端 (cmd/dodo-tui)        │   │  轻量 Dodo Bot (internal/bot +       │
│  internal/ui (TUI v2 · tcell)       │   │  internal/llm)                       │
│  └─ internal/client (RPC 客户端)     │   │  └─ 仅依赖 appport / llm / config    │
│     零 core / bot / SQLite 依赖      │   │     严禁访问文件/终端/core/UI        │
└──────────────────┬──────────────────┘   └──────────────────┬───────────────────┘
                   │ internal/appport (纯标准库端口) + daemon RPC / 事件流
┌──────────────────▼─────────────────────────────────────────▼───────────────────┐
│  纯无头后端 (cmd/dodo-server · dodo --daemon-serve --daemon-no-tui)             │
│  internal/server + internal/core: DaemonHost · WorkspaceManager · 布局 · RPC    │
│  零 internal/ui / tcell 依赖，支持多客户端独立焦点、事件重放与断线重连            │
├────────────────────────────────────────────────────────────────────────────────┤
│  agentbackend/external · terminal · review · git · daemon · workspace ·        │
│  group · groupmcp · orchestration · inbox · hostexec · hookrunner · config     │
└────────────────────────────────────────────────────────────────────────────────┘
```

| 组件 | 说明 |
|---|---|
| **`dodo`** | 默认使用 TUI v2 连接无头守护进程，启动默认打开 Terminal 面板，按 `Alt+B` 呼出 Dodo Bot，或用 `dodo bot` 通过 CLI 驱动框架。使用 `--no-daemon` 可在单进程内运行同一界面。 |
| **`dodo-server`** | 纯无头后端守护进程（零 `internal/ui` / `tcell` 依赖），独立提供控制面 RPC、Dodo Bot 服务、事件订阅、会话快照与多 Agent 编排 |
| **`dodo-tui`** | 独立结构化 TUI 前端客户端（零 `internal/core` / `internal/bot` / SQLite 依赖），支持 `--mode structured\|attach`、自动重连与显式 Detach / Shutdown Daemon 语义 |

更多解耦部署、配置优先级与迁移指南见[前后端解耦架构与独立组件](docs/usage.md#前后端解耦架构与独立组件)。

## 配置

配置文件位于系统的用户配置目录下的 `dodo/config.json`（或 `config.jsonc`）：

| 平台 | 路径 |
|---|---|
| macOS | `~/Library/Application Support/dodo/config.json` |
| Linux | `~/.config/dodo/config.json` |
| Windows | `%AppData%\dodo\config.json` |

- 完整示例见 [`config.example.json`](config.example.json)。
- 默认界面为 **TUI v2**，新建工作区/标签页/分屏默认打开 **Terminal**。旧快照里的 `agent` 面板在恢复时会自动降级为 `terminal`。
- Dodo Bot 配置位于顶层 `bot` 节点，API Key 保存在配置文件旁权限为 `0600` 的 `<config>.bot-secret.json` 中，可通过 `dodo config bot-key set` 或 TUI 的 **Settings → Bot** 管理。旧配置中的 `nativeAgent` / `defaultAgent` / `secretBackend` 字段在加载时会被静默忽略（历史 `nativeAgent.hooks` 自动迁移至顶层 `hooks`）。

## 开发

```sh
make build           # 构建一体化 dodo 二进制
make build-all       # 同时构建全部 3 个解耦二进制：dodo、dodo-server、dodo-tui
make lint-arch       # 运行架构边界与文件/接口约束检查（scripts/check_arch.py）
make test            # go test ./...
make check           # scripts/check_arch.py + go test -race ./... + go vet ./...
make build-windows   # 交叉构建 Windows 版本（含版本资源）
```

贡献指南见 [CONTRIBUTING.md](CONTRIBUTING.md)，性能说明见 [docs/performance.md](docs/performance.md)。

## 许可证

本项目基于 [MIT License](LICENSE) 开源。
