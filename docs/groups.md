# Agent 群聊

在工作台按 Alt+G 打开群聊，用 /add 添加原生 Agent、已安装的 CLI 或正在运行的 Agent。点击成员可跳转到对应窗格处理授权。切换群时，每个群分别保留草稿和输入历史。

## 一次联合评审

在 /policy 里选择 independent。假设群里已有 codex、claude 和负责汇总的 dodo，先发送第一行，等两位评审结束后再执行后续操作。

```text
@codex 检查行为回归，@claude 检查测试遗漏。只读评审，列出路径、行号和证据。
/round
/summarize @dodo
/decision 先补并发回归测试，再改调度逻辑。
/task @codex 为并发派发补回归测试，只修改测试文件。
/tasks
/round all
```

- 输入时，底栏预览将唤醒的成员。普通消息默认只有提及成员才派发。群内人类发言可以使用 @all。
- /round 聚焦最新一轮，/round 12 定位到第 12 条消息所属的讨论。聚焦期间发送的消息继续该轮。点击底栏切换聚焦，/round all 返回全群。默认时间线显示最近 120 条，/export 导出全部。
- /retry @成员 [编号] 仅重试该成员最后一次失败或超时的人类请求。确认前请检查外部程序是否已完成部分工作。重试仍受原轮时限和次数限制。
- /summarize @成员 [编号] 只唤醒指定成员，要求区分共识、分歧、证据与待决事项。汇总使用该轮在上下文窗口内的记录，也占一次预算。/decision 记录结论，不会唤醒成员。
- /task @成员 指令 经确认后使用该成员的 Agent 类型启动独立 Worker，基于项目 HEAD 新建 Git worktree。仅发送你填写的任务指令。群里会留下 Run 和 Task 编号。通过 /tasks 查看结果、Diff 和审批。支持 dodo、codex、claude 和 gemini，详见[任务编排](orchestration.md)。
- /stop [@成员] 取消派发、停止等待并取消对应的原生轮次。外部程序可能仍在运行，必要时跳转检查。移除附加成员会保留原窗格。

## 从 CLI 操作

```sh
dodo group create review --mode independent --max-dispatches 12 --max-parallel 3 --round-timeout 600
dodo group candidates --group review
dodo group add review --agent codex
dodo group add review --agent claude
dodo group add review --agent dodo
dodo group send review '@codex @claude 独立评审当前分支，只读并列证据' --wait --timeout 5m --json
dodo group round review --json
dodo group summarize review @dodo
```

新消息默认开启一轮。可用 send --reply-to 指定父消息编号或代码。round 可传该轮任意消息编号或代码；省略时选最近一条人类消息所在的讨论。send --wait 仅等待初始收件人，等待超时退出码为 124，可再查看 round 确认进度。

## 控制上下文和成本

| 模式 | 派发和上下文 |
| --- | --- |
| parallel | 默认并行，初始提示不包含发送后才出现的回复 |
| sequential | 依次执行，后面的成员可以看到前面的答复 |
| independent | 为评审提供人类上下文，排除同伴答复并禁用交接。汇总时再读取对应轮次的回复 |

已有 Agent 会保留自身会话记忆。独立评审只隔离自动注入的讨论内容。如需全新上下文，请新建成员。

默认每轮最多 12 次派发，每群最多同时运行 3 个成员，整轮限时 600 秒，最多连续交接 3 次。等待权限期间单次回复计时暂停，整轮时限仍然有效。/continue 1 允许恢复后的链再交接一次，不会增加整轮预算。额度用尽后可另开一轮或调整 /policy。

Agent 回复默认通过 GroupPost 的 handoff_to 或 group reply --handoff 显式交接。--agent-mentions off 禁止交接，--auto-mentions on 开启正文提及自动派发，--agent-broadcast on 允许代理广播。Hook 和 PTY 兜底文本不会自动派工。

外部终端需要可验证的前台 Agent 和括号粘贴支持。重启工作台恢复出普通 shell 后，先重新运行 Agent，再移除旧绑定并附加当前进程。无法确认轮次的 Stop 不会直接提交为回复。优先使用[显式回复协议](../.agents/skills/dodo/references/group.md)。
