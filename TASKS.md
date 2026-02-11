# T-Agent — Task Assignments

Each task is self-contained. Read `DESIGN.md` for full architecture context before starting.

## Dependency Graph

```
T1 (tmux wrapper) ──┬──→ T2 (discovery) ──→ T5 (orchestrator)
                    ├──→ T3 (logpipe)    ──→ T5
                    ├──→ T7 (dispatch)   ──→ T5
                    └──→ T8 (context)    ──→ T5
T4 (fsm) ──────────────→ T5
T6 (registry) ──────────→ T5
T9 (patterns) ──────────→ T4, T5
T10 (tui) ─────────────→ T5

Parallel-safe:
  - Group A (no deps):   T1, T4, T6, T9
  - Group B (needs T1):  T2, T3, T7, T8
  - Group C (needs all): T5, T10
```

---

## T1 — tmux CLI Wrapper

**File**: `internal/tmux/tmux.go` | **Deps**: None

封装所有与 tmux 的交互。项目中其他任何模块都不应直接调用 tmux 命令，而是通过这个包。

需要支持的操作：列出所有 session 的所有 pane 及其元数据（pane ID、session 信息、当前运行的进程名、工作目录、PID、是否 active）；给 pane 挂载/卸载 `pipe-pane` 输出管道；向 pane 发送按键输入（需支持 literal 模式以安全粘贴长文本）；创建新 pane（split-window 并返回新 pane 的 ID）；一次性抓取 pane 屏幕内容（capture-pane，仅作后备手段）。

解析 `list-panes -a -F` 的输出时参考项目中 `tmux/scripts/session_manager.py` 的做法——它已经在做类似的 tmux 输出解析。

需要考虑：tmux 命令可能失败（未运行、session 不存在等），所有错误必须有意义地返回。为了可测试性，底层的命令执行方式应便于 mock。

---

## T2 — Pane Auto-Discovery

**File**: `internal/discovery/discovery.go` | **Deps**: T1

后台持续监测 tmux 中 pane 的增减。核心行为：定期轮询 tmux 获取当前所有 pane，与已知集合对比，识别出新增、消失、以及进程变更（同一个 pane 里跑的命令换了）的事件。

Agent 类型的判断基于 pane 中实际运行的进程名——codex、gemini、cc/claude、opencode、aider 等，无法识别的归为 generic。

产出应该是一个事件流，供 orchestrator 消费。轮询间隔应可配置，默认 2 秒。

---

## T3 — Log Pipeline

**File**: `internal/logpipe/logpipe.go` | **Deps**: T1

管理 pane 的输出日志采集。当一个 pane 被发现后，应该通过 tmux 的 `pipe-pane` 功能把它的 stdout 持续写入文件。但 pipe-pane 的原始输出充满了 ANSI 转义序列（颜色、光标移动）和 `\r` 覆盖写（spinner、进度条），无法被程序解析。

所以需要一个清洗层：读取原始日志，剥离所有终端控制字符，处理 `\r` 行覆盖（只保留最后一次覆盖的内容），输出干净的文本日志。

每个 pane 产生两个日志文件：原始和清洗后的，路径放在 `~/.t-agent/logs/` 下，以 session 名和 pane ID 命名。

重点测试：ANSI 清洗的边界情况。可以收集 DESIGN.md 中 `pane_starship_title.sh` 里提到的 ANSI strip perl 命令作为参考。

---

## T4 — Per-Pane State Machine

**File**: `internal/fsm/fsm.go` | **Deps**: None（依赖 T9 的 Matcher 接口，但可先定义接口或 mock）

每个被监控的 pane 有一个独立的状态机，跟踪它处于哪个阶段：空闲、工作中、等待输入、已完成、出错。

状态转换由 pattern matcher 驱动——每读到一行清洗后的日志，就交给 matcher 判断是否触发转换。

需要防抖机制：agent CLI 的 prompt 可能闪现后又消失（比如在输出过程中出现了类似 prompt 的字符），不应因此误判为"等待输入"。建议要求连续多次匹配到 prompt 模式才确认状态变更。

状态变更时应通知外部（通过回调或 channel），以便 registry 和 TUI 更新。

---

## T5 — Orchestrator

**File**: `internal/orchestrator/orchestrator.go` | **Deps**: T1–T4, T6–T9

把所有模块串起来的主事件循环。职责：

