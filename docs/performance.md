# 性能与基准验证

2026-12-13，在 Apple M4、macOS arm64、Go 1.26.2 上通过 `make bench` 实测（每项运行 3 次，下表取中位数）。这些基准覆盖 dodo 核心热路径（会话投影、文件分页读写、万行 Diff 计算与热缓存工作区搜索）。

## 实测基准（`make bench`）

| 基准项 | 包 | 中位数耗时 | 内存分配 | 分配次数 | 说明 |
| --- | --- | --- | --- | --- | --- |
| `BenchmarkActiveSessionProjection/rebuild` | `internal/agent/harness` | 158.0 µs/op | 561 KB/op | 1,528 allocs/op | 全量重建活跃会话上下文投影 |
| `BenchmarkActiveSessionProjection/cached` | `internal/agent/harness` | 36.5 µs/op | 121 KB/op | 502 allocs/op | 命中缓存投影（较全量重建快约 4.3×） |
| `BenchmarkReadPage` | `internal/agent/tools` | 32.6 µs/op | 2.65 KB/op | 10 allocs/op | 分页读取大文件片段 |
| `BenchmarkWriteStats/Create` | `internal/agent/tools` | 2.48 µs/op | 0 B/op | 0 allocs/op | 新建文件行数统计（零分配） |
| `BenchmarkWriteStats/Edit` | `internal/agent/tools` | 252.9 µs/op | 280 B/op | 8 allocs/op | 编辑前后变更行数统计 |
| `BenchmarkComputeDiffLargeFile10k` | `internal/review` | 812.2 µs/op | 1.58 MB/op | 72 allocs/op | 10,000 行大文件 Diff 与 Hunk 计算（< 1 ms） |
| `BenchmarkRunWarmCache` | `internal/search` | 2.31 ms/op | 956 KB/op | 9,965 allocs/op | 热缓存工作区内置搜索 |

## 核心性能架构

- **纯 Go 零 CGO 轻量语法高亮（`internal/syntax`）**：面向只读代码预览与 Diff 审阅的零外部依赖词法着色器，搭配 `Files` 面板 O(1) 渲染缓存，避免重量级解析器启动开销与内存占用。
- **有界合并的 PTY 输出调度（`internal/terminal` / `internal/core` / `internal/tui`）**：
  - 终端会话使用 `OnDataReady` + `DrainOutput` 合并批处理（单次排空上限 64 KiB，读缓冲背压上限 512 KiB），在突发大输出下不会阻塞 UI 事件循环或导致锁争用。
  - 渲染循环以 30 fps 合并帧刷新；关闭面板自动清理视图缓存，长驻守护进程不残留历史记录缓存。
  - `dodo mux capture` / `list-panes` 读取前自动刷新当前终端缓冲，保证无头模式与交互模式输出一致。
- **内置搜索预筛与热缓存（`internal/search`）**：
  - 字面量搜索优先使用整文件字节预筛与并发工作池，并结合 `WorkspaceCache` 复用目录树和内容元数据，按写入路径精准失效缓存。
- **多文件 Diff 审阅引擎（`internal/review`）**：
  - 针对 10,000 行级文件在 1 ms 内完成行级 Diff 与 Hunk 划分，配合词级高亮（`worddiff.go`）与文件身份校验，确保大改动的审阅与局部 Accept/Reject 保持流畅。
- **Agent Harness 上下文投影与分页 I/O（`internal/agent/harness` / `internal/agent/tools`）**：
  - 会话上下文投影缓存避免每步重复拼接完整历史；工具层 `Read` / `Write` / `Edit` 采用有界分页读取与低分配变更统计。

## 复现与验证

```sh
make check                # go test -race ./... && go vet ./...
make bench                # 运行 harness / tools / review / search 基准（-benchmem -count=3）
make soak                 # 运行 Go 多 PTY 并发压测 + 隔离工作台快速 Soak（--quick）
make test-upgrade-compat  # 运行 Go 跨版本兼容单测 + 升级/回滚兼容验证脚本（默认离线 self-check）
go mod verify
```

## 工作台交互基准

在 Apple M4、macOS arm64、Go 1.26.2 上，各取三次运行的中位数。

| 场景 | 对照 | 优化路径 |
| --- | ---: | ---: |
| 140×42 模拟终端，单行变化，完整绘制与增量绘制 | 123.4 µs | 52.9 µs |
| 1 个终端，遍历与直接定位 | 46.2 ns | 3.7 ns |
| 10 个终端，遍历与直接定位 | 209.5 ns | 3.6 ns |
| 30 个终端，遍历与直接定位 | 465.1 ns | 3.7 ns |

