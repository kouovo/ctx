// Package cli parses ctx commands and drives the state store.
package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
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
	cmdSelect  struct{ title string }
	cmdSave    struct{ context string }
	cmdShow    struct{}
	cmdList    struct{}
	cmdInbox   struct{}
	cmdDone    struct{ index int }
	cmdWrap    struct{}
	cmdReview  struct{}
	cmdStatus  struct{ json bool }
)

func (cmdHelp) isCommand()    {}
func (cmdNote) isCommand()    {}
func (cmdCapture) isCommand() {}
func (cmdPick) isCommand()    {}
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
  pick                  open rofi to select or create a thread
  start <title...>      select a thread, creating it when missing
  switch <title...>     alias for start
  save <context...>     replace the current thread context
  show                  print the current thread
  list                  list threads newest first
  inbox                 list open inbox items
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
		return cmdList{}, nil
	case "inbox":
		return cmdInbox{}, nil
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
		if err := state.AppendInbox(opts.Dir, opts.Now, c.text); err != nil {
			return err
		}
		_, err := fmt.Fprintf(opts.Stdout, "noted: %s\n", c.text)
		return err
	case cmdCapture:
		return runCapture(opts)
	case cmdPick:
		return runPick(opts)
	case cmdSelect:
		return runSelect(c.title, opts)
	case cmdSave:
		return runSave(c.context, opts)
	case cmdShow:
		return runShow(opts)
	case cmdList:
		return runList(opts)
	case cmdInbox:
		return runInbox(opts)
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

func runCapture(opts Options) error {
	text, err := promptRofi(opts, "ctx note >", nil)
	if err != nil || text == "" {
		return err
	}
	if err := state.AppendInbox(opts.Dir, opts.Now, text); err != nil {
		return err
	}
	_, err = fmt.Fprintf(opts.Stdout, "noted: %s\n", text)
	return err
}

func runPick(opts Options) error {
	s, err := state.Load(opts.Dir)
	if err != nil {
		return err
	}
	candidates := make([]string, 0, len(s.Threads))
	for _, summary := range state.Summaries(s) {
		candidates = append(candidates, summary.Title)
	}
	title, err := promptRofi(opts, "ctx thread >", candidates)
	if err != nil || title == "" {
		return err
	}
	return runSelect(title, opts)
}

func promptRofi(opts Options, prompt string, candidates []string) (string, error) {
	cmd := exec.Command("rofi", "-dmenu", "-no-fixed-num-lines", "-p", prompt)
	if len(candidates) > 0 {
		cmd.Stdin = strings.NewReader(strings.Join(candidates, "\n") + "\n")
	}
	var out strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = opts.Stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return "", nil // rofi reports cancellation as exit code 1
		}
		return "", fmt.Errorf("run rofi: %w", err)
	}
	return normalizeLine(out.String()), nil
}

func runSelect(title string, opts Options) error {
	s, err := state.Load(opts.Dir)
	if err != nil {
		return err
	}
	s = state.SelectThread(s, title, opts.Now)
	if err := state.Save(opts.Dir, s); err != nil {
		return err
	}
	return printThread(opts.Stdout, s, title)
}

func runSave(context string, opts Options) error {
	s, err := state.Load(opts.Dir)
	if err != nil {
		return err
	}
	s, err = state.SaveContext(s, context, opts.Now)
	if errors.Is(err, state.ErrNoCurrentThread) {
		return fmt.Errorf("%w: run `ctx start <title>` first", err)
	}
	if err != nil {
		return err
	}
	if err := state.Save(opts.Dir, s); err != nil {
		return err
	}
	_, err = fmt.Fprintf(opts.Stdout, "saved: %s\n", context)
	return err
}

func runShow(opts Options) error {
	s, err := state.Load(opts.Dir)
	if err != nil {
		return err
	}
	title, _, ok := state.CurrentThread(s)
	if !ok {
		_, err = fmt.Fprintln(opts.Stdout, "no current thread")
		return err
	}
	return printThread(opts.Stdout, s, title)
}

func printThread(w io.Writer, s state.State, title string) error {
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
	_, err := fmt.Fprintf(w, "updated %s\n", thread.Updated.Local().Format("2006-01-02 15:04"))
	return err
}

func runList(opts Options) error {
	s, err := state.Load(opts.Dir)
	if err != nil {
		return err
	}
	summaries := state.Summaries(s)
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
		if _, err := fmt.Fprintf(opts.Stdout, "%s %s - %s (%s)\n",
			mark, summary.Title, context, summary.Thread.Updated.Local().Format("2006-01-02 15:04")); err != nil {
			return err
		}
	}
	return nil
}

func runInbox(opts Options) error {
	items, err := state.OpenInbox(opts.Dir)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		_, err = fmt.Fprintln(opts.Stdout, "inbox is empty")
		return err
	}
	for i, item := range items {
		if _, err := fmt.Fprintf(opts.Stdout, "%d. %s\n", i+1, item.Body); err != nil {
			return err
		}
	}
	return nil
}

func runDone(index int, opts Options) error {
	body, err := state.CompleteInbox(opts.Dir, index)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(opts.Stdout, "done: %s\n", body)
	return err
}

func runWrap(opts Options) error {
	w, err := readWrapAnswers(opts.Stdin, opts.Stderr)
	if err != nil {
		return err
	}
	s, err := state.Load(opts.Dir)
	if err != nil {
		return err
	}
	path, err := state.AppendWrap(opts.Dir, opts.Now, s.Current, w)
	if err != nil {
		return err
	}
	if path == "" {
		_, err = fmt.Fprintln(opts.Stdout, "nothing recorded")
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
	review, err := state.CollectReview(opts.Dir, opts.Now, 7)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(opts.Stdout, "== inbox =="); err != nil {
		return err
	}
	if len(review.Inbox) == 0 {
		if _, err := fmt.Fprintln(opts.Stdout, "(empty)"); err != nil {
			return err
		}
	}
	for i, item := range review.Inbox {
		if _, err := fmt.Fprintf(opts.Stdout, "%d. %s\n", i+1, item.Body); err != nil {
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
	s, err := state.Load(opts.Dir)
	if err != nil {
		return err
	}
	items, err := state.OpenInbox(opts.Dir)
	if err != nil {
		return err
	}
	status := state.BuildStatus(s, len(items))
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
