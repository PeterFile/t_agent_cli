# T-Agent CLI — Design Document

> tmux 的智能监控层。自动发现 pane、采集日志、追踪状态、分发 agent、互相发现。

## Background

### Problem

Multiple agent CLIs (Codex, Gemini, Claude Code, OpenCode) run simultaneously in tmux panes. Currently:

- **No unified visibility** — must manually switch panes to check each agent's status
- **No log persistence** — agent output is trapped in tmux scrollback, lost on pane close
- **No coordination** — copying context from one agent to another is manual copy-paste
- **No dispatch** — spawning a new agent requires manual pane creation + command typing

### Existing Infrastructure (from `.tmux.conf`)

The current tmux setup already includes:

| Component                  | Location                                     | Function                                                                              |
| -------------------------- | -------------------------------------------- | ------------------------------------------------------------------------------------- |
| `agent-tracker`            | `~/.config/agent-tracker/`                   | Pane task tracking via tmux hooks (`client-attached`, `pane-focus-in`, `pane-died`)   |
| `tracker-client`           | `~/.config/agent-tracker/bin/tracker-client` | CLI binary with commands: `acknowledge`, `delete_task`, `toggle`, `note_archive_pane` |
| `session_manager.py`       | `tmux/scripts/session_manager.py`            | Session ordering with `N-label` naming convention                                     |
| `pane_starship_title.sh`   | `tmux/scripts/pane_starship_title.sh`        | Pane border titles via starship (shows `pane_current_command`)                        |
| `focus_latest_notified.sh` | `~/.config/agent-tracker/scripts/`           | Jump to pane that last triggered notification                                         |
| Status bar                 | `tmux-status/left.sh` + `right.sh`           | Powerline-style session tabs with theme color                                         |

Key tmux hooks already wired:

```
pane-focus-in  → tracker-client acknowledge
pane-died      → tracker-client delete_task + note_archive_pane
client-attached → tracker-client acknowledge
```

Key bindings:

```
M-t → tracker-client toggle       (toggle tracker visibility)
M-m → focus_latest_notified.sh    (jump to last notified pane)
M-M → focus_last_origin.sh        (jump to origin pane)
```

### Design Decision

> [!IMPORTANT]
> T-Agent does **NOT** replace `agent-tracker`. It operates as a **parallel system** focused on the log pipeline + state machine + dispatch layer. The existing tracker handles pane-level task metadata and notification routing. T-Agent handles **agent output comprehension and orchestration**.
>
> Future: the two can merge once T-Agent proves stable.

---

## Architecture

```
 YOU (human)
    │
    ├── M-t  → agent-tracker toggle    (existing)
    ├── M-m  → focus notified pane     (existing)
    │
    └── t-agent start                  (NEW)
           │
    ┌──────▼──────────────────────────────┐
    │        Orchestrator (Go)             │
    │                                      │
    │  ┌────────────┐   ┌──────────────┐  │
    │  │ Discovery   │   │ Log Watcher  │  │
    │  │ (poll tmux) │   │ (goroutines) │  │
    │  └──────┬──────┘   └──────┬───────┘  │
    │         │                 │           │
    │  ┌──────▼─────────────────▼────────┐ │
    │  │  FSM Engine (per-pane states)    │ │
    │  └──────────────┬──────────────────┘ │
    │                 │                    │
    │  ┌──────────────▼──────────────────┐ │
    │  │  Registry (shared JSON file)    │ │
    │  │  ~/.t-agent/registry.json       │ │
    │  └──────────────┬──────────────────┘ │
    │                 │                    │
    │  ┌──────────────▼──────────────────┐ │
    │  │  Bubble Tea TUI (dashboard)     │ │
    │  └─────────────────────────────────┘ │
    └──────────┬───────────────────────────┘
               │ exec.Command("tmux", ...)
    ┌──────────▼──────────┐
    │  tmux panes (dynamic)│
    │  codex × 4           │
    │  gemini × 1          │
    │  ...                 │
    └──────────────────────┘
```

---

## Tech Stack

