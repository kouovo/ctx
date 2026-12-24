// Package cli parses ctx commands and drives the event log.
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"ctx/internal/digest"
	"ctx/internal/state"
)

// Options carries the process boundary inputs and output streams.
type Options struct {
	Dir    string
	Now    time.Time
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

type command interface{ isCommand() }

// noteScope says which notes a command works on: the public inbox (the zero
// value) or the private notes of the current thread.
type noteScope int

const (
	scopePublic noteScope = iota
	scopeThread
)

type (
	cmdHelp struct{}
	cmdNote struct {
		text  string
		scope noteScope
	}
	cmdFinish struct{ title string }
	cmdPause  struct{}
	cmdCreate struct{ title string }
	cmdSelect struct{ title string }
	cmdSave   struct{ context string }
	cmdShow   struct{}
	cmdList   struct{ all, titles bool }
	cmdInbox  struct {
		all   bool
		scope noteScope
	}
	cmdDone   struct{ noteID string }
	cmdReview struct{}
	cmdStatus struct{ json bool }
	cmdStats  struct {
		days int
		json bool
	}
	cmdDigest struct {
		period   state.DigestPeriod
		date     string
		sessions string
		write    bool
	}
)

func (cmdHelp) isCommand()   {}
func (cmdNote) isCommand()   {}
func (cmdFinish) isCommand() {}
func (cmdPause) isCommand()  {}
func (cmdCreate) isCommand() {}
func (cmdSelect) isCommand() {}
func (cmdSave) isCommand()   {}
func (cmdShow) isCommand()   {}
func (cmdList) isCommand()   {}
func (cmdInbox) isCommand()  {}
func (cmdDone) isCommand()   {}
func (cmdReview) isCommand() {}
func (cmdStatus) isCommand() {}
func (cmdStats) isCommand()  {}
func (cmdDigest) isCommand() {}

const usage = `usage: ctx <command> [args]

  note [--thread] <text...>
                        append a line to the inbox, or with --thread to the
                        private notes of the current thread
  finish <title...>     end a thread
  pause                 clear the current thread without finishing it
  create <title...>     create a thread without selecting it
  start <title...>      select a thread, creating it when missing
  switch <title...>     alias for start
  save <context...>     replace the current thread context
  show                  print the current thread
  list [--all] [--titles] list threads newest first (--titles one per line)
  inbox [--thread] [--all]
                        list inbox items, or with --thread the private notes
                        of the current thread (--all includes done)
  done <id>             mark a note done by its id (such as n98)
  review                print open inbox items and private notes per thread
  status [--json]       print current status (elapsed / spent in JSON)
  stats [--days N] [--json] summarize event activity (default 7 days)
  digest [--day|--week] [--date YYYY-MM-DD] [--sessions <file>] [--write]
                        summarize one day (default) or ISO week from events
`

// Run parses args and executes one ctx command.
func Run(args []string, opts Options) error {
	cmd, err := parse(args)
	if err != nil {
		return err
	}
	return execute(cmd, opts)
}

func parse(args []string) (command, error) {
	if len(args) == 0 {
		return cmdHelp{}, nil
	}
	switch args[0] {
	case "help", "-h", "--help":
		return cmdHelp{}, nil
	case "note":
		note := cmdNote{}
		words := args[1:]
		if len(words) > 0 && words[0] == "--thread" {
			note.scope = scopeThread
			words = words[1:]
		}
		text, err := oneLine(words)
		if err != nil {
			return nil, fmt.Errorf("note: %w", err)
		}
		note.text = text
		return note, nil
	case "finish":
		title, err := oneLine(args[1:])
		if err != nil {
			return nil, fmt.Errorf("finish: %w", err)
		}
		return cmdFinish{title: title}, nil
	case "create":
		title, err := oneLine(args[1:])
		if err != nil {
			return nil, fmt.Errorf("create: %w", err)
		}
		return cmdCreate{title: title}, nil
	case "start", "switch":
		title, err := oneLine(args[1:])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", args[0], err)
		}
		return cmdSelect{title: title}, nil
	case "pause":
		if len(args) != 1 {
			return nil, fmt.Errorf("pause: usage: ctx pause")
		}
		return cmdPause{}, nil
	case "save":
		context, err := oneLine(args[1:])
		if err != nil {
			return nil, fmt.Errorf("save: %w", err)
		}
		return cmdSave{context: context}, nil
	case "show":
		return cmdShow{}, nil
	case "list":
		var list cmdList
		for _, arg := range args[1:] {
			switch arg {
			case "--all":
				list.all = true
			case "--titles":
				list.titles = true
			default:
				return nil, fmt.Errorf("list: usage: ctx list [--all] [--titles]")
			}
		}
		return list, nil
	case "inbox":
		var inbox cmdInbox
		for _, arg := range args[1:] {
			switch arg {
			case "--all":
				inbox.all = true
			case "--thread":
				inbox.scope = scopeThread
			default:
				return nil, fmt.Errorf("inbox: usage: ctx inbox [--thread] [--all]")
			}
		}
		return inbox, nil
	case "done":
		if len(args) != 2 {
			return nil, fmt.Errorf("done: usage: ctx done <id>")
		}
		id, err := parseNoteID(args[1])
		if err != nil {
			return nil, fmt.Errorf("done: %w", err)
		}
		return cmdDone{noteID: id}, nil
	case "review":
		return cmdReview{}, nil
	case "status":
		if len(args) == 1 {
			return cmdStatus{}, nil
		}
		if len(args) == 2 && args[1] == "--json" {
			return cmdStatus{json: true}, nil
		}
		return nil, fmt.Errorf("status: usage: ctx status [--json]")
	case "stats":
		return parseStats(args[1:])
	case "digest":
		return parseDigest(args[1:])
	default:
		return nil, fmt.Errorf("unknown command %q", args[0])
	}
}

