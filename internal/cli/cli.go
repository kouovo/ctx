// Package cli parses ctx commands and drives the event log.
package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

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

type (
	cmdHelp    struct{}
	cmdNote    struct{ text string }
	cmdCapture struct{}
	cmdPick    struct{}
	cmdNotes   struct{}
	cmdFinish  struct{ title string }
	cmdSelect  struct{ title string }
	cmdSave    struct{ context string }
	cmdShow    struct{}
	cmdList    struct{ all bool }
	cmdInbox   struct{ all bool }
	cmdDone    struct{ index int }
	cmdWrap    struct{}
	cmdReview  struct{}
	cmdStatus  struct{ json bool }
)

func (cmdHelp) isCommand()    {}
func (cmdNote) isCommand()    {}
func (cmdCapture) isCommand() {}
func (cmdPick) isCommand()    {}
func (cmdNotes) isCommand()   {}
func (cmdFinish) isCommand()  {}
func (cmdSelect) isCommand()  {}
func (cmdSave) isCommand()    {}
func (cmdShow) isCommand()    {}
func (cmdList) isCommand()    {}
func (cmdInbox) isCommand()   {}
func (cmdDone) isCommand()    {}
func (cmdWrap) isCommand()    {}
func (cmdReview) isCommand()  {}
func (cmdStatus) isCommand()  {}

