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
make check      # go test -race ./... && go vet ./...
make bench      # 运行 harness / tools / review / search 基准（-benchmem -count=3）
go mod verify
```
