package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"ctx/internal/state"
)

var testNow = time.Date(2026, 12, 19, 14, 32, 0, 0, time.FixedZone("CST", 8*60*60))

func testOptions(dir, stdin string) (Options, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	return Options{
		Dir:    dir,
		Now:    testNow,
		Stdin:  strings.NewReader(stdin),
		Stdout: &out,
		Stderr: &errOut,
	}, &out, &errOut
}

func mustRun(t *testing.T, opts Options, args ...string) {
	t.Helper()
	if err := Run(args, opts); err != nil {
		t.Fatalf("Run(%v): %v", args, err)
	}
}

func TestRunNoteThreadStatus(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")

	mustRun(t, opts, "note", "remember", "X")
	if !strings.Contains(out.String(), "noted: remember X") {
		t.Fatalf("note output = %q", out.String())
	}

	out.Reset()
	mustRun(t, opts, "start", "write RFC")
	if !strings.Contains(out.String(), "write RFC") || !strings.Contains(out.String(), "(no context yet)") {
		t.Fatalf("start output = %q", out.String())
	}

	out.Reset()
	opts.Now = testNow.Add(time.Minute)
	mustRun(t, opts, "save", "stuck on auth | next: read auth handler")
	if !strings.Contains(out.String(), "saved: stuck on auth | next: read auth handler") {
		t.Fatalf("save output = %q", out.String())
	}

	out.Reset()
	mustRun(t, opts, "show")
	if !strings.Contains(out.String(), "stuck on auth | next: read auth handler") {
		t.Fatalf("show output = %q", out.String())
	}

	out.Reset()
	mustRun(t, opts, "status", "--json")
	var status state.Status
	if err := json.Unmarshal(out.Bytes(), &status); err != nil {
		t.Fatalf("decode status %q: %v", out.String(), err)
	}
	if status.State != "active" || status.Title != "write RFC" || status.Inbox != 1 {
		t.Fatalf("status = %+v", status)
	}
	if !strings.Contains(status.Text, "CTX write RFC") || !strings.Contains(status.Text, "+1") {
		t.Fatalf("status text = %q", status.Text)
	}

	out.Reset()
	mustRun(t, opts, "switch", "write RFC")
	if !strings.Contains(out.String(), "stuck on auth") {
		t.Fatalf("switch should print saved context, got %q", out.String())
	}
}

func TestRunInboxAndDone(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	mustRun(t, opts, "note", "first")
	mustRun(t, opts, "note", "second")

	out.Reset()
	mustRun(t, opts, "inbox")
	if !strings.Contains(out.String(), "1. ") || !strings.Contains(out.String(), "first") {
		t.Fatalf("inbox output = %q", out.String())
	}

	out.Reset()
	mustRun(t, opts, "done", "1")
	if !strings.Contains(out.String(), "done: ") || !strings.Contains(out.String(), "first") {
		t.Fatalf("done output = %q", out.String())
	}

	out.Reset()
	mustRun(t, opts, "inbox")
	if strings.Contains(out.String(), "first") || !strings.Contains(out.String(), "second") {
		t.Fatalf("inbox after done = %q", out.String())
	}
}

func TestRunWrapAndReview(t *testing.T) {
	dir := t.TempDir()
	opts, out, errOut := testOptions(dir, "learned X\nstuck Y\nnext Z\n")
	mustRun(t, opts, "start", "write RFC")
	mustRun(t, opts, "wrap")
	if !strings.Contains(out.String(), "wrote ") {
		t.Fatalf("wrap output = %q (stderr %q)", out.String(), errOut.String())
	}
	if !strings.Contains(errOut.String(), "learned") {
		t.Fatalf("wrap prompts = %q", errOut.String())
	}

	out.Reset()
	mustRun(t, opts, "review")
	for _, want := range []string{"learned X", "2026-12-19"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("review output missing %q: %q", want, out.String())
		}
	}
}

