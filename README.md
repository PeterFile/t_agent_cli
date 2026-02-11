# T-Agent CLI

tmux 的 agent 运行时编排层：自动发现 pane、采集日志、状态机追踪、跨 pane 上下文传递、脚本化分发控制。

## 1. 安装与构建

前置依赖：

- Go 1.25+
- tmux (集成测试和运行时都依赖)

构建：

```bash
go build -o t-agent .
```

本地测试：

```bash
go test ./...
go test -race ./cmd ./internal/...
go test ./tests -tags=integration -count=1 -v
```

## 2. 运行方式

启动主界面（orchestrator + TUI）：

```bash
t-agent start
```

常用可脚本化命令：

```bash
# 新建 agent pane（可选初始 prompt）
t-agent spawn codex "Fix lint"

# 从 registry 读取状态并执行 closed-loop 上下文注入
t-agent send %3 %5

# 查看 registry JSON 快照
t-agent status

# 输出某个 pane 的 clean log（默认 tail 80 行）
t-agent logs %3

# 仅输出 log 路径
t-agent logs %3 --path

# 杀掉 pane
t-agent kill %5
```

## 3. 目录与文件

默认运行时目录：

- `~/.t-agent/registry.json`
- `~/.t-agent/requests/`
- `~/.t-agent/logs/`

安全权限（默认）：

- 目录：`0700`
- 文件：`0600`

## 4. 故障排查

快速检查：

```bash
# tmux 是否可用
tmux -V

# 查看当前 registry
t-agent status

# 查看某 pane 最近日志
t-agent logs %3 -n 120
```

若 `send` 超时：

1. 确认目标 pane 在 registry 中为 `WAITING_INPUT`。
2. 确认目标 pane 仍存在（`tmux list-panes -a`）。
3. 重新执行 `t-agent send`。

## 5. 回滚

如果上线前需要快速回滚到只读观察模式：

1. 停止 `t-agent start` 进程。
2. 保留 `registry.json` 与 `logs/` 作为现场证据。
3. 仅使用 `tmux` 原生命令管理 pane，不执行 `t-agent spawn/send/kill`。