| Layer      | Choice                         | Why                                                           |
| ---------- | ------------------------------ | ------------------------------------------------------------- |
| Language   | **Go**                         | Single binary, goroutine concurrency, dominant in CLI tooling |
| CLI        | **Cobra**                      | Standard Go CLI framework                                     |
| TUI        | **Bubble Tea** + **Lip Gloss** | Best-in-class terminal UI (Charm ecosystem)                   |
| tmux       | `exec.Command("tmux", ...)`    | Zero deps, full control, matches your existing scripts        |
| File watch | **fsnotify**                   | Watch log files + request directory                           |
| Config     | **Viper** (YAML)               | Pairs with Cobra                                              |

---

## Project Structure

```
e:/t_agent_cli/
├── DESIGN.md
├── go.mod
├── main.go
├── cmd/
│   ├── root.go               # Cobra root, global flags
│   ├── start.go              # t-agent start — launch orchestrator TUI
│   └── spawn.go              # t-agent spawn codex "prompt"
├── internal/
│   ├── tmux/
│   │   └── tmux.go           # tmux CLI wrapper
│   ├── discovery/
│   │   └── discovery.go      # poll list-panes, detect agent type by process
│   ├── logpipe/
│   │   └── logpipe.go        # pipe-pane attach + ANSI strip goroutine
│   ├── fsm/
│   │   └── fsm.go            # per-pane state machine
│   ├── patterns/
│   │   ├── matcher.go        # interface
│   │   ├── codex.go
│   │   ├── gemini.go
│   │   ├── claude.go
│   │   └── generic.go
│   ├── registry/
│   │   └── registry.go       # atomic JSON registry
│   ├── dispatch/
│   │   └── dispatch.go       # spawn pane + start agent
│   ├── context/
│   │   └── context.go        # log extraction + send-keys injection
│   └── tui/
│       ├── app.go            # Bubble Tea main model
│       ├── table.go          # pane status table view
│       └── input.go          # command input bar
└── tests/
    ├── tmux_test.go
    ├── fsm_test.go
    └── ansi_test.go
```

---

## Module Design

### 1. `internal/tmux` — tmux CLI Wrapper

Thin wrapper. Every function = one `exec.Command("tmux", ...)` call.

```go
// Core operations
ListPanes(session string) ([]Pane, error)     // list-panes -F "format"
PipePane(paneID, logPath string) error        // pipe-pane -o "cat >> path"
UnpipePane(paneID string) error               // pipe-pane (no arg = detach)
SendKeys(paneID, text string) error           // send-keys with bracketed paste
SplitWindow(target, cmd, cwd string) (string, error)  // split-window -P -F '#{pane_id}'
CapturePane(paneID string, lines int) (string, error) // capture-pane -p (fallback only)
```

The `Pane` struct:

```go
type Pane struct {
    ID              string // %3
    SessionID       string // $1
    SessionName     string // 1-main
    WindowIndex     int
    PaneIndex       int
    CurrentCommand  string // codex, gemini, bash, etc.
    CurrentPath     string
    PID             int
    Active          bool
}
```

Parsing uses `list-panes -a -F` with tab-separated fields — same pattern as the existing `session_manager.py`.

### 2. `internal/discovery` — Pane Auto-Discovery

Goroutine that polls `ListPanes()` every **2 seconds**:

```
poll → diff(known, current) → emit events
```

Events:

| Event          | Trigger                                         | Action                                              |
| -------------- | ----------------------------------------------- | --------------------------------------------------- |
| `PaneAdded`    | New pane ID detected                            | Identify agent type → attach pipe-pane → create FSM |
| `PaneRemoved`  | Known pane ID gone                              | Cleanup FSM → update registry → log archive marker  |
| `AgentChanged` | `pane_current_command` changed in existing pane | Re-identify agent type → reset FSM                  |

Agent identification by `pane_current_command`:

| Process Name   | Agent Type  |
| -------------- | ----------- |
| `codex`        | Codex CLI   |
| `gemini`       | Gemini CLI  |
| `cc`, `claude` | Claude Code |
| `opencode`     | OpenCode    |
| `aider`        | Aider       |
| `*` (fallback) | Generic     |

### 3. `internal/logpipe` — Log Pipeline

Two-stage pipeline per pane:

```
tmux pipe-pane → raw log file → [ANSI strip goroutine] → clean log file
```

ANSI strip handles:

