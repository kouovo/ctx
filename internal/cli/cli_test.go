package cli

import (
	"bytes"
	"encoding/json"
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
		{"unknown"},
	}
	for _, args := range cases {
		if _, err := parse(args); err == nil {
			t.Errorf("parse(%v) succeeded, want error", args)
		}
	}
}