// parseNoteID accepts ids of the form n98. A bare number is rejected rather
// than guessed at, because it used to mean a position in the open inbox.
func parseNoteID(raw string) (string, error) {
	digits, ok := strings.CutPrefix(raw, "n")
	n, err := strconv.Atoi(digits)
	if !ok || err != nil || n < 1 || strconv.Itoa(n) != digits {
		return "", fmt.Errorf("invalid note id %q (want an id such as n98, see ctx inbox)", raw)
	}
	return raw, nil
}

func oneLine(args []string) (string, error) {
	text := normalizeLine(strings.Join(args, " "))
	if text == "" {
		return "", fmt.Errorf("text is required")
	}
	return text, nil
}

func normalizeLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func parseStats(args []string) (command, error) {
	stats := cmdStats{days: 7}
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; arg {
		case "--json":
			stats.json = true
		case "--days":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("stats: usage: ctx stats [--days N] [--json]")
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 1 {
				return nil, fmt.Errorf("stats: invalid days %q", args[i])
			}
			stats.days = n
		default:
			return nil, fmt.Errorf("stats: usage: ctx stats [--days N] [--json]")
		}
	}
	return stats, nil
}

func parseDigest(args []string) (command, error) {
	digestCmd := cmdDigest{period: state.DigestDay}
	seenDay, seenWeek := false, false
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; arg {
		case "--day":
			if seenWeek {
				return nil, fmt.Errorf("%s (cannot combine --day and --week)", digestUsage)
			}
			seenDay = true
			digestCmd.period = state.DigestDay
		case "--week":
			if seenDay {
				return nil, fmt.Errorf("%s (cannot combine --day and --week)", digestUsage)
			}
			seenWeek = true
			digestCmd.period = state.DigestWeek
		case "--date":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("%s (missing value for --date)", digestUsage)
			}
			i++
			if _, err := time.Parse("2006-01-02", args[i]); err != nil {
				return nil, fmt.Errorf("digest: invalid date %q (want YYYY-MM-DD)", args[i])
			}
			digestCmd.date = args[i]
		case "--sessions":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("%s (missing value for --sessions)", digestUsage)
			}
			i++
			digestCmd.sessions = args[i]
		case "--write":
			digestCmd.write = true
		default:
			return nil, fmt.Errorf("%s", digestUsage)
		}
	}
	return digestCmd, nil
}