- CSI sequences: `\x1b\[[0-9;]*[a-zA-Z]`
- OSC sequences: `\x1b\]...\x07`
- Carriage return overwrites: `foo\rbar` → `bar`
- Cursor movement: `\x1b\[nA`, `\x1b\[nB`, etc.

File paths:

```
~/.t-agent/logs/{session}_{pane_id}.raw.log
~/.t-agent/logs/{session}_{pane_id}.log       # clean
```

### 4. `internal/fsm` — Per-Pane State Machine

```
         ┌───────────────────────────────────────┐
         │                                       │
         ▼                                       │
       IDLE ──(output)──→ WORKING ──(prompt)──→ WAITING_INPUT
                             │                   │
                             ├──(done)──→ DONE   │
                             │                   │
                             └──(error)──→ ERROR │
                                                 │
         WAITING_INPUT ──(output)───────→ WORKING
         any ──(process exit)───────────→ IDLE
```

State transitions driven by `patterns.Matcher` interface — each agent type implements its own pattern matching.

On state change:

1. Update registry
2. Send event to TUI via channel
3. (Future) trigger notification to agent-tracker

### 5. `internal/patterns` — Agent Output Matchers

```go
type Matcher interface {
    // Returns the new state if the line matches a transition pattern.
    // Returns "" if no match.
    Match(line string, currentState State) State
}
```

Each agent type defines regex patterns for:

- **Prompt** — agent is waiting for input
- **Working** — agent is actively processing
- **Done** — task completed
- **Error** — error occurred

> [!NOTE]
> Exact patterns will be calibrated by recording real agent output. Initial patterns are best-effort and will iterate.

### 6. `internal/registry` — Shared State File

Location: `~/.t-agent/registry.json`

```json
{
  "version": 1,
  "session": "1-main",
  "updated_at": "2026-02-10T11:00:00+08:00",
  "panes": {
    "%3": {
      "agent_type": "codex",
      "state": "WORKING",
      "summary": "Refactoring auth module...",
      "started_at": "2026-02-10T10:45:00+08:00",
      "log_path": "~/.t-agent/logs/1-main_%3.log"
    },
    "%5": {
      "agent_type": "codex",
      "state": "WAITING_INPUT",
      "summary": "Ready for next instruction",
      "started_at": "2026-02-10T10:50:00+08:00",
      "log_path": "~/.t-agent/logs/1-main_%5.log"
    }
  }
}
```

**Write semantics**: atomic write (write to `.tmp` → `os.Rename`).  
**Read semantics**: any process can `cat` this file — agents, scripts, other tools.  
**Sole writer**: the orchestrator process. No locking needed.

### 7. `internal/dispatch` — Agent Spawning

#### Human-triggered

```bash
# From TUI command bar
> spawn codex "Fix lint errors in auth.py"

# Or standalone CLI
t-agent spawn codex "Fix lint errors in auth.py"
```

#### Agent-triggered

Agent writes a request file:

```bash
# Agent can do this via shell tool
echo '{"agent_type":"gemini","prompt":"Review the auth refactor"}' > ~/.t-agent/requests/$(date +%s).json
```

Orchestrator watches `~/.t-agent/requests/` via fsnotify, picks up + processes + deletes.

#### Dispatch Flow

```
1. tmux split-window -h -c "#{project_path}" -t "{target}"
2. Wait 500ms for shell to initialize
3. send-keys "{agent_command}\n"
4. Wait for discovery to detect the new pane
5. Discovery auto-attaches pipe-pane + FSM
6. If initial prompt provided: wait for WAITING_INPUT → send-keys prompt
```

### 8. `internal/context` — Cross-Pane Context Passing

```
> send %3 %5
```

Flow:

1. Read last N lines from `%3`'s clean log
2. Extract meaningful content (skip spinner lines, progress bars)
3. Verify `%5` is in `WAITING_INPUT` state (closed-loop)
4. `send-keys` the context to `%5` with bracketed paste
5. If `%5` not ready: retry with backoff, timeout after 30s

### 9. `internal/tui` — Dashboard

Bubble Tea model with two zones:

