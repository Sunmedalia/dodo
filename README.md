<div align="center">

# dodo

多 Agent 并行 · 真实 PTY 终端 · 多文件 Diff 审阅 · Git Worktree 隔离

[![Release](https://img.shields.io/github/v/release/Sunmedalia/dodo?color=2563EB)](https://github.com/Sunmedalia/dodo/releases/latest)
[![Go](https://img.shields.io/badge/Go-1.26.2%2B-E87A48?logo=go&logoColor=white)](go.mod)
[![Platforms](https://img.shields.io/badge/platforms-macOS%20%7C%20Linux%20%7C%20Windows-64748B)](#快速开始)
[![CGO](https://img.shields.io/badge/CGO-free-2E8B57)](#快速开始)

[快速开始](#快速开始) · [核心能力](#核心能力) · [快捷键](#快捷键速查) · [Agent](#原生-agent) · [多 Agent 编排](#多-agent-编排) · [Agent Skills](#agent-skills) · [`dodo mux`](#dodo-mux) · [配置](#配置) · [使用指南](docs/usage.md)

</div>

---

<p align="center">
  <img src="docs/images/workbench-v2.svg" alt="dodo 工作台" width="860" />
</p>

上图为 136 × 32 模拟终端渲染的示例会话。[查看改版前的同一场景](docs/images/workbench-before.svg)

**dodo** 把多个 AI Agent、真实终端、代码改动审阅与 Git Worktree 收进同一个终端界面。它以 **纯 Go、零 CGO、单二进制** 交付，在 macOS、Linux、Windows 上开箱即用。

## 为什么是 dodo

- **并行而不混乱**：每个 Workspace 都有独立的分支、终端目录与 Diff 基线，多个 Agent 同时工作互不干扰。
- **自带 Agent，也能编排外部 CLI**：内置 `dodo` Agent，同时可在真实 PTY 终端中并行运行 Claude Code、Codex、Gemini CLI 等外部 Agent 并通过 `dodo hook` 桥接实时状态与审阅体验。
- **改动可控**：每一处 Agent 或 Git 改动都经过逐 Hunk / 逐文件的审阅，接受或拒绝由你决定。
- **可脚本化**：`dodo mux` 提供类 tmux 的命令行接口，方便自动化与 Agent 之间的协作。

## 快速开始

### 一键安装（macOS / Linux）

```sh
curl -fsSL https://raw.githubusercontent.com/Sunmedalia/dodo/main/install.sh | sh
```

安装脚本会检测系统（`darwin` / `linux`）和架构（`amd64` / `arm64`），默认从 [GitHub Releases](https://github.com/Sunmedalia/dodo/releases/latest) 获取最新版本，按 `SHA256SUMS` 校验压缩包后将程序安装到 `~/.local/bin/dodo`。

在交互式终端中，脚本会在下载前询问尚未指定的选项。直接回车表示同意。非交互环境、CI 或使用 `-y` 时，未指定的选项默认开启。

- **配置 PATH**。若安装目录已在 `PATH` 中，脚本会跳过询问和写入。否则可选择更新当前 Shell（`zsh` / `bash` / `fish` / `sh`）的配置文件。
- **安装 Agent Skills**。脚本从**所选版本**的源码包中安装到 `~/.agents/skills`。检测到 `~/.claude` 目录或 `claude` 命令时，也会安装到 `~/.claude/skills`。选择跳过后不会下载源码包。

从 v0.1.1 升级到 v0.1.2 或更高版本并安装[统一 Skill](#agent-skills) 时，脚本会将旧的 `dodo-mux`、`dodo-hooks`、`dodo-inbox` 和 `dodo-orchestration` Skill 移到目标目录下的 `.dodo-backup.*` 备份目录。同名 Skill 内容有变化时也会先备份再替换。

常用可选参数与环境变量：

```sh
# 非交互安装（直接采用默认选项：配置 PATH + 安装对应版本的 Skills）
curl -fsSL https://raw.githubusercontent.com/Sunmedalia/dodo/main/install.sh | sh -s -- -y

# 指定版本或安装目录
curl -fsSL https://raw.githubusercontent.com/Sunmedalia/dodo/main/install.sh | sh -s -- --version v0.1.3 --bin-dir "$HOME/bin"

# 跳过 Skill 安装并保留 Shell 配置（亦可用 --install-skills / --modify-path 显式开启）
curl -fsSL https://raw.githubusercontent.com/Sunmedalia/dodo/main/install.sh | sh -s -- --skip-skills --no-modify-path

# 通过环境变量控制（DODO_MODIFY_PATH=0/1、DODO_INSTALL_SKILLS=0/1、DODO_YES=1）
curl -fsSL https://raw.githubusercontent.com/Sunmedalia/dodo/main/install.sh | DODO_MODIFY_PATH=0 DODO_INSTALL_SKILLS=1 sh

# 自定义 Skill 目标目录（覆盖默认目录，可重复指定，仍遵循 --skip-skills）
curl -fsSL https://raw.githubusercontent.com/Sunmedalia/dodo/main/install.sh | sh -s -- --skills-dir "$HOME/.agents/skills" --skills-dir "$HOME/.claude/skills"
```

安装完成后重新打开终端（或 `source` 脚本提示的配置文件），运行 `dodo .` 即可在当前目录启动工作台。

### Windows 预编译包

从 [GitHub Releases](https://github.com/Sunmedalia/dodo/releases/latest) 下载 `dodo_<version>_windows_amd64.zip`，解压后将 `dodo.exe` 所在目录加入系统 `PATH`。

### 从源码构建

需要 **Go 1.26.2+**：

```sh
git clone https://github.com/Sunmedalia/dodo.git && cd dodo
make build
./dodo .                 # 在当前目录启动工作台
```

也可以使用 `go install ./cmd/dodo` 安装到 Go bin 目录。建议使用支持 UTF-8、鼠标与真彩色的终端。

首次打开空白 Agent 面板，用 `↑/↓` 选择已安装的 Claude Code、Codex、Gemini CLI 或 Terminal，按 `Enter` 在新 Tab 中启动。也可以直接输入，使用内置 Agent。外部 CLI 使用各自的登录和配置。

按 `Ctrl+K` 搜索 **Toggle Zen Mode** 进入专注模式，再次执行即可恢复。原版暖色主题可以在 **Switch Theme** 中选择 `dodo-classic`。

## 核心能力

| 能力 | 说明 |
|---|---|
| **三层工作台与拖拽分屏** | **Workspace → Tab → Pane**：左侧支持 **Spaces / Agents** 双视图侧栏（`Ctrl+B` 折叠）与跨工作区 **Jump to Agent**；支持鼠标拖拽面板与 Tab 实时预览停靠/分屏，底层保留完整 BSP 布局 |
| **隐藏保活** | 再按一次面板快捷键只是**隐藏**：终端进程、滚动与选中状态全部保留，再按原位恢复；只有 `Alt+W` 或面板 `×` 才真正关闭 |
| **统一快捷键** | Modal → 全局 `Alt+…` → 面板局部键三层路由，所有面板零冲突；`Ctrl+Space` 作为 tmux 风格前缀兜底 |
| **内置 `dodo` Agent** | 纯 Go Agent Harness，支持 Anthropic / OpenAI / Gemini / DeepSeek / Ollama，内联权限审批、`@file` 与 `/cmd` 补全、检查点回滚、多轮工具调用实时进度与 `CTX`/`CACHE` 状态栏 |
| **外部 CLI 桥接与 Inbox** | 在 PTY 终端中运行 Claude Code、Codex、Gemini CLI、Cursor、AGY、Pi、OpenCode 等，通过 `dodo hook` 与 `dodo inbox` 实时同步状态、隔离投递、权限提醒与跨 Harness 协作 |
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
| `Alt+A` | `Ctrl+Space a` | 聚焦 Agent 主面板 |
| `Alt+T` | `Ctrl+Space t` | 打开 / 聚焦 / 隐藏 Terminal 副面板 |
| `Alt+D` | `Ctrl+Space d` | 打开 / 聚焦 / 隐藏 Diff 审阅面板 |
| `Alt+F` | `Ctrl+Space f` | 打开 / 聚焦 / 隐藏 Files 只读预览 |
| `Alt+h/j/k/l` | `Ctrl+Space h/j/k/l` | 在可见面板与侧栏之间切换焦点 |
| `Alt+Z` | `Ctrl+Space z` | 放大 / 还原当前面板 |
| `Alt+V` / `Alt+S` | `Ctrl+Space v` / `s` | 向右 / 向下分屏 |
| `Alt+W` | `Ctrl+Space x` | 关闭当前面板（有运行中进程时确认，可改为隐藏） |
| `Alt+P` | `Ctrl+Space p` | 跳转到待审批的 Permission 请求 |

**其他**

| 快捷键 | 前缀 | 功能 |
|---|---|---|
| `Ctrl+K` / `F1` | `Ctrl+Space :` | 打开统一 Command Palette |
| `Ctrl+P` | `Ctrl+Space o` | Quick Open 文件（只读预览） |
| `Ctrl+Q` | `Ctrl+Space q` | Detach 守护进程（前台模式下退出） |

## 原生 Agent

内置 `dodo` Agent 面向日常开发的完整循环：读代码、改代码、跑验证、等待审批。

- **随时调整**：执行中按 `Enter` 修改当前任务，尚未启动的工具会被跳过；`Ctrl+G` 把消息排到当前任务结束后执行；`Ctrl+C` 中断任务，未送达的消息回到输入框。
- **思考链与推理强度**：`/effort [off|low|medium|high|max]` 设置推理强度；`/thinking [stream_collapse|expanded|collapsed|hidden]` 设置展示方式；`Ctrl+O` 一键展开或折叠最近的思考块。
- **引用文件**：输入 `@main.go:L10-L30` 或 `@"my file.go":L12`。每条消息最多 8 个引用、每个最多 300 行、正文总预算 32 KiB，并受路径与敏感文件策略约束。
- **模式**：`Tab` 循环切换 `auto` / `plan` / `ask` / `bypass`。`auto` 模式只对高危命令弹出审批，其余低风险命令直接执行；`bypass` 模式在工作区内自动放行读写与命令，本地系统临时目录（含 Unix 的 `/tmp`）也免审核，其他跨工作区操作仍需单次审核。
- **模型与配置**。输入 `/config` 打开设置，选择 **Providers → Add Provider**，填写名称、API 协议、Base URL 和密钥。保存后可手动输入模型 ID，或按 `f` 获取远程列表，勾选后选择 **Save Selected**。使用 `/model` 切换模型并保留会话。
- **验证提醒**：编辑文件后若未检测到后续的测试、构建或静态检查，工作台会提醒模型一次。

## 常用命令

```sh
dodo .                                 # 启动工作台（macOS/Linux 默认由守护进程保活）
dodo --no-daemon .                     # 前台运行，不启用守护进程
dodo --list-daemons                    # 查看运行中的守护进程
dodo --kill-daemon .                   # 停止当前目录的守护进程
dodo --doctor                          # 检查工具链与内置 dodo Agent
dodo --agent-run "explain main.go"     # 无头运行内置 dodo
```

## 多 Agent 编排

运行 `dodo mux start .`，再用 `dodo worker start --agent codex --task "检查最近一次提交" --json` 派遣独立 Worker。按 `Ctrl+K` 搜索 **Tasks** 查看进度、处理决策或跳转到终端。参见[编排指南](docs/orchestration.md)和[并行审阅示例](.dodo/workflows/review.yaml)。

## Agent Skills

从 v0.1.2 起，Dodo 将四个协作 Skill 合并为一个 [`dodo` Skill](.agents/skills/dodo/)。Agent 先读取 `SKILL.md`，再按任务打开 `references/` 中的文档。安装内容取决于[所选发布版本](#快速开始)。

| 模块文档 | 用途 |
|---|---|
| [`SKILL.md`](.agents/skills/dodo/SKILL.md) | 统一总入口、模块路由表、核心约定与受管 Worker 速查 |
| [`references/mux.md`](.agents/skills/dodo/references/mux.md) / [`mux-commands.md`](.agents/skills/dodo/references/mux-commands.md) | 通过 `dodo mux` 控制守护进程、PTY 分屏、Worktree、事件流、交互式 CLI 与无头 `--agent-run` |
| [`references/hooks.md`](.agents/skills/dodo/references/hooks.md) / [`hooks-protocol.md`](.agents/skills/dodo/references/hooks-protocol.md) | 通过 `dodo hook` 安装、校验与管理外部 Agent 生命周期 Hook 与协议细节 |
| [`references/inbox.md`](.agents/skills/dodo/references/inbox.md) / [`inbox-protocol.md`](.agents/skills/dodo/references/inbox-protocol.md) | 通过 `dodo inbox` 与原生 `Inbox` 工具在多 Agent / 多 Pane 间异步收发消息与交接任务 |
| [`references/orchestration.md`](.agents/skills/dodo/references/orchestration.md) | 通过 `dodo run` / `task` / `worker` / `gate` / `workflow` 编排与回报任务 |

## `dodo mux`

`dodo mux`（别名 `dodo mx`）是工作台的命令行接口，适合脚本、CI 与 Agent 之间的协作。

```sh
dodo mux start .                                   # 无界面启动（或复用）项目守护进程
dodo mux ls --json                                 # 列出 Workspace、Tab、Pane 及实时 CWD / 前台进程 / Agent 状态
dodo mux split -v -k terminal -c ./api --title srv # 垂直分屏并打开终端
dodo mux send -t srv "go test ./..." Enter --wait-idle --capture
dodo mux exec "git status -s"                      # 无状态快速执行（加 --in-pane 可在真实 Shell 中执行）
dodo mux capture -t srv -S 200 -J --last-cmd --json
dodo mux events --json                             # 订阅工作台实时事件
dodo mux permissions && dodo mux approve --allow   # 查看并批准待审批请求
dodo mux new-workspace --worktree fix-auth --kind terminal
dodo mux dump-layout > layout.json && dodo mux apply --new-workspace layout.json
dodo mux attach                                    # 重新附着到交互式 TUI
```

## 架构

```
┌──────────────────────────────────────────────────────────┐
│  internal/tui      表现层：Chrome · 四大面板 · Modal · 输入路由 │
├──────────────────────────────────────────────────────────┤
│  internal/core     无头编排内核：WorkspaceManager · 布局 ·     │
│                    Agent 控制器 · Review · Files · mux RPC  │
├──────────────────────────────────────────────────────────┤
│  agent · terminal · review · git · daemon · workspace     │
│  syntax · search · config                                 │
└──────────────────────────────────────────────────────────┘
```

- **`internal/core`** 完全不依赖终端 UI，可独立进行竞态单测。
- **`internal/tui`** 基于 `tcell/v3`，只负责渲染与输入。

## 配置

配置文件位于系统的用户配置目录下的 `dodo/config.json`：

| 平台 | 路径 |
|---|---|
| macOS | `~/Library/Application Support/dodo/config.json` |
| Linux | `~/.config/dodo/config.json` |
| Windows | `%AppData%\dodo\config.json` |

- 完整示例见 [`config.example.json`](config.example.json)。
- API 密钥保存在配置文件旁、权限为 `0600` 的 `config.json.agent-secrets.json` 中，也可在应用内通过 `/apikey` 设置。
- 从 v0.1.2 起，模型保存在 `nativeAgent.providers.<id>.models` 下。旧配置可直接读取，下次保存内置 Agent 设置时会自动迁移。详见[模型与 API Key](docs/usage.md#模型与-api-key)。

## 开发

```sh
make build           # 构建
make test            # go test ./...
make check           # go test -race ./... && go vet ./...
make build-windows   # 交叉构建 Windows 版本（含版本资源）
```

贡献指南见 [CONTRIBUTING.md](CONTRIBUTING.md)，性能说明见 [docs/performance.md](docs/performance.md)。

## 许可证

本项目基于 [MIT License](LICENSE) 开源。