const digestUsage = "usage: ctx digest [--day|--week] [--date YYYY-MM-DD] [--sessions <file>] [--write]"

func execute(cmd command, opts Options) error {
	switch c := cmd.(type) {
	case cmdHelp:
		_, err := io.WriteString(opts.Stdout, usage)
		return err
	case cmdNote:
		return withLock(opts, func() error { return addNote(c, opts) })
	case cmdFinish:
		return withLock(opts, func() error { return runFinish(c.title, opts) })
	case cmdPause:
		return withLock(opts, func() error { return runPause(opts) })
	case cmdCreate:
		return withLock(opts, func() error { return runCreate(c.title, opts) })
	case cmdSelect:
		return withLock(opts, func() error { return runSelect(c.title, opts) })
	case cmdSave:
		return withLock(opts, func() error { return runSave(c.context, opts) })
	case cmdShow:
		return runShow(opts)
	case cmdList:
		return runList(c, opts)
	case cmdInbox:
		return runInbox(c, opts)
	case cmdDone:
		return withLock(opts, func() error { return runDone(c.noteID, opts) })
	case cmdReview:
		return runReview(opts)
	case cmdStatus:
		return runStatus(c.json, opts)
	case cmdStats:
		return runStats(c, opts)
	case cmdDigest:
		return runDigest(c, opts)
	default:
		panic(fmt.Sprintf("unreachable command %T", cmd))
	}
}

// lockWait bounds how long a command waits for another writer. Writers hold the
// lock for milliseconds, so running into it means a stuck process.
const lockWait = 5 * time.Second

// withLock runs one read-decide-append sequence as the only writer, so what it
// decided from the loaded state (such as the next note id) still holds when it
// appends.
func withLock(opts Options, run func() error) error {
	lock, err := state.Lock(opts.Dir, lockWait)
	if err != nil {
		return err
	}
	return errors.Join(run(), lock.Close())
}

// loaded is the projected state of the event log at command start.
type loaded struct {
	state state.State
}

// load migrates legacy files on first use and returns the projected state,
// served from snapshot.json plus the log tail when a snapshot is available.
func load(opts Options) (loaded, error) {
	if err := state.MigrateLegacy(opts.Dir, opts.Now); err != nil {
		return loaded{}, err
	}
	s, err := state.LoadState(opts.Dir)
	if err != nil {
		return loaded{}, err
	}
	return loaded{state: s}, nil
}

// record appends one event, then refreshes snapshot.json and returns the
// projected state after it. Callers run inside withLock.
func record(opts Options, ev state.Event) (state.State, error) {
	if err := state.AppendEvent(opts.Dir, ev); err != nil {
		return state.State{}, err
	}
	return state.RefreshSnapshot(opts.Dir)
}

// noteLine is the display form of a note: id, capture time, text. The id comes
// first so scripts can cut it off the line and pass it to ctx done.
func noteLine(note state.Note) string {
	return note.ID + " " + note.Created.Local().Format("2006-01-02 15:04") + " " + note.Text
}

// errNoCurrentThread is returned by commands that act on the current thread.
var errNoCurrentThread = errors.New("no current thread: run `ctx start <title>` first")

func addNote(c cmdNote, opts Options) error {
	cur, err := load(opts)
	if err != nil {
		return err
	}
	ev := state.Event{
		Time:   opts.Now,
		Type:   state.EventNoteAdded,
		NoteID: state.NextNoteID(cur.state),
		Text:   c.text,
	}
	if c.scope == scopeThread {
		if cur.state.Current == "" {
			return errNoCurrentThread
		}
		ev.Thread = cur.state.Current
	}
	if _, err := record(opts, ev); err != nil {
		return err
	}
	_, err = fmt.Fprintf(opts.Stdout, "noted: %s %s\n", ev.NoteID, c.text)
	return err
}

func selectThread(title string, cur loaded, opts Options) error {
	ev := state.Event{Time: opts.Now, Type: state.EventThreadSelected, Title: title}
	next, err := record(opts, ev)
	if err != nil {
		return err
	}
	return printThread(opts.Stdout, next, title, opts.Now)
}