绘制基准只统计客户端应用快照到模拟屏幕的成本。定位基准使用无 PTY 的空标签，隔离遍历成本，未计入队列、实际读写和 VT 解析。上述数字无法代表完整启动时间或按键到显示的延迟。

交互式新建终端先提交布局，后台启动 shell。自动恢复优先启动可见终端，最多四个并发任务。启动期间按顺序缓冲最多 128 次输入、合计最多 1 MiB 文本，超限时取消整批待发送输入并提示。命令行 mux 创建终端仍保留同步启动。

```sh
go test ./internal/tui -run '^$' -bench 'Benchmark(Daemon|Workbench)Frame' -benchmem -count=3
go test ./internal/core -run '^$' -bench BenchmarkTerminalWake -benchmem -benchtime=200ms -count=3
go test -race ./internal/core ./internal/tui -run 'Test(InteractiveTerminalStartup|IncrementalFrameMatchesFullRedraw|ReadyTabsFairOrder|PreviewReuseChecksContent)'
```

## 多项目 / 多 PTY 稳定性压测（Soak & Stress）

2026-12-25，在 Apple M4、macOS arm64、Go 1.26.2 上实测。压测覆盖两层：

1. **进程内核心并发压测（`internal/core/soak_multi_pty_test.go`）**：同时启动多个项目守护进程（`WorkspaceManager` + `DaemonHost` + Unix Socket `daemon.Server`）、多个高输出 ANSI/OSC PTY、以及多个并发客户端循环执行 attach / resize / 视图切换 / 控制 RPC（`mux.list`、`mux.capture`、`mux.diagnostics`）与 detach，断言零死锁、零 RPC 错误、有界 P95 延迟、关闭后 Goroutine 与文件描述符（`/dev/fd` 或 `/proc/self/fd`）有界回归；同时以 `TestRealPTYMultiWorkspaceLifecycleLeakCheck` 验证真实 `/bin/sh` OS PTY 生命周期无泄漏。
2. **编译产物端到端工作台压测（`scripts/soak_workbench.py`）**：在隔离的临时 `HOME` / `XDG_CONFIG_HOME` / `DODO_DAEMON_DIR` 中驱动编译后的 `dodo` 二进制，跨多项目并发运行持续输出 PTY、并发 CLI 工作线程与 `mux events` 订阅流，输出 P50/P95/P99/Max 延迟统计，并在关闭后验证零残留守护进程、零残留子进程、零残留 Socket/元数据文件。

### Go 核心多 PTY 并发压测实测

| 场景 | 拓扑 | 吞吐与操作 | Attach P50 / P95 | Resize P50 / P95 | Switch P50 / P95 | Control P50 / P95 | 关闭后资源（Goroutine / FD） |
| --- | --- | --- | ---: | ---: | ---: | ---: | --- |
| 默认 CI 模式（`-race`） | 2 项目 × 4 PTY，3 客户端/项目，900 ms | 462 bursts / 931 KiB，351 ops，0 errors | 0.27 ms / 12.52 ms | 9.27 ms / 65.73 ms | 7.38 ms / 58.49 ms | 8.44 ms / 56.58 ms | `2 -> 3` / `7 -> 10` |
| 本地扩展模式（非 race） | 3 项目 × 6 PTY，4 客户端/项目，5 s | 4,478 bursts / 8.81 MiB，4,282 ops，0 errors | 0.11 ms / 11.72 ms | 4.46 ms / 131.82 ms | 1.13 ms / 98.12 ms | 0.60 ms / 50.50 ms | `2 -> 3` / `7 -> 10` |
| 真实 OS PTY 生命周期（`-race`） | 2 工作区，3 个 `/bin/sh` PTY | 全部输出标记校验通过 | — | — | — | — | `3 -> 3` / `10 -> 10` |

> 注：冷启动首测的 `7 -> 10`（+3 FD）为 Go 运行时 `netpoll` kqueue 与信号管道的一次性常驻句柄，后续测试维持 `10 -> 10` 零增长。该 FD 泄漏断言在本地压测中还定位并修复了 `fsnotify@v1.9.0` kqueue 后端在 `Close()` 前未移除目录监听导致的 macOS 目录/文件句柄泄漏（`internal/config/watcher.go` 与 `internal/workspace/watcher.go`）。