const usage = `usage: ctx <command> [args]

  note <text...>        append a line to the inbox
  capture               open rofi to capture a line into the inbox
  pick                  open rofi to select/create a thread (Alt+Enter finishes)
  notes                 open rofi to complete a note or add a new one
  finish [title...]     end a thread (rofi picker when no title)
  start <title...>      select a thread, creating it when missing
  switch <title...>     alias for start
  save <context...>     replace the current thread context
  show                  print the current thread
  list [--all]          list threads newest first (--all includes finished)
  inbox [--all]         list inbox items (--all includes done)
  done <n>              mark the n-th open inbox item done
  wrap                  record learned / stuck / next (three lines on stdin)
  review                print open inbox items and recent learned notes
  status [--json]       print the compact bar status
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
		text, err := oneLine(args[1:])
		if err != nil {
			return nil, fmt.Errorf("note: %w", err)
		}
		return cmdNote{text: text}, nil
	case "capture":
		return cmdCapture{}, nil
	case "pick":
		return cmdPick{}, nil
	case "notes":
		return cmdNotes{}, nil
	case "finish":
		if len(args) == 1 {
			return cmdFinish{}, nil
		}
		title, err := oneLine(args[1:])
		if err != nil {
			return nil, fmt.Errorf("finish: %w", err)
		}
		return cmdFinish{title: title}, nil
	case "start", "switch":
		title, err := oneLine(args[1:])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", args[0], err)
		}
		return cmdSelect{title: title}, nil
	case "save":
		context, err := oneLine(args[1:])
		if err != nil {
			return nil, fmt.Errorf("save: %w", err)
		}
		return cmdSave{context: context}, nil
	case "show":
		return cmdShow{}, nil
	case "list":
		if len(args) == 1 {
			return cmdList{}, nil
		}
		if len(args) == 2 && args[1] == "--all" {
			return cmdList{all: true}, nil
		}
		return nil, fmt.Errorf("list: usage: ctx list [--all]")
	case "inbox":
		if len(args) == 1 {
			return cmdInbox{}, nil
		}
		if len(args) == 2 && args[1] == "--all" {
			return cmdInbox{all: true}, nil
		}
		return nil, fmt.Errorf("inbox: usage: ctx inbox [--all]")
	case "done":
		if len(args) != 2 {
			return nil, fmt.Errorf("done: usage: ctx done <n>")
		}
		n, err := strconv.Atoi(args[1])
		if err != nil || n < 1 {
			return nil, fmt.Errorf("done: invalid index %q", args[1])
		}
		return cmdDone{index: n}, nil
	case "wrap":
		return cmdWrap{}, nil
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
	default:
		return nil, fmt.Errorf("unknown command %q", args[0])
	}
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

func execute(cmd command, opts Options) error {
	switch c := cmd.(type) {
	case cmdHelp:
		_, err := io.WriteString(opts.Stdout, usage)
		return err
	case cmdNote:
		return addNote(c.text, opts)
	case cmdCapture:
		return runCapture(opts)
	case cmdPick:
		return runPick(opts)
	case cmdNotes:
		return runNotes(opts)
	case cmdFinish:
		return runFinish(c.title, opts)
	case cmdSelect:
		return runSelect(c.title, opts)
	case cmdSave:
		return runSave(c.context, opts)
	case cmdShow:
		return runShow(opts)
	case cmdList:
		return runList(c.all, opts)
	case cmdInbox:
		return runInbox(c.all, opts)
	case cmdDone:
		return runDone(c.index, opts)
	case cmdWrap:
		return runWrap(opts)
	case cmdReview:
		return runReview(opts)
	case cmdStatus:
		return runStatus(c.json, opts)
	default:
		panic(fmt.Sprintf("unreachable command %T", cmd))
	}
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
// projected state after it.
func record(opts Options, ev state.Event) (state.State, error) {
	if err := state.AppendEvent(opts.Dir, ev); err != nil {
		return state.State{}, err
	}
	return state.RefreshSnapshot(opts.Dir)
}

// noteLine is the display form of a note: capture time plus text.
func noteLine(note state.Note) string {
	return note.Created.Local().Format("2006-01-02 15:04") + " " + note.Text
}

func addNote(text string, opts Options) error {
	cur, err := load(opts)
	if err != nil {
		return err
	}
	ev := state.Event{
		Time:   opts.Now,
		Type:   state.EventNoteAdded,
		NoteID: state.NextNoteID(cur.state),
		Text:   text,
	}
	if _, err := record(opts, ev); err != nil {
		return err
	}
	_, err = fmt.Fprintf(opts.Stdout, "noted: %s\n", text)
	return err
}

func runCapture(opts Options) error {
	res, err := promptRofi(opts, rofiPrompt{Prompt: "ctx note >"})
	if err != nil {
		return err
	}
	text := normalizeLine(res.Text)
	if text == "" {
		return nil
	}
	return addNote(text, opts)
}

func runPick(opts Options) error {
	cur, err := load(opts)
	if err != nil {
		return err
	}
	res, err := promptRofi(opts, rofiPrompt{
		Prompt:     "ctx thread >",
		Candidates: threadTitles(cur.state),
		CustomKey:  "Alt+Return",
	})
	if err != nil || res.Text == "" {
		return err
	}
	title := normalizeLine(res.Text)
	if title == "" {
		return nil
	}
	if res.Custom {
		return finishThread(title, cur, opts)
	}
	return selectThread(title, cur, opts)
}

// runNotes offers the open inbox items as rofi candidates and accepts free
// input: a candidate match completes that note, any other text adds a new one.
func runNotes(opts Options) error {
	cur, err := load(opts)
	if err != nil {
		return err
	}
	open := state.OpenNotes(cur.state)
	candidates := make([]string, len(open))
	for i, note := range open {
		candidates[i] = noteLine(note)
	}
	res, err := promptRofi(opts, rofiPrompt{
		Prompt:     "ctx note >",
		Candidates: candidates,
	})
	if err != nil || res.Text == "" {
		return err
	}
	chosen := normalizeLine(res.Text)
	if chosen == "" {
		return nil
	}
	if index := slices.Index(candidates, chosen); index >= 0 {
		note := open[index]
		ev := state.Event{Time: opts.Now, Type: state.EventNoteDone, NoteID: note.ID}
		if _, err := record(opts, ev); err != nil {
			return err
		}
		_, err = fmt.Fprintf(opts.Stdout, "done: %s\n", noteLine(note))
		return err
	}
	return addNote(chosen, opts)
}

type rofiPrompt struct {
	Prompt     string
	Candidates []string
	NoCustom   bool
	// CustomKey binds rofi -kb-custom-1 (e.g. "Alt+Return"); pressing it
	// exits with code 10 and sets rofiResult.Custom.
	CustomKey string
}

type rofiResult struct {
	Text   string
	Custom bool
}

func promptRofi(opts Options, req rofiPrompt) (rofiResult, error) {
	args := []string{"-dmenu", "-no-fixed-num-lines", "-p", req.Prompt}
	if req.NoCustom {
		args = append(args, "-no-custom")
	}
	if req.CustomKey != "" {
		args = append(args, "-kb-custom-1", req.CustomKey)
	}
	cmd := exec.Command("rofi", args...)
	if len(req.Candidates) > 0 {
		cmd.Stdin = strings.NewReader(strings.Join(req.Candidates, "\n") + "\n")
	}
	var out strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = opts.Stderr
	custom := false
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return rofiResult{}, fmt.Errorf("run rofi: %w", err)
		}
		switch exitErr.ExitCode() {
		case 1:
			return rofiResult{}, nil // rofi reports cancellation as exit code 1
		case 10:
			custom = true // -kb-custom-1 fired; the selection is still on stdout
		default:
			return rofiResult{}, fmt.Errorf("run rofi: %w", err)
		}
	}
	return rofiResult{Text: strings.TrimRight(out.String(), "\r\n"), Custom: custom}, nil
}

func threadTitles(s state.State) []string {
	summaries := state.Summaries(s)
	titles := make([]string, len(summaries))
	for i, summary := range summaries {
		titles[i] = summary.Title
	}
	return titles
}

func selectThread(title string, cur loaded, opts Options) error {
	ev := state.Event{Time: opts.Now, Type: state.EventThreadSelected, Title: title}
	next, err := record(opts, ev)
	if err != nil {
		return err
	}
	return printThread(opts.Stdout, next, title, opts.Now)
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
		return fmt.Errorf("no current thread: run `ctx start <title>` first")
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

func runList(all bool, opts Options) error {
	cur, err := load(opts)
	if err != nil {
		return err
	}
	summaries := state.Summaries(cur.state)
	if all {
		summaries = state.AllSummaries(cur.state)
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

func runInbox(all bool, opts Options) error {
	cur, err := load(opts)
	if err != nil {
		return err
	}
	notes := state.OpenNotes(cur.state)
	if all {
		notes = cur.state.Notes
	}
	if len(notes) == 0 {
		_, err = fmt.Fprintln(opts.Stdout, "inbox is empty")
		return err
	}
	openIndex := 0
	for _, note := range notes {
		if note.Done {
			if _, err := fmt.Fprintf(opts.Stdout, "[x] %s\n", noteLine(note)); err != nil {
				return err
			}
			continue
		}
		openIndex++
		if _, err := fmt.Fprintf(opts.Stdout, "%d. %s\n", openIndex, noteLine(note)); err != nil {
			return err
		}
	}
	return nil
}

func runDone(index int, opts Options) error {
	cur, err := load(opts)
	if err != nil {
		return err
	}
	open := state.OpenNotes(cur.state)
	if index < 1 || index > len(open) {
		return fmt.Errorf("inbox item %d out of range (have %d)", index, len(open))
	}
	note := open[index-1]
	ev := state.Event{Time: opts.Now, Type: state.EventNoteDone, NoteID: note.ID}
	if _, err := record(opts, ev); err != nil {
		return err
	}
	_, err = fmt.Fprintf(opts.Stdout, "done: %s\n", noteLine(note))
	return err
}

func runWrap(opts Options) error {
	w, err := readWrapAnswers(opts.Stdin, opts.Stderr)
	if err != nil {
		return err
	}
	cur, err := load(opts)
	if err != nil {
		return err
	}
	if w.Learned == "" && w.Stuck == "" && w.Next == "" {
		_, err = fmt.Fprintln(opts.Stdout, "nothing recorded")
		return err
	}
	ev := state.Event{
		Time:    opts.Now,
		Type:    state.EventWrapRecorded,
		Thread:  cur.state.Current,
		Learned: w.Learned,
		Stuck:   w.Stuck,
		Next:    w.Next,
	}
	if _, err := record(opts, ev); err != nil {
		return err
	}
	path, err := state.WriteDailyWrap(opts.Dir, opts.Now, cur.state.Current, w)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(opts.Stdout, "wrote %s\n", path)
	return err
}

func readWrapAnswers(r io.Reader, prompt io.Writer) (state.Wrap, error) {
	scanner := bufio.NewScanner(r)
	ask := func(label string) (string, error) {
		if _, err := fmt.Fprintf(prompt, "%s (optional)> ", label); err != nil {
			return "", err
		}
		if !scanner.Scan() {
			if err := scanner.Err(); err != nil {
				return "", fmt.Errorf("read wrap answer: %w", err)
			}
			return "", nil
		}
		return normalizeLine(scanner.Text()), nil
	}
	var w state.Wrap
	var err error
	if w.Learned, err = ask("learned"); err != nil {
		return state.Wrap{}, err
	}
	if w.Stuck, err = ask("stuck"); err != nil {
		return state.Wrap{}, err
	}
	if w.Next, err = ask("next"); err != nil {
		return state.Wrap{}, err
	}
	return w, nil
}

func runReview(opts Options) error {
	cur, err := load(opts)
	if err != nil {
		return err
	}
	review := state.CollectReview(cur.state, opts.Now, 7)
	if _, err := fmt.Fprintln(opts.Stdout, "== inbox =="); err != nil {
		return err
	}
	if len(review.Inbox) == 0 {
		if _, err := fmt.Fprintln(opts.Stdout, "(empty)"); err != nil {
			return err
		}
	}
	for i, note := range review.Inbox {
		if _, err := fmt.Fprintf(opts.Stdout, "%d. %s\n", i+1, noteLine(note)); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(opts.Stdout, "== learned (last 7 days) =="); err != nil {
		return err
	}
	if len(review.Learned) == 0 {
		if _, err := fmt.Fprintln(opts.Stdout, "(none)"); err != nil {
			return err
		}
	}
	for _, line := range review.Learned {
		if _, err := fmt.Fprintln(opts.Stdout, line); err != nil {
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

func runFinish(title string, opts Options) error {
	cur, err := load(opts)
	if err != nil {
		return err
	}
	if title != "" {
		return finishThread(title, cur, opts)
	}
	candidates := threadTitles(cur.state)
	if len(candidates) == 0 {
		_, err = fmt.Fprintln(opts.Stdout, "no threads")
		return err
	}
	res, err := promptRofi(opts, rofiPrompt{
		Prompt:     "ctx finish >",
		Candidates: candidates,
		NoCustom:   true,
	})
	if err != nil || res.Text == "" {
		return err
	}
	return finishThread(normalizeLine(res.Text), cur, opts)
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