1. 启动 discovery，监听 pane 增减事件
2. pane 出现 → 挂载日志管道 + 创建状态机 + 注册到 registry
3. pane 消失 → 卸载管道 + 清理状态机 + 从 registry 移除
4. 持续读取每个 pane 的清洗日志 → 喂给状态机 → 状态变更时更新 registry
5. 监听 `~/.t-agent/requests/` 目录的新文件 → 处理 agent 发起的 spawn 请求
6. 暴露接口给 TUI 订阅状态更新

这是整个系统的"心脏"，设计时要考虑优雅关闭（context cancellation）、pane 大量增减时的并发安全、以及单个 pane 异常不应影响其他 pane 的监控。

---

## T6 — Registry

**File**: `internal/registry/registry.go` | **Deps**: None

维护一个 JSON 文件，实时反映所有被监控 pane 的状态。路径固定为 `~/.t-agent/registry.json`。

这个文件有两类消费者：

- **Orchestrator**（唯一写入者）：pane 状态变更时更新
- **外部读取者**（agent、脚本、其他工具）：通过 `cat` 或文件读取获取全局状态

因此写入必须是原子的（写临时文件 + rename），避免读取者读到写了一半的 JSON。

Schema 应包含：版本号、session 名、更新时间戳、以及每个 pane 的 agent 类型、当前状态、最后输出摘要、启动时间、日志文件路径。

---

## T7 — Dispatch

**File**: `internal/dispatch/dispatch.go` | **Deps**: T1

负责"开一个新的 agent pane"这个动作。两种触发方式：

1. **人触发**：用户在 TUI 里或通过 CLI 命令 `t-agent spawn codex "Fix lint"` 发起
2. **Agent 触发**：某个 agent 往 `~/.t-agent/requests/` 目录写一个 JSON 文件，orchestrator 检测到后调用 dispatch

spawn 的流程：在当前 tmux session 创建新 pane → 启动对应的 agent 命令 → 如果有初始 prompt 则等 agent 就绪后注入。

需要维护一张"agent 类型 → 启动命令"的映射表，可以默认内置常见的（codex、gemini、cc），也应支持用户通过配置自定义。

对 `~/.t-agent/requests/` 目录的监听应独立为一个 watcher，使用 fsnotify，处理后删除请求文件。

---

## T8 — Context Passing

**File**: `internal/context/context.go` | **Deps**: T1, T4

实现"把 pane A 的输出摘要发送给 pane B"这个能力。

**提取**：从 pane A 的清洗日志文件中读取最近 N 行作为上下文。应跳过无意义的空行和重复的 spinner 行。

**注入**：向 pane B 发送提取到的文本。但必须是 closed-loop 的——只在目标 pane 处于"等待输入"状态时才注入，否则按键会打断正在工作的 agent 或丢失。如果目标 pane 不在等待状态，应该轮询等待，超时后报错。

这个过程对用户来说应该是一条命令：`send %3 %5`。

---

## T9 — Pattern Matchers

**Files**: `internal/patterns/` 目录 | **Deps**: None

定义一个接口：给定一行日志文本和当前状态，返回应该转换到的新状态（或返回空表示无匹配）。

然后为每种 agent CLI 实现这个接口。每种 agent 的终端输出格式不同——prompt 长什么样、报错时输出什么、完成任务时说什么——都需要用正则匹配。

目前这些模式只能是 best-effort 的初始版本，因为我们还没有录制过真实的 agent 输出。代码里应该标注明确的 TODO，等到有真实录制数据后再精调。

另外需要一个 generic fallback matcher，用于无法识别的 agent 类型，基于通用的 shell prompt 模式（`$`、`>`、`❯` 等）和常见错误关键词。

提供一个工厂函数：根据 agent 类型字符串返回对应的 matcher 实例。

---

## T10 — TUI Dashboard

**Files**: `internal/tui/` 目录 | **Deps**: Bubble Tea + Lip Gloss

用 Bubble Tea 构建一个终端界面，实时展示所有被监控 pane 的状态。

上方是状态表格：每行一个 pane，显示 pane ID、agent 类型、当前状态（用图标区分）、持续时间。

下方是命令输入栏，支持 `spawn`、`send`、`logs`、`kill` 等命令。

键盘操作：`j/k` 上下选择 pane，`Enter` 切换 tmux 焦点到选中的 pane，`/` 进入命令输入模式，`q` 退出。

配色应与用户现有 tmux 主题一致——主色调 `#b294bb`（紫色），背景 `#1d1f21`（深灰），参考 `tmux-status/left.sh` 中的色值。