### 编译产物端到端工作台 Soak 实测（`scripts/soak_workbench.py`）

| 模式 | 拓扑 | 总操作 / 速率 | 错误 | Overall P50 | Overall P95 | Overall P99 | Max | 残留（Daemon / 进程 / Socket） |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| `--quick` | 2 项目 × 2 PTY（4 PTY），2 客户端/项目，3.02 s | 589 ops（195.28 ops/s） | 0 | 19.40 ms | 26.09 ms | 33.81 ms | 79.65 ms | `0 / 0 / 0` |
| 本地完整压测 | 3 项目 × 4 PTY（12 PTY），3 客户端/项目，10.02 s | 2,148 ops（214.29 ops/s） | 0 | 34.14 ms | 85.92 ms | 135.23 ms | 204.65 ms | `0 / 0 / 0` |

### 运行命令

```sh
# 一键运行默认 Go 并发压测 + 快速工作台 Soak
make soak

# 本地重压 Go 核心多 PTY 压测（支持环境变量调参）
DODO_SOAK_DURATION=30s DODO_SOAK_PROJECTS=4 DODO_SOAK_PTYS=8 DODO_SOAK_CLIENTS=6 \
  go test -count=1 -v ./internal/core -run TestMultiProjectMultiPTYConcurrentSoak

# 本地重压编译产物工作台 Soak（支持 --json 输出结构化摘要）
make soak SOAK_ARGS="--projects 3 --ptys-per-project 4 --clients 3 --duration 15"
python3 scripts/soak_workbench.py --bin ./dodo --projects 3 --ptys-per-project 4 --duration 20 --json
```

## 跨版本升级与回滚兼容性验证（Upgrade & Rollback Compat）

`scripts/test_upgrade_compat.py` 在隔离临时目录中对比 `--baseline-bin` 与 `--candidate-bin`（未指定 `--baseline-bin` 时默认离线自检，也支持 `--baseline-tag v0.1.17` 从本地 `dist/`、缓存目录或 GitHub Release 获取基线版本），并配套 `internal/core/compat_upgrade_test.go` 与 `internal/cli/upgrade_compat_test.go` 覆盖未知字段前向兼容、协议版本不匹配恢复、未确认保存失败保护与未来版本快照保护。

### 实测验证矩阵（2026-12-25，Apple M4 / macOS arm64）

| 验证场景 | 覆盖项 | 实测耗时 | 结果 |
| --- | --- | ---: | --- |
| `baseline_daemon_candidate_cli` | 基线 Daemon + 候选 CLI：`ls` / `list-panes` / `list-workspaces` / `status` / `diagnostics` JSON Schema、`split` / `capture` / `rename-workspace` / `batch`、以及退出码契约（`wait` 超时 `124`、非法参数 `2`、`--version` `0`） | 677 ms（self-check）/ 819 ms（跨构建） | PASS |
| `candidate_daemon_baseline_cli` | 候选 Daemon + 基线 CLI：`ls` / `list-panes` / `list-workspaces` / `status` / `--list-daemons`、`new-workspace` / `split` / `capture` / `wait`（`124`）及状态同步校验 | 518 ms / 612 ms | PASS |
| `bidirectional_snapshot_upgrade_rollback` | 双向快照升级与回滚：基线创建多工作区 / 多 Tab / 自定义终端 CWD / 隐藏保活 Pane 快照 -> 候选恢复；候选新增工作区与 Pane 后保存 -> 基线自动恢复及 `--file` 显式恢复 | 1,449 ms / 971 ms | PASS |
| `unconfirmed_save_failure_preserves_state` | 快照目录不可写导致保存失败时，`mux restart --force` 拒绝终止旧 Daemon，原进程 PID、实时工作区与磁盘快照字节保持完好，恢复权限后重试平滑升级 | 574 ms / 436 ms | PASS |

### 运行命令

```sh
# 离线自检（同时运行 Go 跨版本单测 + 端到端兼容验证）
make test-upgrade-compat

# 指定已编译基线二进制对比候选版本
make test-upgrade-compat BASELINE_BIN=/path/to/dodo-prev

# 按发布标签定位/拉取历史版本对比候选版本
make test-upgrade-compat BASELINE_TAG=v0.1.17

# 直接输出 JSON 报告
python3 scripts/test_upgrade_compat.py --candidate-bin ./dodo --baseline-bin /path/to/dodo-prev --json
```