func installFakeRofi(t *testing.T, output string, exitCode int) (argsFile, stdinFile string) {
	t.Helper()
	bin := t.TempDir()
	argsFile = filepath.Join(bin, "args")
	stdinFile = filepath.Join(bin, "stdin")
	script := `#!/bin/sh
printf '%s\n' "$*" > "$FAKE_ROFI_ARGS"
cat > "$FAKE_ROFI_STDIN"
printf '%s' "$FAKE_ROFI_OUTPUT"
exit "$FAKE_ROFI_EXIT"
`
	if err := os.WriteFile(filepath.Join(bin, "rofi"), []byte(script), 0o755); err != nil {
		t.Fatalf("write fake rofi: %v", err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_ROFI_ARGS", argsFile)
	t.Setenv("FAKE_ROFI_STDIN", stdinFile)
	t.Setenv("FAKE_ROFI_OUTPUT", output)
	t.Setenv("FAKE_ROFI_EXIT", strconv.Itoa(exitCode))
	return argsFile, stdinFile
}

func TestRunNotesCompletesSelectedNote(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	mustRun(t, opts, "note", "first")
	mustRun(t, opts, "note", "second")
	argsFile, stdinFile := installFakeRofi(t, "2026-12-19 14:32 second\n", 0)

	out.Reset()
	mustRun(t, opts, "notes")
	if !strings.Contains(out.String(), "done: 2026-12-19 14:32 second") {
		t.Fatalf("notes output = %q", out.String())
	}
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read args: %v", err)
	}
	if strings.Contains(string(args), "-no-custom") || !strings.Contains(string(args), "ctx note >") {
		t.Fatalf("rofi args = %q", string(args))
	}
	stdin, err := os.ReadFile(stdinFile)
	if err != nil {
		t.Fatalf("read stdin: %v", err)
	}
	for _, want := range []string{"first", "second"} {
		if !strings.Contains(string(stdin), want) {
			t.Fatalf("rofi stdin missing %q: %q", want, string(stdin))
		}
	}

	out.Reset()
	mustRun(t, opts, "inbox")
	if !strings.Contains(out.String(), "first") || strings.Contains(out.String(), "second") {
		t.Fatalf("inbox after notes = %q", out.String())
	}
}

func TestRunNotesCancelKeepsInbox(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	mustRun(t, opts, "note", "keep")
	installFakeRofi(t, "", 1)

	out.Reset()
	mustRun(t, opts, "notes")
	if out.String() != "" {
		t.Fatalf("cancel output = %q", out.String())
	}
	out.Reset()
	mustRun(t, opts, "inbox")
	if !strings.Contains(out.String(), "keep") {
		t.Fatalf("inbox after cancel = %q", out.String())
	}
}

func TestRunNotesEmptyInboxAddsNewNote(t *testing.T) {
	opts, out, _ := testOptions(t.TempDir(), "")
	installFakeRofi(t, "brand new idea\n", 0)
	mustRun(t, opts, "notes")
	if !strings.Contains(out.String(), "noted: brand new idea") {
		t.Fatalf("empty notes output = %q", out.String())
	}
	out.Reset()
	mustRun(t, opts, "inbox")
	if !strings.Contains(out.String(), "brand new idea") {
		t.Fatalf("inbox after notes = %q", out.String())
	}
}

func TestRunNotesAddsUnmatchedInputAsNewNote(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	mustRun(t, opts, "note", "keep")
	argsFile, stdinFile := installFakeRofi(t, "  new   idea  \n", 0)

	out.Reset()
	mustRun(t, opts, "notes")
	if !strings.Contains(out.String(), "noted: new idea") {
		t.Fatalf("notes output = %q", out.String())
	}
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read args: %v", err)
	}
	if strings.Contains(string(args), "-no-custom") {
		t.Fatalf("rofi args = %q", string(args))
	}
	stdin, err := os.ReadFile(stdinFile)
	if err != nil {
		t.Fatalf("read stdin: %v", err)
	}
	if !strings.Contains(string(stdin), "keep") {
		t.Fatalf("rofi stdin missing %q: %q", "keep", string(stdin))
	}

	out.Reset()
	mustRun(t, opts, "inbox")
	if !strings.Contains(out.String(), "1. 2026-12-19 14:32 keep") || !strings.Contains(out.String(), "2. 2026-12-19 14:32 new idea") {
		t.Fatalf("inbox after notes = %q", out.String())
	}
}

func TestRunSaveWithoutThreadFails(t *testing.T) {
	opts, _, _ := testOptions(t.TempDir(), "")
	err := Run([]string{"save", "context"}, opts)
	if err == nil || !strings.Contains(err.Error(), "no current thread") {
		t.Fatalf("err = %v", err)
	}
}

func TestParseRejectsBadInput(t *testing.T) {
	cases := [][]string{
		{"note"},
		{"start"},
		{"save"},
		{"done", "x"},
		{"done", "0"},
		{"status", "--nope"},
		{"list", "--nope"},
		{"inbox", "--nope"},
		{"unknown"},
	}
	for _, args := range cases {
		if _, err := parse(args); err == nil {
			t.Errorf("parse(%v) succeeded, want error", args)
		}
	}
}