// runCreate makes title an active thread and leaves the current thread and its
// timer running. An already active title is a no-op that records no event.
func runCreate(title string, opts Options) error {
	cur, err := load(opts)
	if err != nil {
		return err
	}
	thread, exists := cur.state.Threads[title]
	if exists && thread.Finished.IsZero() {
		_, err = fmt.Fprintf(opts.Stdout, "already exists: %s\n", title)
		return err
	}
	ev := state.Event{Time: opts.Now, Type: state.EventThreadCreated, Title: title}
	if _, err := record(opts, ev); err != nil {
		return err
	}
	verb := "created"
	if exists {
		verb = "reopened"
	}
	_, err = fmt.Fprintf(opts.Stdout, "%s: %s\n", verb, title)
	return err
}

func runSelect(title string, opts Options) error {
	cur, err := load(opts)
	if err != nil {
		return err
	}
	return selectThread(title, cur, opts)
}

func runSave(context string, opts Options) error {
	cur, err := load(opts)
	if err != nil {
		return err
	}
	if cur.state.Current == "" {
		return errNoCurrentThread
	}
	ev := state.Event{
		Time:    opts.Now,
		Type:    state.EventContextSaved,
		Title:   cur.state.Current,
		Context: context,
	}
	if _, err := record(opts, ev); err != nil {
		return err
	}
	_, err = fmt.Fprintf(opts.Stdout, "saved: %s\n", context)
	return err
}

func runShow(opts Options) error {
	cur, err := load(opts)
	if err != nil {
		return err
	}
	title, _, ok := state.CurrentThread(cur.state)
	if !ok {
		_, err = fmt.Fprintln(opts.Stdout, "no current thread")
		return err
	}
	return printThread(opts.Stdout, cur.state, title, opts.Now)
}

func printThread(w io.Writer, s state.State, title string, now time.Time) error {
	thread, ok := s.Threads[title]
	if !ok {
		return fmt.Errorf("thread %q not found", title)
	}
	if _, err := fmt.Fprintln(w, title); err != nil {
		return err
	}
	if thread.Context == "" {
		if _, err := fmt.Fprintln(w, "(no context yet)"); err != nil {
			return err
		}
	} else if _, err := fmt.Fprintln(w, thread.Context); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "updated %s\n", thread.Updated.Local().Format("2006-01-02 15:04")); err != nil {
		return err
	}
	elapsed := time.Duration(0)
	if title == s.Current {
		elapsed = state.CurrentElapsed(s, now)
	}
	_, err := fmt.Fprintf(w, "spent %s (current %s)\n",
		state.FormatDuration(state.ThreadSpent(s, title, now)), state.FormatDuration(elapsed))
	return err
}

func runList(c cmdList, opts Options) error {
	cur, err := load(opts)
	if err != nil {
		return err
	}
	summaries := state.Summaries(cur.state)
	if c.all {
		summaries = state.AllSummaries(cur.state)
	}
	if c.titles {
		for _, summary := range summaries {
			if _, err := fmt.Fprintln(opts.Stdout, summary.Title); err != nil {
				return err
			}
		}
		return nil
	}
	if len(summaries) == 0 {
		_, err = fmt.Fprintln(opts.Stdout, "no threads")
		return err
	}
	for _, summary := range summaries {
		mark := " "
		if summary.Current {
			mark = "*"
		}
		context := summary.Thread.Context
		if context == "" {
			context = "(no context)"
		}
		stamp := summary.Thread.Updated.Local().Format("2006-01-02 15:04")
		if !summary.Thread.Finished.IsZero() {
			stamp = "finished " + summary.Thread.Finished.Local().Format("2006-01-02 15:04")
		}
		line := fmt.Sprintf("%s %s - %s (%s)", mark, summary.Title, context, stamp)
		if spent := state.ThreadSpent(cur.state, summary.Title, opts.Now); spent > 0 {
			line += " spent " + state.FormatDuration(spent)
		}
		if _, err := fmt.Fprintln(opts.Stdout, line); err != nil {
			return err
		}
	}
	return nil
}

