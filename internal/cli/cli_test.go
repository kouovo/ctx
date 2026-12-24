package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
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
	if !strings.Contains(out.String(), "noted: n1 remember X") {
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
	if !strings.Contains(out.String(), "n1 ") || !strings.Contains(out.String(), "first") {
		t.Fatalf("inbox output = %q", out.String())
	}

	out.Reset()
	mustRun(t, opts, "done", "n1")
	if !strings.Contains(out.String(), "done: ") || !strings.Contains(out.String(), "first") {
		t.Fatalf("done output = %q", out.String())
	}

	out.Reset()
	mustRun(t, opts, "inbox")
	if strings.Contains(out.String(), "first") || !strings.Contains(out.String(), "second") {
		t.Fatalf("inbox after done = %q", out.String())
	}
}

func TestRunDoneKeepsIDsStable(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	for _, text := range []string{"first", "second", "third"} {
		mustRun(t, opts, "note", text)
	}
	mustRun(t, opts, "done", "n1")
	mustRun(t, opts, "done", "n2")

	out.Reset()
	mustRun(t, opts, "inbox")
	if out.String() != "n3 2026-12-19 14:32 third\n" {
		t.Fatalf("inbox = %q", out.String())
	}
}

func TestConcurrentNotesGetDistinctIDs(t *testing.T) {
	const writers = 50
	dir := t.TempDir()
	errs := make(chan error, writers)
	for i := range writers {
		go func() {
			opts := Options{Dir: dir, Now: testNow, Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard}
			errs <- Run([]string{"note", fmt.Sprintf("note %d", i)}, opts)
		}()
	}
	for range writers {
		if err := <-errs; err != nil {
			t.Errorf("note: %v", err)
		}
	}
	s, err := state.LoadState(dir)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if len(s.Notes) != writers {
		t.Fatalf("notes = %d, want %d", len(s.Notes), writers)
	}
}

func TestRunDoneTwiceRecordsOneEvent(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	mustRun(t, opts, "note", "first")
	mustRun(t, opts, "done", "n1")

	out.Reset()
	mustRun(t, opts, "done", "n1")
	if !strings.Contains(out.String(), "already done: n1 ") {
		t.Fatalf("second done output = %q", out.String())
	}
	events, err := state.LoadEvents(dir)
	if err != nil {
		t.Fatalf("LoadEvents: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2", len(events))
	}
}

func TestRunDoneRejectsUnknownID(t *testing.T) {
	opts, _, _ := testOptions(t.TempDir(), "")
	mustRun(t, opts, "note", "first")
	if err := Run([]string{"done", "n9"}, opts); err == nil {
		t.Fatal("done n9 should fail when the note does not exist")
	}
}

func TestRunReviewListsInbox(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	mustRun(t, opts, "note", "open item")

	out.Reset()
	mustRun(t, opts, "review")
	for _, want := range []string{"== inbox ==", "n1 ", "open item"} {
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
		{"done"},
		{"done", "x"},
		{"done", "1"},
		{"done", "n0"},
		{"done", "n01"},
		{"done", "n+1"},
		{"finish"},
		{"pause", "extra"},
		{"status", "--nope"},
		{"list", "--nope"},
		{"inbox", "--nope"},
		{"wrap", "--learned"},
		{"wrap", "--bogus", "x"},
		{"wrap", "--next", "a", "--next", "b"},
		{"stats", "--days"},
		{"stats", "--days", "0"},
		{"stats", "--days", "x"},
		{"stats", "--nope"},
		{"digest", "--nope"},
		{"digest", "--date"},
		{"digest", "--date", "2026/12/19"},
		{"digest", "--sessions"},
		{"digest", "--day", "--week"},
		{"unknown"},
	}
	for _, args := range cases {
		if _, err := parse(args); err == nil {
			t.Errorf("parse(%v) succeeded, want error", args)
		}
	}
}