func TestRunFinishNamedThreadClearsCurrent(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	mustRun(t, opts, "start", "write RFC")
	mustRun(t, opts, "save", "stuck on auth")

	out.Reset()
	mustRun(t, opts, "finish", "write", "RFC")
	if !strings.Contains(out.String(), "finished: write RFC - stuck on auth") {
		t.Fatalf("finish output = %q", out.String())
	}

	out.Reset()
	mustRun(t, opts, "show")
	if !strings.Contains(out.String(), "no current thread") {
		t.Fatalf("show after finish = %q", out.String())
	}

	out.Reset()
	mustRun(t, opts, "list")
	if !strings.Contains(out.String(), "no threads") {
		t.Fatalf("list after finish = %q", out.String())
	}

	out.Reset()
	mustRun(t, opts, "list", "--all")
	if !strings.Contains(out.String(), "write RFC - stuck on auth (finished ") {
		t.Fatalf("list --all after finish = %q", out.String())
	}

	mustRun(t, opts, "start", "write RFC")
	out.Reset()
	mustRun(t, opts, "list")
	if !strings.Contains(out.String(), "write RFC - stuck on auth") {
		t.Fatalf("list after reopening = %q", out.String())
	}

	err := Run([]string{"finish", "missing"}, opts)
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunInboxAllShowsDoneItems(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	mustRun(t, opts, "note", "first")
	mustRun(t, opts, "note", "second")
	mustRun(t, opts, "done", "1")

	out.Reset()
	mustRun(t, opts, "inbox", "--all")
	if !strings.Contains(out.String(), "[x] 2026-12-19 14:32 first") || !strings.Contains(out.String(), "1. 2026-12-19 14:32 second") {
		t.Fatalf("inbox --all = %q", out.String())
	}

	out.Reset()
	mustRun(t, opts, "inbox")
	if strings.Contains(out.String(), "first") || !strings.Contains(out.String(), "1. 2026-12-19 14:32 second") {
		t.Fatalf("inbox = %q", out.String())
	}
}

func TestRunFinishPicksThreadWithRofi(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	mustRun(t, opts, "start", "keep")
	mustRun(t, opts, "start", "drop")
	argsFile, stdinFile := installFakeRofi(t, "keep\n", 0)

	out.Reset()
	mustRun(t, opts, "finish")
	if !strings.Contains(out.String(), "finished: keep - (no context)") {
		t.Fatalf("finish output = %q", out.String())
	}
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read args: %v", err)
	}
	if !strings.Contains(string(args), "-no-custom") || !strings.Contains(string(args), "ctx finish >") {
		t.Fatalf("rofi args = %q", string(args))
	}
	stdin, err := os.ReadFile(stdinFile)
	if err != nil {
		t.Fatalf("read stdin: %v", err)
	}
	for _, want := range []string{"keep", "drop"} {
		if !strings.Contains(string(stdin), want) {
			t.Fatalf("rofi stdin missing %q: %q", want, string(stdin))
		}
	}

	out.Reset()
	mustRun(t, opts, "show")
	if !strings.Contains(out.String(), "drop") {
		t.Fatalf("show after finish = %q", out.String())
	}
}

func TestRunFinishWithoutThreads(t *testing.T) {
	opts, out, _ := testOptions(t.TempDir(), "")
	mustRun(t, opts, "finish")
	if !strings.Contains(out.String(), "no threads") {
		t.Fatalf("finish output = %q", out.String())
	}
}

func TestRunPickSelectsThread(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	mustRun(t, opts, "start", "a")
	mustRun(t, opts, "start", "b")
	installFakeRofi(t, "a\n", 0)

	out.Reset()
	mustRun(t, opts, "pick")
	if !strings.Contains(out.String(), "a") {
		t.Fatalf("pick output = %q", out.String())
	}
	out.Reset()
	mustRun(t, opts, "show")
	if !strings.Contains(out.String(), "a") {
		t.Fatalf("show after pick = %q", out.String())
	}
}

func TestRunPickAltEnterFinishesThread(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	mustRun(t, opts, "start", "write RFC")
	mustRun(t, opts, "start", "keep")
	argsFile, _ := installFakeRofi(t, "write RFC\n", 10)

	out.Reset()
	mustRun(t, opts, "pick")
	if !strings.Contains(out.String(), "finished: write RFC - (no context)") {
		t.Fatalf("pick alt-enter output = %q", out.String())
	}
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read args: %v", err)
	}
	if !strings.Contains(string(args), "-kb-custom-1 Alt+Return") {
		t.Fatalf("rofi args = %q", string(args))
	}

	out.Reset()
	mustRun(t, opts, "list")
	if !strings.Contains(out.String(), "keep") || strings.Contains(out.String(), "write RFC") {
		t.Fatalf("list after alt-enter = %q", out.String())
	}
}

