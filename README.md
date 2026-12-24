# ctx

`ctx` is a small CLI for keeping a task context, a quick-capture inbox, and
periodic digests outside working memory. Everything is stored as plain
files under a single data directory.

## Requirements

- Go 1.24.1 or newer to build.
- Linux or macOS (writers are serialized with `flock`).

The core CLI has no desktop dependencies. Optional rofi pickers live in
`contrib/rofi/` as standalone shell scripts on top of the CLI (see
[Rofi scripts](#rofi-scripts)).

## Install

```bash
go test ./...
go install ./cmd/ctx
```

`go install` puts the `ctx` binary in `$GOBIN` (or `~/go/bin` when `GOBIN` is
unset); make sure that directory is on your `PATH`. To build into a specific
location instead:

```bash
go build -o /usr/local/bin/ctx ./cmd/ctx
```

## Data directory

All state lives under one directory (`<data-dir>`) as plain files. How you
manage that source of truth is up to you: a local directory, a synced folder,
a git repository, an Obsidian vault, or any other tool.

- `CTX_DIR` sets the data directory directly.
- `OBSIDIAN_VAULT` is an optional convenience: if `CTX_DIR` is unset and it is
  set, `ctx` uses `$OBSIDIAN_VAULT/.learn/ctx`. This only mirrors one example
  setup; `ctx` does not require Obsidian or any other tool.
- Otherwise the data directory defaults to `$XDG_DATA_HOME/ctx` (or
  `~/.local/share/ctx` when `XDG_DATA_HOME` is unset or not absolute).

For example, to point it at another local directory:

```bash
export CTX_DIR="$HOME/notes/ctx"
```

## Commands

```text
ctx note [--thread] <text...>
                          append a line to the inbox, or with --thread to the
                          private notes of the current thread
ctx finish <title...>     end a thread
ctx pause                 clear the current thread without finishing it
ctx create <title...>     create a thread without selecting it
ctx start <title...>      select a thread, creating it when missing
ctx switch <title...>     alias for start
ctx save <context...>     replace the current thread context
ctx show                  print the current thread
ctx list [--all] [--titles] list threads newest first (--titles one per line)
ctx inbox [--thread] [--all]
                          list inbox items, or with --thread the private notes
                          of the current thread (--all includes done)
ctx done <id>             mark a note done by its id (such as n98)
ctx review                print open inbox items and private notes per thread
ctx status [--json]       print current status (elapsed / spent in JSON)
ctx stats [--days N] [--json]
                          summarize event activity (default 7 days)
ctx digest [--day|--week] [--date YYYY-MM-DD] [--sessions <file>] [--write]
                          summarize one day (default) or ISO week from events
```

## Public and thread notes

`ctx note` writes a public note: it lands in the inbox and is visible whatever
thread is current. `ctx note --thread` writes a private note owned by the
current thread, and `ctx inbox --thread` lists only those. Both fail when no
thread is current. "Private" is about scope, not secrecy: `ctx review` and the
digests still show private notes together with their thread title.

Finishing a thread keeps its open private notes. They stay in `ctx review`, and
`ctx done <id>` works on them from any thread.

## Note ids

Every note gets an id (`n1`, `n2`, ...) that never changes and is never reused.
`note`, `inbox`, `review`, `done` and the digests all print it, and `ctx done`
takes it:

```console
$ ctx note check token bucket under load
noted: n99 check token bucket under load
$ ctx done n99
done: n99 2026-12-23 10:15 check token bucket under load
```

To refer to a note from a commit message, a log or another document, write
`ctx:n99`. The prefix keeps the reference greppable:

```bash
rg -w 'ctx:n99'                 # everything that refers to the note
ctx inbox --all | grep -w n99   # the note itself, open or done
```

## Rofi scripts

Rofi integration is optional and lives outside the core CLI in `contrib/rofi/`.
The scripts call only `ctx` commands plus `rofi -dmenu`. Install `rofi` with
your package manager, for example:

```bash
sudo apt install rofi    # Debian / Ubuntu
sudo pacman -S rofi      # Arch
sudo dnf install rofi    # Fedora
```

From the repository root, install the scripts into a directory on `PATH` (or
invoke them by path):

```bash
mkdir -p ~/.local/bin
install -m 755 contrib/rofi/ctx-* ~/.local/bin/
```

Make sure `~/.local/bin` is on your `PATH`. Cancelling the picker or submitting
an empty line is a no-op; input is trimmed and inner whitespace is collapsed to
single spaces.

The scripts stay open: after each action the prompt comes back with the first
line `ctx` printed (result or error). Press `Escape` or submit an empty line to
close.

- `ctx-capture` prompts with `ctx note >` and appends the entered line to the
  inbox.
- `ctx-pick` lists active threads (`ctx list --titles`), plus a trailing
  `-- pause --` entry while a thread is current that runs `ctx pause` to clear
  the selection. Selecting a thread switches to it. The `-- create --` row stays
  visible while you type; picking it creates a thread from the typed text and
  stays on the current one. `Control+Return` (rofi's accept-custom key) creates
  the typed thread and switches to it. `Alt+Return` (`rofi -kb-custom-1`, exit
  code 10) finishes the selected thread instead of switching to it.
- `ctx-notes` lists open notes as `<id> YYYY-MM-DD HH:MM text`. It opens on the
  private notes of the current thread, or on the inbox when no thread is
  current; `Tab` switches between the two and keeps the typed text. Picking a
  candidate marks that note done; typing any other line adds a new note to the
  view on screen.
- `ctx-finish` lists active threads and finishes the chosen one (custom input
  is disabled; prints `no threads` when there are none).

## Files

Paths are relative to `<data-dir>`:

- `events.jsonl`: the source of truth. One flat JSON event per line; current
  state is rebuilt by replaying the whole log.
- `snapshot.json`: derived cache of the projected state at a byte offset into
  `events.jsonl`. Reads start from the snapshot and replay only the tail;
  writes refresh it atomically. Deleting it, a stale offset or a projection
  version bump all fall back to a full replay.
- `daily/YYYY-MM-DD.md`: reading view for one day. `ctx digest --day --write`
  inserts or replaces a generated `## digest` block between
  `<!-- ctx-digest:start -->` and `<!-- ctx-digest:end -->` markers; sections
  outside the markers are kept.
- `weekly/YYYY-Www.md`: generated weekly digest, replaced on every
  `ctx digest --week --write` run.
- On first run after upgrading from the old layout, `state.json` and `inbox.md`
  are migrated into events and renamed to `*.legacy`.

Commands that write take an exclusive `flock` on `<data-dir>` itself, so
scripts and agents can call `ctx` in parallel without two notes getting the same
id. There is no lock file to clean up. A command gives up with an error after
waiting 5 seconds. Read-only commands do not take the lock.

## Events

Each line is `{"time": ..., "type": ..., ...}`:

```json
{"time":"2026-12-19T14:32:00+08:00","type":"thread_selected","title":"write RFC"}
{"time":"2026-12-19T14:32:00+08:00","type":"thread_created","title":"fix login"}
{"time":"2026-12-19T14:32:00+08:00","type":"context_saved","title":"write RFC","context":"stuck on auth"}
{"time":"2026-12-19T14:32:00+08:00","type":"note_added","id":"n1","text":"add cli"}
{"time":"2026-12-19T14:32:30+08:00","type":"note_added","id":"n2","text":"ask about token expiry","thread":"write RFC"}
{"time":"2026-12-19T14:33:00+08:00","type":"note_done","id":"n1"}
{"time":"2026-12-19T14:33:30+08:00","type":"thread_paused"}
{"time":"2026-12-19T14:34:00+08:00","type":"thread_finished","title":"write RFC"}
{"time":"2026-12-19T23:00:00+08:00","type":"digest_recorded","period":"day","key":"2026-12-19"}
{"time":"2026-12-20T23:30:00+08:00","type":"digest_recorded","period":"week","key":"2026-W51"}
```

Projection rules (`internal/state`):

- `thread_created` creates the thread when missing or reopens it when finished,
  without touching the selection or the running timer (`ctx create` on an active
  thread records nothing).
- `thread_selected` creates the thread when missing, reopens it when finished,
  and selects it; `context_saved` replaces context and bumps `updated`;
  `thread_paused` closes the current timing segment and clears the selection
  without finishing the thread (`ctx pause` is a no-op when nothing is
  selected; selecting the thread again resumes its `spent` total and restarts
  the current `elapsed`); `thread_finished` stamps `finished` and clears the
  selection when the thread was current. `list` shows active threads,
  `list --all` adds finished.
- `note_added` appends a note, private to `thread` when that field is set and
  public otherwise; `note_done` marks it done (idempotent).
  `inbox` shows open public notes, `inbox --thread` the open private notes of
  the current thread, and `--all` includes done ones.
- `digest_recorded` records that a digest was written for one window: `period`
  is `day` or `week`, `key` is `YYYY-MM-DD` or `YYYY-Www`. Repeating a write
  for the same window does not add a second record.
- `wrap_recorded` lines from older logs are accepted and ignored so old logs
  still replay; the wrap command no longer exists.
- `stats` is a read-only query over the event log: context switches (moves from
  one non-empty thread to a different one; re-selecting the current thread or
  starting from no thread does not count), threads touched, top selected
  threads, captured notes, and open inbox.
- `digest` computes the recap of one local day or ISO week (Monday to Sunday)
  from the same log: switches, per-thread selections and time spent inside the
  window, notes added and done, and the open inbox at the window end.
  Without `--write` it prints markdown to stdout; with `--write` it writes the
  reading view and records `digest_recorded` once. `--date YYYY-MM-DD` picks
  any day in the window (default today). `--sessions <file>` appends markdown
  prepared by another tool under the `### sessions` heading (`-` reads stdin);
  the core CLI does not scan session mirrors itself.
- Time in a thread is projected from the same events: entering a thread sets
  `activeSince`, leaving or finishing it adds `now - activeSince` to that
  thread's `spent`, and re-selecting the current thread keeps the timer running.
  `show` / `list` print the total, `status --json` adds `elapsed` and `spent`
  strings as HH:MM (`spent` is the thread total; `elapsed` is the current
  segment and resets to zero when the thread is selected again); timestamps
  that go backwards add nothing instead of subtracting. If
  the machine is idle while a thread is current, that time still counts; only
  an explicit `ctx pause` stops it.

## Optional desktop integration

`ctx status --json` emits a compact JSON object for a status bar or panel,
including `elapsed` and `spent` as `HH:MM` strings when a thread is current.
`inbox` counts open public notes and `threadNotes` the open private notes of the
current thread. The
rofi scripts can be bound to hotkeys in any window manager or hotkey daemon;
for example in sway:

```text
bindsym $mod+c exec ctx-notes
bindsym $mod+x exec ctx-pick
```