func TestRunDigestWriteAndIdempotent(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	mustRun(t, opts, "start", "write RFC")
	mustRun(t, opts, "note", "capture one")
	opts.Now = testNow.Add(2 * time.Hour)

	out.Reset()
	mustRun(t, opts, "digest", "--day")
	for _, want := range []string{"### threads", "write RFC", "capture one"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("digest output missing %q: %q", want, out.String())
		}
	}

	out.Reset()
	mustRun(t, opts, "digest", "--day", "--write")
	if !strings.Contains(out.String(), filepath.Join("daily", "2026-12-19.md")) {
		t.Fatalf("digest --write output = %q", out.String())
	}
	dailyPath := filepath.Join(dir, "daily", "2026-12-19.md")
	data, err := os.ReadFile(dailyPath)
	if err != nil {
		t.Fatalf("read daily note: %v", err)
	}
	for _, want := range []string{
		"# 2026-12-19\n",
		"<!-- ctx-digest:start -->\n## digest\n",
		"| write RFC | 1 | 2h00m |",
		"- 14:32 n1 capture one\n",
	} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("daily note missing %q:\n%s", want, string(data))
		}
	}

	mustRun(t, opts, "digest", "--day", "--write")
	if got := countDigestEvents(t, dir, state.DigestDay, "2026-12-19"); got != 1 {
		t.Fatalf("digest_recorded events = %d, want 1 after rerun", got)
	}

	legacy, err := os.OpenFile(dailyPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open daily note: %v", err)
	}
	if _, err := legacy.WriteString("\n## 16:32 - legacy\n- learned: X\n"); err != nil {
		t.Fatalf("append legacy section: %v", err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatalf("close daily note: %v", err)
	}
	mustRun(t, opts, "digest", "--day", "--write")
	data, err = os.ReadFile(dailyPath)
	if err != nil {
		t.Fatalf("read daily note: %v", err)
	}
	if strings.Count(string(data), "## digest") != 1 || !strings.Contains(string(data), "- learned: X") {
		t.Fatalf("daily note after rerun = %q", string(data))
	}
}

func countDigestEvents(t *testing.T, dir string, period state.DigestPeriod, key string) int {
	t.Helper()
	events, err := state.LoadEvents(dir)
	if err != nil {
		t.Fatalf("LoadEvents: %v", err)
	}
	count := 0
	for _, ev := range events {
		if ev.Type == state.EventDigestRecorded && ev.Period == period && ev.Key == key {
			count++
		}
	}
	return count
}

func TestRunDigestSessionsSection(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "| 2026-12-19 | dev-obsidian | 1 | 2 | title | `raw/sessions/p.md` |\n")
	mustRun(t, opts, "digest", "--day", "--sessions", "-")
	if !strings.Contains(out.String(), "### sessions") || !strings.Contains(out.String(), "dev-obsidian") {
		t.Fatalf("digest output = %q", out.String())
	}

	file := filepath.Join(dir, "sessions.md")
	if err := os.WriteFile(file, []byte("from file\n"), 0o644); err != nil {
		t.Fatalf("write sessions file: %v", err)
	}
	out.Reset()
	mustRun(t, opts, "digest", "--day", "--sessions", file)
	if !strings.Contains(out.String(), "from file") {
		t.Fatalf("digest output from file = %q", out.String())
	}

	if err := Run([]string{"digest", "--sessions", filepath.Join(dir, "missing.md")}, opts); err == nil || !strings.Contains(err.Error(), "read sessions section") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunDigestWeekWrite(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	mustRun(t, opts, "digest", "--week", "--date", "2026-12-19", "--write")
	isoYear, isoWeek := time.Date(2026, 12, 14, 0, 0, 0, 0, testNow.Location()).ISOWeek()
	key := fmt.Sprintf("%04d-W%02d", isoYear, isoWeek)
	if !strings.Contains(out.String(), filepath.Join("weekly", key+".md")) {
		t.Fatalf("weekly digest output = %q (key %s)", out.String(), key)
	}
	data, err := os.ReadFile(filepath.Join(dir, "weekly", key+".md"))
	if err != nil {
		t.Fatalf("read weekly digest: %v", err)
	}
	if want := "# " + key + " digest (2026-12-14 .. 2026-12-20)\n\n"; !strings.HasPrefix(string(data), want) {
		t.Fatalf("weekly digest = %q, want prefix %q", string(data), want)
	}
	if got := countDigestEvents(t, dir, state.DigestWeek, key); got != 1 {
		t.Fatalf("weekly digest_recorded events = %d, want 1", got)
	}
}

