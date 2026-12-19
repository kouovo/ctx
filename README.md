# ctx

`ctx` is a small CLI for keeping a task context, a quick-capture inbox, and a
daily end-of-session wrap outside working memory. It stores everything under
`<vault>/.learn/ctx/` (`~/dev/obsidian` by default; override with
`OBSIDIAN_VAULT` or `CTX_DIR`).

## Commands

```text
ctx note <text...>        append a line to the inbox
ctx capture               open rofi to capture a line into the inbox
ctx pick                  open rofi to select or create a thread
ctx start <title...>      select a thread, creating it when missing
ctx switch <title...>     alias for start
ctx save <context...>     replace the current thread context
ctx show                  print the current thread
ctx list                  list threads newest first
ctx inbox                 list open inbox items
ctx done <n>              mark the n-th open inbox item done
ctx wrap                  record learned / stuck / next (three lines on stdin)
ctx review                print open inbox items and recent learned notes
ctx status [--json]       print the compact bar status
```

## Files

- `state.json`: current thread and per-thread context, updated timestamp.
  A thread's `context` is the free-form one-line checkpoint saved by `ctx save`:
  where you are, what is stuck, and what to do next (not Go's `context.Context`).
- `inbox.md`: append-only markdown checklist of quick captures.
- `daily/YYYY-MM-DD.md`: wrap notes written by `ctx wrap`, with `- learned:`,
  `- stuck:`, and `- next:` lines.

## Build

```bash
go test ./...
go build -o ~/.local/bin/ctx ./cmd/ctx
```

The eww bottom bar polls `ctx status --json`; sway binds quick capture and
thread picking to rofi.