func TestRunPickCancelKeepsThreads(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	mustRun(t, opts, "start", "a")
	installFakeRofi(t, "", 1)

	out.Reset()
	mustRun(t, opts, "pick")
	if out.String() != "" {
		t.Fatalf("cancel output = %q", out.String())
	}
	out.Reset()
	mustRun(t, opts, "list")
	if !strings.Contains(out.String(), "a") {
		t.Fatalf("list after cancel = %q", out.String())
	}
}

func TestCommandsAppendEvents(t *testing.T) {
	dir := t.TempDir()
	opts, _, _ := testOptions(dir, "")
	mustRun(t, opts, "note", "first")
	mustRun(t, opts, "start", "write RFC")
	mustRun(t, opts, "save", "stuck on auth")
	mustRun(t, opts, "done", "1")
	mustRun(t, opts, "finish", "write RFC")

	events, err := state.LoadEvents(dir)
	if err != nil {
		t.Fatalf("LoadEvents: %v", err)
	}
	var types []string
	for _, ev := range events {
		types = append(types, ev.Type)
	}
	want := []string{
		state.EventNoteAdded,
		state.EventThreadSelected,
		state.EventContextSaved,
		state.EventNoteDone,
		state.EventThreadFinished,
	}
	if strings.Join(types, ",") != strings.Join(want, ",") {
		t.Fatalf("event types = %v, want %v", types, want)
	}
	for _, name := range []string{"state.json", "inbox.md"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s should not be written", name)
		}
	}
}

func TestRunMigratesLegacyOnFirstUse(t *testing.T) {
	dir := t.TempDir()
	legacyState := `{"current":"t","threads":{"t":{"context":"c","updated":"2026-12-19T14:32:00+08:00"}}}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(legacyState), 0o644); err != nil {
		t.Fatalf("write legacy state: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "inbox.md"), []byte("- [ ] 2026-12-19 14:30 first\n"), 0o644); err != nil {
		t.Fatalf("write legacy inbox: %v", err)
	}
	opts, out, _ := testOptions(dir, "")

	mustRun(t, opts, "inbox")
	if !strings.Contains(out.String(), "1. 2026-12-19 14:30 first") {
		t.Fatalf("inbox after migration = %q", out.String())
	}
	out.Reset()
	mustRun(t, opts, "status")
	if !strings.Contains(out.String(), "CTX t | c | +1") {
		t.Fatalf("status after migration = %q", out.String())
	}
	for _, name := range []string{"state.json.legacy", "inbox.md.legacy", "events.jsonl"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s missing: %v", name, err)
		}
	}
}

func TestSnapshotAndTailReplayThroughCommands(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	mustRun(t, opts, "note", "first")
	if _, err := os.Stat(filepath.Join(dir, "snapshot.json")); err != nil {
		t.Fatalf("snapshot.json missing after write: %v", err)
	}

	// Another writer appends an event without refreshing the snapshot.
	if err := state.AppendEvent(dir, state.Event{
		Time:   testNow,
		Type:   state.EventNoteAdded,
		NoteID: "n2",
		Text:   "from elsewhere",
	}); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}
	out.Reset()
	mustRun(t, opts, "inbox")
	if !strings.Contains(out.String(), "first") || !strings.Contains(out.String(), "from elsewhere") {
		t.Fatalf("inbox after external append = %q", out.String())
	}
}

func TestShowListStatusReportTime(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	mustRun(t, opts, "start", "write RFC")
	mustRun(t, opts, "save", "stuck on auth")
	opts.Now = testNow.Add(90 * time.Minute)

	out.Reset()
	mustRun(t, opts, "show")
	if !strings.Contains(out.String(), "spent 1h30m (current 1h30m)") {
		t.Fatalf("show output = %q", out.String())
	}

	out.Reset()
	mustRun(t, opts, "list")
	if !strings.Contains(out.String(), "spent 1h30m") {
		t.Fatalf("list output = %q", out.String())
	}

	out.Reset()
	mustRun(t, opts, "status", "--json")
	var status state.Status
	if err := json.Unmarshal(out.Bytes(), &status); err != nil {
		t.Fatalf("decode status %q: %v", out.String(), err)
	}
	if status.Elapsed != "01:30" || status.Spent != "01:30" {
		t.Fatalf("status time = %+v", status)
	}
}