func TestRunDigestDateOutsideToday(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	mustRun(t, opts, "note", "outside")
	opts.Now = testNow.Add(24 * time.Hour)
	mustRun(t, opts, "digest", "--day", "--date", "2026-12-19")
	if !strings.Contains(out.String(), "outside") {
		t.Fatalf("digest for 2026-12-19 = %q", out.String())
	}
	out.Reset()
	mustRun(t, opts, "digest", "--day", "--date", "2026-12-18")
	if strings.Contains(out.String(), "outside") {
		t.Fatalf("digest for 2026-12-18 should not include next-day notes: %q", out.String())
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

func TestRunPauseClearsCurrentWithoutFinishing(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	mustRun(t, opts, "start", "write RFC")
	mustRun(t, opts, "save", "stuck on auth")

	opts.Now = testNow.Add(10 * time.Minute)
	out.Reset()
	mustRun(t, opts, "pause")
	if !strings.Contains(out.String(), "paused: write RFC") {
		t.Fatalf("pause output = %q", out.String())
	}

	out.Reset()
	mustRun(t, opts, "show")
	if !strings.Contains(out.String(), "no current thread") {
		t.Fatalf("show after pause = %q", out.String())
	}

	out.Reset()
	mustRun(t, opts, "status", "--json")
	var status state.Status
	if err := json.Unmarshal(out.Bytes(), &status); err != nil {
		t.Fatalf("decode status %q: %v", out.String(), err)
	}
	if status.State != "off" || status.Text != "CTX --" {
		t.Fatalf("status after pause = %+v", status)
	}

	out.Reset()
	mustRun(t, opts, "list")
	if !strings.Contains(out.String(), "write RFC - stuck on auth") || !strings.Contains(out.String(), "spent 10m") {
		t.Fatalf("list after pause = %q", out.String())
	}

	out.Reset()
	mustRun(t, opts, "pause")
	if !strings.Contains(out.String(), "no active thread") {
		t.Fatalf("second pause output = %q", out.String())
	}

	opts.Now = testNow.Add(30 * time.Minute)
	out.Reset()
	mustRun(t, opts, "switch", "write RFC")
	if !strings.Contains(out.String(), "stuck on auth") || !strings.Contains(out.String(), "spent 10m") {
		t.Fatalf("switch after pause = %q", out.String())
	}
}

func TestRunInboxAllShowsDoneItems(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	mustRun(t, opts, "note", "first")
	mustRun(t, opts, "note", "second")
	mustRun(t, opts, "done", "n1")

	out.Reset()
	mustRun(t, opts, "inbox", "--all")
	if !strings.Contains(out.String(), "[x] n1 2026-12-19 14:32 first") || !strings.Contains(out.String(), "n2 2026-12-19 14:32 second") {
		t.Fatalf("inbox --all = %q", out.String())
	}

	out.Reset()
	mustRun(t, opts, "inbox")
	if strings.Contains(out.String(), "first") || !strings.Contains(out.String(), "n2 2026-12-19 14:32 second") {
		t.Fatalf("inbox = %q", out.String())
	}
}

func TestRunListTitles(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")

	mustRun(t, opts, "list", "--titles")
	if out.String() != "" {
		t.Fatalf("empty list --titles = %q", out.String())
	}

	mustRun(t, opts, "start", "keep")
	opts.Now = testNow.Add(time.Minute)
	mustRun(t, opts, "start", "drop")
	mustRun(t, opts, "finish", "keep")

	out.Reset()
	mustRun(t, opts, "list", "--titles")
	if out.String() != "drop\n" {
		t.Fatalf("list --titles = %q", out.String())
	}

	out.Reset()
	mustRun(t, opts, "list", "--all", "--titles")
	if out.String() != "drop\nkeep\n" {
		t.Fatalf("list --all --titles = %q", out.String())
	}
}

func TestCommandsAppendEvents(t *testing.T) {
	dir := t.TempDir()
	opts, _, _ := testOptions(dir, "")
	mustRun(t, opts, "note", "first")
	mustRun(t, opts, "start", "write RFC")
	mustRun(t, opts, "save", "stuck on auth")
	mustRun(t, opts, "done", "n1")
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
	if !strings.Contains(out.String(), "n1 2026-12-19 14:30 first") {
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

func TestRunStats(t *testing.T) {
	dir := t.TempDir()
	opts, out, _ := testOptions(dir, "")
	mustRun(t, opts, "start", "write RFC")

	opts.Now = testNow.Add(time.Hour)
	mustRun(t, opts, "start", "auth")

	out.Reset()
	mustRun(t, opts, "stats", "--json")
	var stats state.Stats
	if err := json.Unmarshal(out.Bytes(), &stats); err != nil {
		t.Fatalf("decode stats %q: %v", out.String(), err)
	}
	if stats.Days != 7 || stats.Switches != 1 || stats.ThreadsTouched != 2 {
		t.Fatalf("stats = %+v", stats)
	}
	if len(stats.TopThreads) != 2 || stats.TopThreads[0].Title != "auth" {
		t.Fatalf("top threads = %+v", stats.TopThreads)
	}

	out.Reset()
	mustRun(t, opts, "stats", "--days", "1")
	for _, want := range []string{"last 1 days", "context switches: 1", "top threads: auth (1)"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("stats output missing %q: %q", want, out.String())
		}
	}
}

func TestThreadNotesStayInTheirThread(t *testing.T) {
	opts, out, _ := testOptions(t.TempDir(), "")
	run := func(args ...string) string {
		t.Helper()
		out.Reset()
		mustRun(t, opts, args...)
		return out.String()
	}
	run("note", "public one")
	run("start", "A")
	run("note", "--thread", "private a")
	run("start", "B")
	run("note", "--thread", "private b")

	if got := run("inbox"); !strings.Contains(got, "public one") || strings.Contains(got, "private") {
		t.Fatalf("inbox = %q", got)
	}
	if got := run("inbox", "--thread"); got != "n3 2026-12-19 14:32 private b\n" {
		t.Fatalf("thread inbox = %q", got)
	}

	var status state.Status
	if err := json.Unmarshal([]byte(run("status", "--json")), &status); err != nil {
		t.Fatal(err)
	}
	if status.Inbox != 1 || status.ThreadNotes != 1 {
		t.Fatalf("status = %+v", status)
	}
	if got := run("stats"); !strings.Contains(got, "captures: 3, open inbox: 1") {
		t.Fatalf("stats = %q", got)
	}
	if got := run("digest"); !strings.Contains(got, "n2 (A) private a") || !strings.Contains(got, "1 inbox open at end") {
		t.Fatalf("digest = %q", got)
	}

	run("done", "n3")
	if got := run("inbox", "--thread", "--all"); !strings.HasPrefix(got, "[x] n3 ") {
		t.Fatalf("thread inbox --all = %q", got)
	}

	// An open note of a finished thread must still surface in review.
	run("finish", "A")
	review := run("review")
	if !strings.Contains(review, "== thread: A ==\nn2 ") || strings.Contains(review, "thread: B") {
		t.Fatalf("review = %q", review)
	}
}

func TestThreadNotesNeedCurrentThread(t *testing.T) {
	opts, _, _ := testOptions(t.TempDir(), "")
	for _, args := range [][]string{{"note", "--thread", "x"}, {"inbox", "--thread"}} {
		if err := Run(args, opts); !errors.Is(err, errNoCurrentThread) {
			t.Fatalf("Run(%v) = %v, want errNoCurrentThread", args, err)
		}
	}
}

func TestCreateKeepsCurrentThreadAndTimer(t *testing.T) {
	opts, out, _ := testOptions(t.TempDir(), "")
	run := func(args ...string) string {
		t.Helper()
		out.Reset()
		mustRun(t, opts, args...)
		return out.String()
	}
	run("start", "A")
	opts.Now = testNow.Add(10 * time.Minute)
	if got := run("create", "B"); got != "created: B\n" {
		t.Fatalf("create = %q", got)
	}
	if got := run("create", "B"); got != "already exists: B\n" {
		t.Fatalf("second create = %q", got)
	}
	run("finish", "B")
	if got := run("create", "B"); got != "reopened: B\n" {
		t.Fatalf("create after finish = %q", got)
	}
	if got := run("show"); !strings.HasPrefix(got, "A\n") || !strings.Contains(got, "current 10m00s") {
		t.Fatalf("show = %q", got)
	}
	if got := run("list", "--titles"); got != "B\nA\n" {
		t.Fatalf("titles = %q", got)
	}
	if got := run("stats"); !strings.Contains(got, "context switches: 0") {
		t.Fatalf("stats = %q", got)
	}
	events, err := state.LoadEvents(opts.Dir)
	if err != nil || len(events) != 4 {
		t.Fatalf("events = %d, %v; want 4 (repeated create records nothing)", len(events), err)
	}
}