func runInbox(c cmdInbox, opts Options) error {
	cur, err := load(opts)
	if err != nil {
		return err
	}
	notes := state.PublicNotes(cur.state)
	if c.scope == scopeThread {
		if cur.state.Current == "" {
			return errNoCurrentThread
		}
		notes = state.ThreadNotes(cur.state, cur.state.Current)
	}
	if !c.all {
		notes = state.OpenNotes(notes)
	}
	if len(notes) == 0 {
		_, err = fmt.Fprintln(opts.Stdout, "inbox is empty")
		return err
	}
	for _, note := range notes {
		line := noteLine(note)
		if note.Done {
			line = "[x] " + line
		}
		if _, err := fmt.Fprintln(opts.Stdout, line); err != nil {
			return err
		}
	}
	return nil
}

func runDone(noteID string, opts Options) error {
	cur, err := load(opts)
	if err != nil {
		return err
	}
	note, ok := state.FindNote(cur.state, noteID)
	if !ok {
		return fmt.Errorf("done: note %s not found", noteID)
	}
	if note.Done {
		_, err = fmt.Fprintf(opts.Stdout, "already done: %s\n", noteLine(note))
		return err
	}
	ev := state.Event{Time: opts.Now, Type: state.EventNoteDone, NoteID: note.ID}
	if _, err := record(opts, ev); err != nil {
		return err
	}
	_, err = fmt.Fprintf(opts.Stdout, "done: %s\n", noteLine(note))
	return err
}

func runReview(opts Options) error {
	cur, err := load(opts)
	if err != nil {
		return err
	}
	if err := printReviewSection(opts.Stdout, "inbox", state.OpenNotes(state.PublicNotes(cur.state))); err != nil {
		return err
	}
	// Finished threads are included: their open notes show up nowhere else.
	for _, summary := range state.AllSummaries(cur.state) {
		notes := state.OpenNotes(state.ThreadNotes(cur.state, summary.Title))
		if len(notes) == 0 {
			continue
		}
		if err := printReviewSection(opts.Stdout, "thread: "+summary.Title, notes); err != nil {
			return err
		}
	}
	return nil
}

func printReviewSection(w io.Writer, heading string, notes []state.Note) error {
	if _, err := fmt.Fprintf(w, "== %s ==\n", heading); err != nil {
		return err
	}
	if len(notes) == 0 {
		_, err := fmt.Fprintln(w, "(empty)")
		return err
	}
	for _, note := range notes {
		if _, err := fmt.Fprintln(w, noteLine(note)); err != nil {
			return err
		}
	}
	return nil
}

func runStatus(asJSON bool, opts Options) error {
	cur, err := load(opts)
	if err != nil {
		return err
	}
	status := state.BuildStatus(cur.state, opts.Now)
	if !asJSON {
		_, err = fmt.Fprintln(opts.Stdout, status.Text)
		return err
	}
	data, err := json.Marshal(status)
	if err != nil {
		return fmt.Errorf("encode status: %w", err)
	}
	_, err = fmt.Fprintf(opts.Stdout, "%s\n", data)
	return err
}

func runStats(c cmdStats, opts Options) error {
	if _, err := load(opts); err != nil {
		return err
	}
	events, err := state.LoadEvents(opts.Dir)
	if err != nil {
		return err
	}
	stats := state.CollectStats(events, opts.Now, c.days)
	if !c.json {
		return printStats(opts.Stdout, stats)
	}
	data, err := json.Marshal(stats)
	if err != nil {
		return fmt.Errorf("encode stats: %w", err)
	}
	_, err = fmt.Fprintf(opts.Stdout, "%s\n", data)
	return err
}

