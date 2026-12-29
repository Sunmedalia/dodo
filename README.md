<div align="center">

# dodo

多 Agent 并行 · 真实 PTY 终端 · 多文件 Diff 审阅 · Git Worktree 隔离

[![Release](https://img.shields.io/github/v/release/Sunmedalia/dodo?color=2563EB)](https://github.com/Sunmedalia/dodo/releases/latest)
[![Go](https://img.shields.io/badge/Go-1.26.2%2B-E87A48?logo=go&logoColor=white)](go.mod)
[![Platforms](https://img.shields.io/badge/platforms-macOS%20%7C%20Linux%20%7C%20Windows-64748B)](#快速开始)
[![CGO](https://img.shields.io/badge/CGO-free-2E8B57)](#快速开始)

[快速开始](#快速开始) · [核心能力](#核心能力) · [快捷键](#快捷键速查) · [Dodo Bot](#dodo-bot多-bot-与框架操作助手) · [Agent 群聊](#agent-群聊与-group-mcp) · [多项目控制台](#多项目控制台) · [多 Agent 编排](#多-agent-编排) · [外部 Agent 协议](#外部-agent-协作技能与协议) · [`dodo mux`](#dodo-mux) · [配置](#配置) · [使用指南](docs/usage.md)

</div>

---

<p align="center">
  <img src="docs/images/workbench-v2.svg" alt="dodo 工作台" width="860" />
</p>

上图为早期版本（v0.1.11）在 136 × 32 模拟终端渲染的示例界面。[查看更早版本的同一场景](docs/images/workbench-before.svg)

<table>
  <tr>
    <td align="center" width="50%">
      <img src="docs/images/sidebar-agents.svg" alt="Agents 侧栏按状态排序与权限提醒" /><br />
      <sub><strong>Agents 视图</strong>：按待审批 → 运行中 → 空闲排序，顶部与底栏同步提示权限请求</sub>
    </td>
    <td align="center" width="50%">
      <img src="docs/images/menu-unified.svg" alt="统一分组 Menu 菜单与跨项目提醒" /><br />
      <sub><strong>分组 Menu ▴</strong>：<code>PANES / CREATE / WORKBENCH</code> 分组、动态快捷键、恢复隐藏面板与跨项目提醒</sub>
    </td>
  </tr>
</table>

**dodo** 把多个外部 AI CLI Agent、真实终端、多文件代码审阅、Git 工作台与 Git Worktree 收进同一个终端界面。它以 **纯 Go、零 CGO、单二进制** 交付，在 macOS、Linux、Windows 上开箱即用。

## 为什么是 dodo

- **并行而不混乱**：每个 Workspace 都有独立的分支、终端目录与 Diff 基线，多个 Agent 同时工作互不干扰。
- **默认真实终端 + 编排外部 CLI + 多 Bot 体系**：启动默认打开真实 PTY 终端，并行运行 Claude Code、Codex、Gemini CLI、Pi、OpenCode 或其他外部 CLI Agent，并通过 `dodo hook`、`dodo mcp group`、`dodo inbox` 与 `dodo run` 桥接；内置可分屏的 **多 Bot 面板（`PaneBot`）**（`Alt+B` / `^B b` / `dodo bot`），支持纯框架工具调用的 LLM 驱动与隐藏 PTY 复用外部 CLI 的 Harness 驱动，专注编排工作台而不污染用户 Agent 视图。
- **改动可控与完整 Git 工作台**：每一处改动都支持逐 Hunk / 逐文件审阅，并与 Changes、History、Pull Requests、Issues 工作台联动。
- **可脚本化与可远程附着**：`dodo mux` 提供类 tmux 的命令行接口，原生支持跨平台守护进程保活与 `dodo --remote` SSH 远程工作台。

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

在终端面板中可直接运行已安装的 Claude Code、Codex、Gemini CLI、Pi、OpenCode 或任意自建外部 CLI Agent（使用各自的登录和配置），或按 `Alt+B`（非输入态）/ `^B b` 打开 **Dodo Bot** 用自然语言编排工作区、分屏、群聊与任务。

按 `^B Z`（或在 Command Palette `^B :` 中搜索 **Toggle Zen Mode**）进入专注模式，再次执行即可恢复；按 `^B :` 搜索 **Theme: Switch Theme** 可实时预览 48 套主题预设（原版暖色主题为 `dodo-classic`），或按 `^B m` 切换主题模式。

## 核心能力

| 能力 | 说明 |
|---|---|
| **三层工作台、四分区侧栏与无框分屏** | **Workspace → Tab → Pane**（TUI v2 MVU 架构）：无框共享分隔线 BSP 分屏，支持拖拽调宽/换位/停靠、圆角聚焦边框、多客户端独立视口与尺寸协商；左侧 **`Spaces` / `Bots` / `Agents` / `Groups` 四分区侧栏**默认采用堆叠式布局（`stacked`，各分区独立折叠与滚动；低高度终端或配置可切为 `tabs` 标签式），`^B e` 或点击左上角 `◧` 折叠/展开；侧栏收起时底栏（`Menu ▴` 与分支选择器）同步收起以归还垂直空间，关键状态告警（`LOCKED`、`⇄ SYNC`、`⚠ Config error`、`← Back`）迁至顶栏，前缀提示与活跃 Toast 以零重排浮层展示 |
| **统一分组 `Menu ▴` 菜单** | 底栏菜单分为 **`PANES` / `CREATE` / `WORKBENCH`** 三组并动态展示自定义快捷键：包含 `Term` / `Files` / `Diff & Git` / `Inbox` / `Group Chat` / `Settings` / `Dodo Bot` / `Floating Term` / `Run in Popup…` / `Restore Hidden`、`+ Space / Worktree` / `+ Tab` / `Split Right` / `Split Down`，以及 `Quick Open File`、`Switch Agent`、`Tasks & Runs`、`Scripts & Ports`、`Worktrees & Ports`、`Todos & Attention`、`Notifications`、`Diagnostics`、`Session Restore`、`Switch Project…`、`Theme Picker…`、`Zen Mode`、`Terminal Lock`、`Commands`、`Help`、`Detach`、`Quit dodo` |
| **隐藏保活** | 按 `^B I`（或面板右键 **Hide (Keep Alive)**）只是**隐藏**：终端进程、滚动与选中状态全部保留，按 `^B R` 或侧栏点击即可原位恢复；只有 `^B x`（或面板 `×`）才真正关闭并在进程运行中时确认 |
| **自定义前缀与无冲突快捷键** | 默认采用 tmux 风格 `^B`（`Ctrl+B`）前缀 + 少量无冲突直达键（`Alt+1..9`、`Ctrl+P`、`Alt+Space`、非输入态 `Alt+B`）；支持在配置 `keybindings` 中自定义全局前缀键（如 `{"prefix": "ctrl+a"}`）、Ghostty 风格键位序列与 `unbind` |
| **多 Bot 与独立 `PaneBot` 面板** | 侧栏 `Bots` 分区支持创建/管理多套独立 Bot Profile；按 `Alt+B`（非输入态）/ `^B b` 打开可分屏的 **`PaneBot`（`kind: "bot"`）** 聊天面板（Markdown 渲染、操作确认卡片、斜杠命令）；支持 **`llm` 驱动**（48 个 Dodo 框架工具，严禁读写源码或执行任意 Shell）与 **`harness` 驱动**（在隐藏隔离 PTY 中复用外部 CLI）；提供 `bypass`（默认）/ `confirm` / `read-only` 三档权限模式与严格 Bot/Agent 隔离 |
| **真实 PTY 终端** | 60fps 增量渲染，稳定处理宽字符换行与分段输入；支持多终端子标签页（`^B T` / `<` / `>` / `X` / `^R`）、同步输入广播（`^B *`）、后端 Copy Mode 与全文搜索（`^B [` / `^B /`）、OSC 133 提示符跳转、Quick Hints（`^B y`）、OSC 8 链接、悬浮终端/命令弹窗（`^B u` / `^B U` / `Alt+Space`）与终端按键锁（`^B G`） |
| **外部 CLI 桥接与 Inbox** | 在 PTY 终端中并行运行 Claude Code、Codex、Gemini CLI、Cursor、AGY、Pi、OpenCode、Droid、Copilot、Aider 等外部 CLI；通过 `dodo hook`（原生支持 `claude` / `gemini` / `codex` / `cursor` / `agy` / `pi` / `opencode` 及通用 Hook）与 `dodo inbox` 实现实时状态同步、权限审批提醒、隔离投递与跨 Harness 交接 |
| **Agent 群聊与 Group MCP** | 按 `^B M` 加入或创建讨论，支持 `parallel` / `sequential` / `independent` 三种派发模式、`/council` 与 `/critique` 匿名交叉互评、`/summarize`、`/decision` 置顶决策、`/task` Worktree 结果回传、`GroupDispatchLive` 实时流式卡片与 Loop Guard、Members Rail 成员侧栏、`@file:L1-L2` 代码引用以及内置 **`dodo mcp group`**。参见[群聊指南](docs/groups.md)与[Group MCP 桥接](docs/group-mcp.md) |
| **多 Agent 任务编排与运维面板** | `dodo run` / `task` / `worker` / `gate` / `workflow` 支持持久化 Run、任务 DAG 依赖、决策门、Worktree 集成以及定时/CI 工作流；TUI 内置 `Tasks & Runs`（`^B O`）、`Scripts & Ports`（`^B B`）、`Worktrees & Ports`、`Todos & Attention`（`^B Y`，跨项目聚合）与 `Diagnostics`（`^B D`） |
| **多文件 Diff 审阅与完整 Git 工作台** | 按 `^B g` 打开 5 标签页工作台（`1` Review、`2` Changes 暂存/提交/Stash、`3` History 历史与分支、`4` Pull Requests、`5` Issues）及 11 个全局 `git.*` 命令面板动作；支持逐 Hunk（`a`/`r`）或逐文件（`A`/`R`）审阅、Unified/Side-by-Side（`v`）、软换行（`w`）与队列过滤 |
| **Files 文件浏览器与只读预览** | 按 `^B f` 或 `Ctrl+P` 浏览文件树、全文搜索、Markdown 渲染/源码切换与语法高亮；`v` 选行后按 `y` 复制，或按 `Enter` / `@` 将 `@path:L1-L2` 发送至当前工作区的群聊或外部 Agent 终端（无活跃目标时自动复制） |
| **Git Worktree 隔离** | `^B W` 一键创建共享目录或独立 Git Worktree 的 Workspace，支持自动复制 `.env` 等文件与 `setup` / `teardown` 生命周期脚本 |
| **跨平台守护进程、SSH 远程与 `dodo mux`** | macOS / Linux / Windows（原生命名管道）均支持后台守护进程保活；支持 `dodo --remote user@host[:port] [remote-dir]` SSH 附着远程工作台与断线自动重连；`dodo mux` 提供类 tmux 的命令行自动化接口 |
| **主题与外观** | 内置 **48 套** 主题预设（含 [Dodo Dark、Mint、Iris、Frost](docs/images/themes.png)、`dodo-classic`、`dodo-paper`、Tokyo Night、Catppuccin、Dracula、Nord、Kanagawa、Rose Pine、Gruvbox、GitHub Light 等），支持 `auto`（OSC 2031 终端暗亮自动适配）、透明背景、`high-contrast`、自定义配色及 `activityIcons`（`auto` / `nerd` / `unicode` / `ascii`） |

## 快捷键速查

默认采用 tmux 风格 **`^B`（`Ctrl+B`）** 前缀加按键，外加少量无冲突全局直达键；所有快捷键在任何面板（包括终端 PTY 与输入编辑器）中均生效。可在配置 `keybindings` 中修改前缀（如 `{"prefix": "ctrl+a"}`）或覆盖任意按键，按 `^B ?` 查看当前生效的快捷键速查表，按 `^B ^B` 向终端发送字面量 `Ctrl+B`。

**Workspace 与 Tab**

| 快捷键 | 说明 |
|---|---|
| `Alt+1..9` | 切换到第 1–9 个 Workspace |
| `^B w` / `^B W` / `^B $` | 切换 / 新建（共享目录或 Git Worktree）/ 重命名 Workspace |
| `^B c` / `^B ,` / `^B &` | 新建 / 重命名 / 关闭当前 Tab（有运行中进程时确认） |
| `^B n` / `^B p` / `^B 1..9` | 下一个 / 上一个 / 跳转到第 1–9 个 Tab |
| `^B e` / `^B 0` | 折叠或展开侧栏（联动显隐底栏） / 聚焦侧边栏 |

**分屏与面板**

| 快捷键 | 说明 |
|---|---|
| `^B %` 或 `^B v` / `^B "` 或 `^B s` | 向右 / 向下分屏（Terminal） |
| `^B h/j/k/l` 或 `^B 方向键` | 向左 / 下 / 上 / 右切换面板焦点 |
| `^B H/J/K/L` | 向左 / 下 / 上 / 右调整分屏大小 |
| `^B o` / `^B ;` / `^B N` | 下一个 / 上一个 / 模糊跳转面板 |
| `^B {` / `^B }` / `^B Space` / `^B =` | 与前/后面板换位 / 轮换预设布局 / 均分比例 |
| `^B z` / `^B I` / `^B R` | 放大或还原 / 隐藏保活 / 恢复隐藏面板 |
| `^B x` / `^B r` / `^B !` | 关闭当前面板 / 重命名面板 / 拆出为独立 Tab |
| `^B t` / `^B f` / `^B g` | 打开或聚焦 Terminal / Files / Diff & Git 工作台 |
| `^B i` / `^B M` / `^B C` | 打开或切换 Inbox / Agent 群聊 / Settings |
| `Alt+B`（非输入态）/ `^B b` | 打开或聚焦 Dodo Bot 聊天面板（`PaneBot`） |
| `^B u` 或 `Alt+Space` / `^B U` | 开关悬浮终端 / 在悬浮终端运行命令 |
| `^B A` / `^B P` / `^B -` | 切换外部 Agent / 跳转到待审批请求 / 返回跳转前面板 |
| `^B T` / `^B <` / `^B >` / `^B X` / `^B ^R` | 新建 / 上一个 / 下一个 / 关闭 / 重启终端子标签页 |
| `^B [` / `^B /` / `^B y` / `^B *` | 终端 Copy Mode / 搜索 / Quick Hints / 开关同步输入广播 |

**侧边栏导航**（`^B 0` 聚焦侧边栏后）

| 快捷键 | 功能 |
|---|---|
| `Tab` / `Shift+Tab` | 循环切换 `Spaces` / `Bots` / `Agents` / `Groups` 视图 |
| `j` / `k`、`g` / `Shift+G`、`PgUp` / `PgDn` | 移动光标（堆叠布局下可跨分区移动）、跳至首/尾、翻页 |
| `Space` / `h` / `l` / `p` | 展开或折叠树节点 / 切换 Spaces 中显示 Pane |
| `/` / `Enter` | 模糊跳转或切换 / 激活或打开选中项 |
| `n` / `t` / `r` / `x` | 新建（空间 / Bot / Agent / 群组）、新建 Tab、重命名、关闭或删除 |
| `a` | 在 `Groups` 视图切换显示已归档群组 |

**工作台与全局**

| 快捷键 | 功能 |
|---|---|
| `^B :` / `^B ^K` / `^B ^P` | 打开统一 Command Palette |
| `Ctrl+P` / `^B F` | Quick Open 文件（只读预览） |
| `^B E` / `^B (` / `^B )` | 搜索切换项目 / 切换到上一个或下一个项目 |
| `^B O` / `^B B` / `^B Y` / `^B D` | 打开 Tasks & Runs / Scripts & Ports / Todos & Attention / Diagnostics |
| `^B G` / `^B Z` | 锁定或解锁终端按键透传 / 切换 Zen 专注模式 |
| `^B m` / `^B ?` | 轮换主题模式 / 打开快捷键帮助 |
| `^B d` / `^B Q` | Detach 守护进程（前台模式下退出）/ 退出与关闭守护进程弹窗 |

## Dodo Bot（多 Bot 与框架操作助手）

Dodo 已完全移除内置编码 Agent，默认直接打开真实终端，并将工作台操作能力升级为支持多 Profile 与独立面板的 **Dodo Bot**：

- **多 Bot 配置与独立 `PaneBot` 面板**：在侧栏 `Bots` 分区可创建、编辑、切换与删除多个 Bot Profile（各自独立的模型/驱动、权限模式与 `0600` 旁路密钥）。按 `Alt+B`（非输入态）/ `^B b` 或从侧栏打开 **`PaneBot`（`kind: "bot"`）**，支持分屏排布、Markdown 回复渲染、交互式确认卡片（按 `y`/`n` 或点击按钮）与斜杠命令（`/mode [bypass|confirm|read-only]`、`/terminal`、`/restart`、`/clear`、`/bot <id>`、`/config`、`/help`）。
- **双驱动模式（`llm` & `harness`）**：
  - **`llm` 驱动（默认）**：基于 `internal/llm`（支持 `openai-chat`、`openai-responses`、`anthropic`、`gemini` 四种流式协议与免密本地 loopback 代理），严格限定为 **48 个 Dodo 框架工具**（含工作区/分屏、`dodo_prompt_pane` / `dodo_exec_pane` / `dodo_wait_pane`、Orchestration、Group、Inbox 与只读观测），**不**提供任何读写业务源码或执行任意宿主机 Shell 的工具。
  - **`harness` 驱动**：直接复用本机已安装的外部 CLI（`claude`、`codex`、`gemini`、`agy`、`opencode`、`pi`、`cursor`、`droid`、`copilot`、`aider` 等）在隐藏隔离 PTY 中运行，并通过 `$DODO_CLI` 操作工作台；在 `PaneBot` 中输入 `/terminal` 或在侧栏右键可随时显隐其后台 PTY。
- **三档权限模式与严格隔离**：
  - `bypass`（**默认**）：直接执行框架操作。**升级前请检查：未显式设置权限的 Bot 默认使用 `bypass`**；若希望高风险操作先确认，可在配置中设置 `"bot": {"permissionMode": "confirm"}`（旧配置 `confirmDestructive: true` 仍自动启用确认）。
  - `confirm`：高风险框架操作（`dodo_kill_workspace`、`dodo_kill_pane`、`dodo_send_keys`、`dodo_prompt_pane`、`dodo_exec_pane`、`dodo_run_script`、`dodo_run_integrate`、`dodo_gate_resolve`、`dodo_group_remove_member(closePane=true)`）默认暂停等待 TUI/CLI 确认，且并行会话的确认状态相互独立。
  - `read-only`：仅开放只读观测工具；`harness` 驱动在无法安全配置为只读权限时会中止启动。
  - 自动绑定自身 `PaneBot` 以拦截自我发键或自我关闭；`PaneBot` 及其隐藏后台 PTY 与用户 `Agents` 列表、权限提醒计数、群聊及无目标 Hook/Inbox 严格隔离。
- **CLI 管理**：支持 `dodo bot --list`、`--bot <id>`、`--mode bypass|confirm|read-only`、`--read-only`、`--yes`、`--restart`、`--status`、`--clear`、`--cancel` 与 `--json`。

## 常用命令

```sh
dodo .                                           # 启动工作台（默认打开 Terminal，后台守护进程保活）
dodo --no-daemon .                               # 前台运行，不启用守护进程（别名 --standalone）
dodo --remote user@host [remote-dir]             # 通过 SSH 附着远程项目守护进程
dodo --list-daemons                              # 查看运行中的守护进程
dodo --kill-daemon .                             # 停止当前目录的守护进程（或 --kill-all-daemons）
dodo --doctor                                    # 检查工具链、外部 CLI Hook 与 Dodo Bot 状态
dodo bot --list                                  # 列出已配置的 Bot Profile 与运行状态
dodo bot "列出所有面板并向右分屏打开终端"          # 通过 CLI 调用默认 Bot 操作框架
dodo bot --bot claude-ops --mode confirm "关闭工作区 w2"
dodo bot --read-only "总结当前运行中的任务与监听端口"
dodo config bot-key set                          # 将默认 Bot API Key 存入 0600 旁路密钥文件
dodo config validate && dodo config effective    # 校验并查看分层生效配置（敏感字段自动脱敏）
dodo-server --root .                             # 独立启动纯无头后端守护进程（make build-all）
dodo-tui .                                       # 独立启动结构化 RPC 前端连接后端（make build-all）
```

## 多项目控制台

在本地工作台点击**左上角项目下拉按钮**即可选择 **Open Project…** 打开其他项目目录（支持同级目录浏览、Tab 补全与即时校验）或 **Switch Project…** 快速切换，并实时显示其他项目的待审批/错误/运行/完成提醒徽标。侧栏收起时可通过底栏 **Menu → Switch Project…** 或随时按 `^B E` 搜索切换，按 `^B (` / `^B )` 在运行中项目间轮换，按 `^B Y`（**Todos & Attention**）跨项目聚合查看审批与任务待办。每个项目保留独立的后台守护进程（macOS 上自动规范化大小写路径避免重复启动），切换后原项目的终端、Bot 与 Agent 继续运行。参见[多项目切换](docs/usage.md#多项目切换)。

## Agent 群聊与 Group MCP

<p align="center">
  <img src="docs/images/group-chat.svg" alt="dodo Agent 群聊与成员侧栏" width="860" />
</p>

<p align="center"><sub>左侧 <code>Groups</code> 侧栏、中间 <code>#arch-review</code> 讨论与置顶决策、右侧在线成员 <code>Members</code> 栏</sub></p>

按 `^B M` 打开多 Agent 群聊，使用 `/add` 接入已安装的外部 CLI 或运行中的 Pane：

- **协作与实时评审**：支持 `parallel`、`sequential` 与 `independent` 三种派发模式，提供 `/council` 与 `/critique` 匿名交叉互评、`/summarize` 按轮汇总、`/decision` 置顶关键决策、`/task` 派生独立 Git Worktree 任务并回传结果；支持 `GroupDispatchLive` 实时流式卡片（思考尾窗、工具摘要、流式 Markdown、权限审批与行内停止）以及 Loop Guard 暂停与继续轮次控制。
- **上下文与生命周期**：消息支持 `@file:L1-L2` 代码引用附件（含敏感路径过滤）；统一 Members Rail 成员侧栏支持热编辑与一键隐藏成员窗格，成员关闭后保留模型/思考深度/角色配置支持一键重开；提供 `/presets` 群组预设、`/archive` 归档恢复（侧栏按 `a` 切换）以及时间线向上分页、搜索与消息操作。
- **内置 Group MCP（`dodo mcp group`）**：零外部依赖的本地 stdio MCP 桥接，暴露 `group_reply`、`group_read`、`group_members`、`group_decisions`、`group_round`、`group_search` 工具。运行时按 `$DODO_PANE_UID` 严格隔离成员身份，并在独立盲审/匿名互评期间自动禁用读工具。通过 `dodo mcp print-config --client claude|codex|gemini|cursor|opencode` 可一键生成客户端配置。

详见[群聊指南](docs/groups.md)、[群聊 Agent 启动选项](docs/group-agents.md)与[Group MCP 桥接](docs/group-mcp.md)。

## 多 Agent 编排

运行 `dodo mux start .`，再用 `dodo worker start --agent codex --task "检查最近一次提交" --json` 派遣独立 Worker。按 `^B O`（或在 Command Palette `^B :` 搜索 **Orchestration Runs & Tasks**）查看进度、处理决策门或跳转到终端。参见[编排指南](docs/orchestration.md)和[并行审阅示例](.dodo/workflows/review.yaml)。

## 外部 Agent 协作技能与协议

Dodo 提供语言无关的外部 Agent 接入协议（PTY/OSC、`DODO_*` 环境变量、`dodo hook`、`dodo mcp group`、`dodo inbox`、`dodo run/task/worker/gate` 与 Daemon Socket RPC），方便 Claude Code、Codex、Gemini CLI、Pi、OpenCode 以及任意自建外部 Agent 接入。

项目内提供 [`dodo` Skill](.agents/skills/dodo/) 作为 CLI 控制与编排总入口，以及 [`dodo-groups` Skill](.agents/skills/dodo-groups/) 专门指导群聊协作。Agent 先读取 `SKILL.md`，再按任务打开 `references/` 中的文档。安装内容取决于[所选发布版本](#快速开始)。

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
dodo mux prompt -t w1:t1:p1 --wait --timeout 5m "检查测试失败原因"
dodo mux send -t srv "go test ./..." Enter --wait-idle --capture
dodo mux exec "git status -s"                      # 无状态快速执行（加 --in-pane 可在真实 Shell 中执行）
dodo mux capture -t srv -S 200 -J --last-cmd --json
dodo mux events --json                             # 订阅工作台实时事件
dodo mux new-workspace --worktree fix-auth --kind terminal
dodo mux dump-layout > layout.json && dodo mux apply --new-workspace layout.json
dodo mux attach                                    # 重新附着到交互式 TUI
```

## 架构

dodo 采用**前后端彻底解耦**与**独立可组合二进制**架构，并通过 `python3 scripts/check_arch.py` 与 `cmd/archcheck` 强制守护包边界与单文件/接口体积上限：

```
┌─────────────────────────────────────┐   ┌──────────────────────────────────────┐
│  独立结构化前端 (cmd/dodo-tui)        │   │  多 Bot 引擎 (internal/bot +         │
│  internal/ui (TUI v2 · tcell · MVU) │   │  internal/llm)                       │
│  └─ panes/{terminal,bot,files,      │   │  └─ Bot Manager · LLM & Harness 驱动 │
│     review,group,inbox,config}      │   │     仅依赖 appport / llm / config    │
│  └─ internal/client (RPC 客户端)     │   │     严禁直接访问项目文件/core/UI      │
└──────────────────┬──────────────────┘   └──────────────────┬───────────────────┘
                   │ internal/appport (纯标准库端口) + daemon RPC / 事件流
┌──────────────────▼─────────────────────────────────────────▼───────────────────┐
│  纯无头后端 (cmd/dodo-server · dodo --daemon-serve --daemon-no-tui)             │
│  internal/server + internal/core (严格 DAG 子包化: termctrl/grouporch/orchsvc…) │
│  零 internal/ui / tcell 依赖，支持多客户端独立视口、事件重放与断线重连            │
├────────────────────────────────────────────────────────────────────────────────┤
│  agentbackend/external · terminal · review · git · daemon · workspace ·        │
│  group · groupmcp · orchestration · inbox · hostexec · hookrunner · config     │
└────────────────────────────────────────────────────────────────────────────────┘
```

| 组件 | 说明 |
|---|---|
| **`dodo`** | 默认使用 TUI v2 连接无头守护进程，启动默认打开 Terminal 面板，按 `Alt+B` / `^B b` 打开 `PaneBot`，或用 `dodo bot` 通过 CLI 驱动框架。使用 `--no-daemon`（或 `--standalone`）可在单进程内运行同一界面。 |
| **`dodo-server`** | 纯无头后端守护进程（零 `internal/ui` / `tcell` 依赖），独立提供控制面 RPC、多 Bot 会话服务、事件订阅、会话快照与多 Agent 编排 |
| **`dodo-tui`** | 独立结构化 TUI 前端客户端（零 `internal/core` / `internal/bot` / SQLite 依赖），支持 `--mode structured\|attach`、本地/SSH 自动重连与显式 Detach / Shutdown Daemon 语义 |

更多解耦部署、配置优先级与迁移指南见[前后端解耦架构与独立组件](docs/usage.md#前后端解耦架构与独立组件)。

## 配置

配置文件位于系统的用户配置目录下的 `dodo/config.json`（或 `config.jsonc`），支持**全局配置 + 项目级 `.dodo/config.json`（受文件夹信任校验保护）+ 环境变量 + CLI 参数**分层合并：

| 平台 | 路径 |
|---|---|
| macOS | `~/Library/Application Support/dodo/config.json` |
| Linux | `~/.config/dodo/config.json` |
| Windows | `%AppData%\dodo\config.json` |

- 完整示例见 [`config.example.json`](config.example.json)，也可通过 `dodo config schema --write --link` 生成 JSON Schema 启用编辑器补全，或用 `dodo config validate` / `effective` / `reload` 校验与热加载配置。
- 默认界面为 **TUI v2**，新建工作区/标签页/分屏默认打开 **Terminal**。旧快照里的 `agent` 面板在恢复时会自动降级为 `terminal`。
- **多 Bot 配置**：默认 Bot 位于顶层 `bot` 节点，额外命名 Bot Profile 位于 `bots` 数组，支持 `driver`（`"llm"` | `"harness"`）与 `permissionMode`（默认 `"bypass"`，可选 `"confirm"` / `"read-only"`）。API Key 保存在配置文件旁权限为 `0600` 的 `<config>.bot-secret.json` 中（默认 Bot 可用 `dodo config bot-key set|status|delete` 管理，多 Bot 密钥可在 TUI 的 `Bots` 分区或 **Settings → Bot** 配置）。
- **界面与协作配置**：支持 `sidebarLayout`（`"stacked"` 默认堆叠 | `"tabs"` 标签式）、`keybindings`（自定义 `prefix` 与 Ghostty 风格键位序列）、`theme`（48 套预设 / `"auto"` / `"transparent"`）、`worktree`、`scripts`、`groupPresets` 与 `hooks`。旧配置中的 `nativeAgent` / `defaultAgent` / `secretBackend` 字段在加载时会被静默忽略（历史 `nativeAgent.hooks` 自动迁移至顶层 `hooks`）。

## 开发

```sh
make build                # 构建一体化 dodo 二进制
make build-all            # 同时构建全部 3 个解耦二进制：dodo、dodo-server、dodo-tui
make lint-arch            # 运行架构边界与文件/接口约束检查（scripts/check_arch.py）
make test                 # go test ./...
make check                # scripts/check_arch.py + go test -race ./... + go vet ./...
make bench                # 运行 review / search / bot 性能基准测试
make soak                 # 运行多项目 / 多 PTY 并发稳定性压测
make test-upgrade-compat  # 运行跨版本快照与 RPC 升级兼容性测试
make build-windows        # 交叉构建 Windows 版本（含版本资源）
```

贡献指南见 [CONTRIBUTING.md](CONTRIBUTING.md)，性能说明见 [docs/performance.md](docs/performance.md)。

## 许可证

本项目基于 [MIT License](LICENSE) 开源。
