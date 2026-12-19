# ctx

`ctx` is a small CLI for keeping a task context, a quick-capture inbox, and a
daily end-of-session wrap outside working memory. Everything is stored as an
append-only event log under `<vault>/.learn/ctx/` (`~/dev/obsidian` by default;
override with `OBSIDIAN_VAULT` or `CTX_DIR`).

## Commands

```text
ctx note <text...>        append a line to the inbox
ctx capture               open rofi to capture a line into the inbox
ctx pick                  open rofi to select/create a thread (Alt+Enter finishes)
ctx notes                 open rofi to complete a note or add a new one
ctx finish [title...]     end a thread (rofi picker when no title)
ctx start <title...>      select a thread, creating it when missing
ctx switch <title...>     alias for start
ctx save <context...>     replace the current thread context
ctx show                  print the current thread
ctx list [--all]          list threads newest first (--all includes finished)
ctx inbox [--all]         list inbox items (--all includes done)
ctx done <n>              mark the n-th open inbox item done
ctx wrap                  record learned / stuck / next (three lines on stdin)
ctx review                print open inbox items and recent learned notes
ctx status [--json]       print the compact bar status (elapsed / spent in JSON)
```

## Files

- `events.jsonl`: the source of truth. One flat JSON event per line; current
  state is rebuilt by replaying the whole log.
- `snapshot.json`: derived cache of the projected state at a byte offset into
  `events.jsonl`. Reads start from the snapshot and replay only the tail;
  writes refresh it atomically. Deleting it, a stale offset or a projection
  version bump all fall back to a full replay.
- `daily/YYYY-MM-DD.md`: reading view written by `ctx wrap` (learned / stuck /
  next lines). `ctx review` replays wrap events, not this file.
- On first run after upgrading from the old layout, `state.json` and `inbox.md`
  are migrated into events and renamed to `*.legacy`.

## Events

Each line is `{"time": ..., "type": ..., ...}`:

```json
{"time":"2026-12-19T14:32:00+08:00","type":"thread_selected","title":"write RFC"}
{"time":"2026-12-19T14:32:00+08:00","type":"context_saved","title":"write RFC","context":"stuck on auth"}
{"time":"2026-12-19T14:32:00+08:00","type":"note_added","id":"n1","text":"add cli"}
{"time":"2026-12-19T14:33:00+08:00","type":"note_done","id":"n1"}
{"time":"2026-12-19T14:34:00+08:00","type":"thread_finished","title":"write RFC"}
{"time":"2026-12-19T14:35:00+08:00","type":"wrap_recorded","thread":"write RFC","learned":"...","stuck":"...","next":"..."}
```

Projection rules (`internal/state`):

- `thread_selected` creates the thread when missing, reopens it when finished,
  and selects it; `context_saved` replaces context and bumps `updated`;
  `thread_finished` stamps `finished` and clears the selection when the thread
  was current. `list` / `pick` show active threads, `list --all` adds finished.
- `note_added` appends a note; `note_done` marks it done (idempotent).
  `inbox` shows open notes, `inbox --all` includes done.
- `wrap_recorded` keeps end-of-session answers for `review` (last 7 days).
- Time in a thread is projected from the same events: entering a thread sets
  `activeSince`, leaving or finishing it adds `now - activeSince` to that
  thread's `spent`, and re-selecting the current thread keeps the timer running.
  `show` / `list` print the total, `status --json` adds `elapsed` and `spent`
  strings as HH:MM; timestamps that go backwards add nothing instead of subtracting. If
  the machine is idle while a thread is current, that time still counts (no
  pause events).

## Build

```bash
go test ./...
go build -o ~/.local/bin/ctx ./cmd/ctx
```

The eww bottom bar polls `ctx status --json`; sway binds note search/add
(`ctx notes`) and thread picking (`ctx pick`) to rofi.