func printStats(w io.Writer, s state.Stats) error {
	top := "(none)"
	if len(s.TopThreads) > 0 {
		parts := make([]string, 0, len(s.TopThreads))
		for _, thread := range s.TopThreads {
			parts = append(parts, fmt.Sprintf("%s (%d)", thread.Title, thread.Count))
		}
		top = strings.Join(parts, ", ")
	}
	lines := []string{
		fmt.Sprintf("last %d days", s.Days),
		fmt.Sprintf("context switches: %d (avg %.1f/day)", s.Switches, s.SwitchesPerDay),
		fmt.Sprintf("threads touched: %d", s.ThreadsTouched),
		"top threads: " + top,
		fmt.Sprintf("captures: %d, open inbox: %d", s.Captures, s.OpenInbox),
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

func runDigest(c cmdDigest, opts Options) error {
	day := opts.Now
	if c.date != "" {
		parsed, err := time.Parse("2006-01-02", c.date)
		if err != nil {
			return fmt.Errorf("digest: invalid date %q (want YYYY-MM-DD)", c.date)
		}
		local := opts.Now.Location()
		day = time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 0, 0, 0, 0, local)
	}
	window := digest.DayWindow(day)
	if c.period == state.DigestWeek {
		window = digest.WeekWindow(day)
	}
	sessionsMD, err := readSessionsSection(c.sessions, opts.Stdin)
	if err != nil {
		return err
	}
	events, err := state.LoadEvents(opts.Dir)
	if err != nil {
		return err
	}
	report, err := digest.Build(events, window, sessionsMD, opts.Now)
	if err != nil {
		return err
	}
	body := digest.Render(report)
	if !c.write {
		_, err = fmt.Fprintln(opts.Stdout, body)
		return err
	}
	var path string
	err = withLock(opts, func() error {
		path, err = writeDigest(opts, window, body)
		return err
	})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(opts.Stdout, "wrote %s\n", path)
	return err
}

// readSessionsSection reads the markdown another tool prepared for the
// sessions section; "-" reads stdin and an empty path means no section.
func readSessionsSection(path string, stdin io.Reader) (string, error) {
	if path == "" {
		return "", nil
	}
	var data []byte
	var err error
	if path == "-" {
		data, err = io.ReadAll(stdin)
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return "", fmt.Errorf("read sessions section: %w", err)
	}
	return string(data), nil
}

// writeDigest writes the reading view and records digest_recorded once per
// window.
func writeDigest(opts Options, window digest.Window, body string) (string, error) {
	var path string
	var err error
	if window.Period == state.DigestDay {
		path, err = state.UpdateDailyDigest(opts.Dir, window.Key, body)
	} else {
		text := fmt.Sprintf("# %s digest (%s .. %s)\n\n%s\n", window.Key,
			window.Start.Format("2006-01-02"), window.End.AddDate(0, 0, -1).Format("2006-01-02"), body)
		path, err = state.WriteWeeklyDigest(opts.Dir, window.Key, text)
	}
	if err != nil {
		return "", err
	}
	cur, err := load(opts)
	if err != nil {
		return "", err
	}
	if !state.HasDigest(cur.state, window.Period, window.Key) {
		ev := state.Event{Time: opts.Now, Type: state.EventDigestRecorded, Period: window.Period, Key: window.Key}
		if _, err := record(opts, ev); err != nil {
			return "", err
		}
	}
	return path, nil
}

func runPause(opts Options) error {
	cur, err := load(opts)
	if err != nil {
		return err
	}
	if cur.state.Current == "" {
		_, err = fmt.Fprintln(opts.Stdout, "no active thread")
		return err
	}
	title := cur.state.Current
	ev := state.Event{Time: opts.Now, Type: state.EventThreadPaused}
	if _, err := record(opts, ev); err != nil {
		return err
	}
	_, err = fmt.Fprintf(opts.Stdout, "paused: %s\n", title)
	return err
}

func runFinish(title string, opts Options) error {
	cur, err := load(opts)
	if err != nil {
		return err
	}
	return finishThread(title, cur, opts)
}

func finishThread(title string, cur loaded, opts Options) error {
	thread, ok := cur.state.Threads[title]
	if !ok {
		return fmt.Errorf("thread %q not found", title)
	}
	if thread.Finished.IsZero() {
		ev := state.Event{Time: opts.Now, Type: state.EventThreadFinished, Title: title}
		if _, err := record(opts, ev); err != nil {
			return err
		}
	}
	context := thread.Context
	if context == "" {
		context = "(no context)"
	}
	_, err := fmt.Fprintf(opts.Stdout, "finished: %s - %s\n", title, context)
	return err
}