```
╭─ T-Agent ──────────────────────────────────────╮
│                                                 │
│  #  Pane   Agent    State          Duration     │
│  1  %3     codex    ● WORKING      2m 15s      │
│  2  %5     codex    ○ WAITING      0m 03s      │
│  3  %7     gemini   ● WORKING      5m 42s      │
│  4  %9     codex    ✓ DONE         —           │
│                                                 │
╰─────────────────────────────────────────────────╯
> spawn codex "Add unit tests"                    █
```

Commands:

| Command                   | Action                      |
| ------------------------- | --------------------------- |
| `spawn <type> "<prompt>"` | Dispatch new agent          |
| `send <from> <to>`        | Pass context between panes  |
| `logs <pane>`             | Open clean log in `$EDITOR` |
| `kill <pane>`             | Kill pane + cleanup         |
| `status`                  | Force refresh registry      |

Keyboard shortcuts:

| Key     | Action                                |
| ------- | ------------------------------------- |
| `j/k`   | Navigate pane list                    |
| `Enter` | Focus selected pane in tmux           |
| `/`     | Focus command input                   |
| `q`     | Quit TUI (orchestrator keeps running) |

---

## Integration with Existing `agent-tracker`

T-Agent and `agent-tracker` coexist:

| Concern                    | agent-tracker                     | T-Agent                     |
| -------------------------- | --------------------------------- | --------------------------- |
| Pane focus tracking        | ✅ `acknowledge`                  | —                           |
| Pane death cleanup         | ✅ `delete_task` + `note_archive` | ✅ FSM → IDLE + log archive |
| Notification routing       | ✅ `focus_latest_notified`        | —                           |
| Agent output comprehension | —                                 | ✅ log pipeline + FSM       |
| Agent dispatch             | —                                 | ✅ `spawn` command          |
| Cross-pane context         | —                                 | ✅ `send` command           |
| Shared state for agents    | —                                 | ✅ `registry.json`          |

**No conflicts**: T-Agent hooks into tmux at a different layer (pipe-pane + list-panes polling), while agent-tracker hooks into tmux events (pane-focus-in, pane-died, client-attached).

---

## File System Layout

```
~/.t-agent/
├── config.yaml          # user config (poll interval, max panes, patterns)
├── registry.json        # live state (sole writer: orchestrator)
├── requests/            # spawn request queue (fsnotify watched)
│   └── 1707580800.json  # one-shot request files
└── logs/
    ├── 1-main_%3.raw.log   # raw pipe-pane output
    ├── 1-main_%3.log       # ANSI-stripped clean log
    ├── 1-main_%5.raw.log
    └── 1-main_%5.log
```

---

## Implementation Phases

### Phase 1 — Foundation (MVP)

Goal: `t-agent start` shows a live dashboard of all panes with auto-detected agent types.

- [ ] Project scaffold (go.mod, Cobra CLI)
- [ ] `internal/tmux` wrapper
- [ ] `internal/discovery` polling
- [ ] `internal/logpipe` (pipe-pane + ANSI strip)
- [ ] `internal/fsm` with generic patterns
- [ ] `internal/registry` atomic JSON
- [ ] `internal/tui` basic table view

### Phase 2 — Dispatch & Context

Goal: spawn agents via TUI, pass context between them.

- [ ] `internal/dispatch` (human-triggered)
- [ ] `internal/context` (closed-loop send-keys)
- [ ] TUI command bar

### Phase 3 — Agent-Initiated Actions

Goal: agents can read registry and request spawns.

- [ ] File-based spawn requests (fsnotify)
- [ ] Agent pattern refinement (real output recordings)

### Phase 4 — Polish

- [ ] Max pane limits
- [ ] Log rotation / cleanup
- [ ] Integration with agent-tracker (optional bridge)
- [ ] `config.yaml` for user customization

---

## Verification Plan

### Unit Tests

```bash
go test ./internal/... -v
```

- ANSI strip: raw input → expected clean output
- FSM transitions: event sequences → expected states
- Registry: write → read → verify schema

### Integration Tests

```bash
# Requires tmux
go test ./tests/ -tags=integration -v
```

- Create tmux session → split pane → verify discovery → verify pipe-pane → verify log file

### Manual Testing

1. Record real Codex/Gemini output via pipe-pane
2. Refine pattern matchers against recorded data
3. End-to-end: spawn → monitor → detect state → context pass
