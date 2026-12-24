package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 19, 14, 32, 0, 0, time.FixedZone("CST", 8*60*60))

func mustProject(t *testing.T, events []Event) State {
	t.Helper()
	s, err := Project(events)
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	return s
}

func TestProjectReplaysEventLog(t *testing.T) {
	t1 := testNow
	t2 := testNow.Add(time.Minute)
	t3 := testNow.Add(2 * time.Minute)
	events := []Event{
		{Time: t1, Type: EventThreadSelected, Title: "write RFC"},
		{Time: t1, Type: EventContextSaved, Title: "write RFC", Context: "stuck on auth"},
		{Time: t1, Type: EventNoteAdded, NoteID: "n1", Text: "first"},
		{Time: t1, Type: EventNoteAdded, NoteID: "n2", Text: "second"},
		{Time: t2, Type: EventNoteDone, NoteID: "n1"},
		{Time: t2, Type: EventThreadSelected, Title: "keep"},
		{Time: t3, Type: EventThreadFinished, Title: "keep"},
	}
	s := mustProject(t, events)
	if s.Current != "" {
		t.Fatalf("current = %q, want empty after finishing the current thread", s.Current)
	}
	thread := s.Threads["write RFC"]
	if thread.Context != "stuck on auth" || !thread.Updated.Equal(t1) {
		t.Fatalf("write RFC thread = %+v", thread)
	}
	if !s.Threads["keep"].Finished.Equal(t3) {
		t.Fatalf("keep thread = %+v", s.Threads["keep"])
	}
	if len(s.Notes) != 2 || !s.Notes[0].Done || s.Notes[1].Done {
		t.Fatalf("notes = %+v", s.Notes)
	}
	if !s.Notes[0].DoneAt.Equal(t2) || s.Notes[0].Text != "first" {
		t.Fatalf("first note = %+v", s.Notes[0])
	}
	open := OpenNotes(s.Notes)
	if len(open) != 1 || open[0].ID != "n2" {
		t.Fatalf("open notes = %+v", open)
	}
	if NextNoteID(s) != "n3" {
		t.Fatalf("next id = %q", NextNoteID(s))
	}
}

func TestSelectReopensFinishedThread(t *testing.T) {
	finished := mustProject(t, []Event{
		{Time: testNow, Type: EventThreadSelected, Title: "b"},
		{Time: testNow.Add(time.Minute), Type: EventThreadFinished, Title: "b"},
	})
	if len(Summaries(finished)) != 0 {
		t.Fatalf("summaries after finish = %+v", Summaries(finished))
	}
	reopened := mustProject(t, []Event{
		{Time: testNow, Type: EventThreadSelected, Title: "b"},
		{Time: testNow.Add(time.Minute), Type: EventThreadFinished, Title: "b"},
		{Time: testNow.Add(2 * time.Minute), Type: EventThreadSelected, Title: "b"},
	})
	if !reopened.Threads["b"].Finished.IsZero() || reopened.Current != "b" {
		t.Fatalf("reopened state = %+v", reopened)
	}
}

func TestFinishIsIdempotentAndKeepsThread(t *testing.T) {
	s := mustProject(t, []Event{
		{Time: testNow, Type: EventThreadSelected, Title: "a"},
		{Time: testNow, Type: EventThreadSelected, Title: "b"},
		{Time: testNow.Add(time.Minute), Type: EventThreadFinished, Title: "a"},
	})
	if s.Current != "b" {
		t.Fatalf("current = %q, want b", s.Current)
	}
	again, err := Apply(s, Event{Time: testNow.Add(time.Hour), Type: EventThreadFinished, Title: "a"})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !again.Threads["a"].Finished.Equal(testNow.Add(time.Minute)) {
		t.Fatalf("finished = %v", again.Threads["a"].Finished)
	}
	active := Summaries(again)
	if len(active) != 1 || active[0].Title != "b" {
		t.Fatalf("active summaries = %+v", active)
	}
	if all := AllSummaries(again); len(all) != 2 {
		t.Fatalf("all summaries = %+v", all)
	}
	if _, err := Apply(s, Event{Time: testNow, Type: EventThreadFinished, Title: "missing"}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("err = %v", err)
	}
}

func TestPauseClosesSegmentAndResumes(t *testing.T) {
	t0 := testNow
	t1 := t0.Add(10 * time.Minute)
	t2 := t0.Add(25 * time.Minute)
	s := mustProject(t, []Event{
		{Time: t0, Type: EventThreadSelected, Title: "A"},
		{Time: t1, Type: EventThreadPaused},
	})
	if s.Current != "" || !s.ActiveSince.IsZero() {
		t.Fatalf("paused state: current=%q since=%v", s.Current, s.ActiveSince)
	}
	if got := ThreadSpent(s, "A", t2); got != 10*time.Minute {
		t.Fatalf("A spent while paused = %v, want 10m", got)
	}
	if got := len(Summaries(s)); got != 1 {
		t.Fatalf("paused thread should stay active, summaries=%d", got)
	}

	resumed := mustProject(t, []Event{
		{Time: t0, Type: EventThreadSelected, Title: "A"},
		{Time: t1, Type: EventThreadPaused},
		{Time: t2, Type: EventThreadSelected, Title: "A"},
	})
	if resumed.Current != "A" || !resumed.ActiveSince.Equal(t2) {
		t.Fatalf("resumed state = %+v", resumed)
	}
	later := t2.Add(5 * time.Minute)
	if got := CurrentElapsed(resumed, later); got != 5*time.Minute {
		t.Fatalf("current elapsed after resume = %v, want 5m", got)
	}
	if got := ThreadSpent(resumed, "A", later); got != 15*time.Minute {
		t.Fatalf("A total after resume = %v, want 15m", got)
	}
	if got := CollectStats([]Event{
		{Time: t0, Type: EventThreadSelected, Title: "A"},
		{Time: t1, Type: EventThreadPaused},
		{Time: t2, Type: EventThreadSelected, Title: "A"},
	}, later, 1).Switches; got != 0 {
		t.Fatalf("resuming after pause counted %d switches, want 0", got)
	}
}

func TestPauseIsIdempotent(t *testing.T) {
	s := mustProject(t, []Event{
		{Time: testNow, Type: EventThreadSelected, Title: "A"},
		{Time: testNow.Add(time.Minute), Type: EventThreadPaused},
	})
	again, err := Apply(s, Event{Time: testNow.Add(time.Hour), Type: EventThreadPaused})
	if err != nil {
		t.Fatalf("Apply pause on empty selection: %v", err)
	}
	if again.Current != "" || again.Threads["A"].Spent != s.Threads["A"].Spent {
		t.Fatalf("paused again state = %+v", again)
	}
}

func TestApplyDoesNotMutateAndValidates(t *testing.T) {
	base := State{
		Current: "a",
		Threads: map[string]Thread{"a": {Context: "old", Updated: testNow}},
		Notes:   []Note{{ID: "n1", Text: "one", Created: testNow}},
	}
	next, err := Apply(base, Event{Time: testNow.Add(time.Minute), Type: EventContextSaved, Title: "a", Context: "new"})
	if err != nil {
		t.Fatalf("Apply context_saved: %v", err)
	}
	if next.Threads["a"].Context != "new" {
		t.Fatalf("context = %q", next.Threads["a"].Context)
	}
	if base.Threads["a"].Context != "old" {
		t.Fatal("Apply mutated the caller's map")
	}
	nextNote, err := Apply(base, Event{Time: testNow.Add(time.Minute), Type: EventNoteDone, NoteID: "n1"})
	if err != nil {
		t.Fatalf("Apply note_done: %v", err)
	}
	if !nextNote.Notes[0].Done || base.Notes[0].Done {
		t.Fatal("note_done mutated the caller's slice or missed the note")
	}
	bad := []Event{
		{Time: testNow, Type: EventNoteDone, NoteID: "missing"},
		{Time: testNow, Type: EventNoteAdded, NoteID: "n1", Text: "dup"},
		{Time: testNow, Type: "nope"},
		{Type: EventNoteAdded, NoteID: "n9", Text: "no time"},
		{Time: testNow, Type: EventContextSaved, Context: "no title"},
	}
	for _, ev := range bad {
		if _, err := Apply(base, ev); err == nil {
			t.Errorf("Apply(%+v) succeeded, want error", ev)
		}
	}
}

func TestEventLogRoundTripAndErrors(t *testing.T) {
	dir := t.TempDir()
	events, err := LoadEvents(dir)
	if err != nil || len(events) != 0 {
		t.Fatalf("missing log: events=%v err=%v", events, err)
	}
	if err := AppendEvent(dir, Event{Time: testNow, Type: EventNoteAdded, NoteID: "n1", Text: "first"}); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}
	if err := AppendEvent(dir, Event{Time: testNow, Type: EventNoteDone, NoteID: "n1"}); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}
	loaded, err := LoadEvents(dir)
	if err != nil || len(loaded) != 2 || loaded[0].Text != "first" || loaded[1].Type != EventNoteDone {
		t.Fatalf("loaded = %+v err=%v", loaded, err)
	}
	if err := AppendEvent(dir, Event{Time: testNow, Type: EventNoteDone}); err == nil {
		t.Fatal("invalid event should be rejected on append")
	}

	badDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(badDir, "events.jsonl"), []byte("{\"time\":\"2026-12-19T14:32:00+08:00\",\"type\":\"note_done\"}\n"), 0o644); err != nil {
		t.Fatalf("write bad log: %v", err)
	}
	if _, err := LoadEvents(badDir); err == nil || !strings.Contains(err.Error(), "event 1") {
		t.Fatalf("err = %v", err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "events.jsonl"), []byte("{not json}\n"), 0o644); err != nil {
		t.Fatalf("write bad json: %v", err)
	}
	if _, err := LoadEvents(badDir); err == nil {
		t.Fatal("malformed json should fail")
	}
}

func TestSummariesSortsNewestFirst(t *testing.T) {
	s := State{Current: "b", Threads: map[string]Thread{
		"a": {Updated: testNow.Add(-time.Hour)},
		"b": {Updated: testNow},
		"c": {Updated: testNow},
	}}
	got := Summaries(s)
	want := []string{"b", "c", "a"}
	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d", len(got), len(want))
	}
	for i, title := range want {
		if got[i].Title != title {
			t.Fatalf("summary[%d] = %q, want %q", i, got[i].Title, title)
		}
	}
	if !got[0].Current || got[1].Current {
		t.Fatalf("current flag wrong: %+v", got)
	}
}

func TestLegacyWrapRecordedEventAccepted(t *testing.T) {
	dir := t.TempDir()
	line := `{"time":"2026-12-19T14:32:00+08:00","type":"wrap_recorded","thread":"keep","learned":"old","stuck":"s","next":"n"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatalf("write events: %v", err)
	}
	events, err := LoadEvents(dir)
	if err != nil {
		t.Fatalf("LoadEvents: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("events = %+v, want the legacy line accepted", events)
	}
	s := mustProject(t, events)
	if s.Current != "" || len(s.Threads) != 0 {
		t.Fatalf("legacy wrap event changed the projection: %+v", s)
	}
}

func TestStatus(t *testing.T) {
	st := BuildStatus(State{}, testNow)
	if st.Text != "CTX --" || st.State != "off" {
		t.Fatalf("empty status = %+v", st)
	}
	s := State{
		Current:     "write RFC",
		Threads:     map[string]Thread{"write RFC": {Context: "stuck", Updated: testNow, Spent: time.Hour}},
		Notes:       []Note{{ID: "n1", Text: "a", Created: testNow}, {ID: "n2", Text: "b", Created: testNow, Done: true}},
		ActiveSince: testNow.Add(-30 * time.Minute),
	}
	st = BuildStatus(s, testNow)
	if st.Text != "CTX write RFC | stuck | +1" || st.State != "active" || st.Inbox != 1 {
		t.Fatalf("active status = %+v", st)
	}
	if st.Elapsed != "00:30" || st.Spent != "01:30" {
		t.Fatalf("status time = %+v", st)
	}
}

func TestMigrateLegacyFiles(t *testing.T) {
	dir := t.TempDir()
	legacyState := `{
  "current": "write RFC",
  "threads": {
    "write RFC": {"context": "stuck on auth", "updated": "2026-12-19T14:32:00+08:00"},
    "old task": {"context": "", "updated": "2026-12-18T09:00:00+08:00", "finished": "2026-12-18T10:00:00+08:00"}
  }
}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(legacyState), 0o644); err != nil {
		t.Fatalf("write legacy state: %v", err)
	}
	inbox := "- [ ] 2026-12-19 14:32 first\n- [x] 2026-12-19 14:30 done one\nplain text line\n"
	if err := os.WriteFile(filepath.Join(dir, "inbox.md"), []byte(inbox), 0o644); err != nil {
		t.Fatalf("write legacy inbox: %v", err)
	}
	if err := MigrateLegacy(dir, testNow.Add(time.Hour)); err != nil {
		t.Fatalf("MigrateLegacy: %v", err)
	}
	for _, name := range []string{"state.json.legacy", "inbox.md.legacy"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s missing: %v", name, err)
		}
	}
	for _, name := range []string{"state.json", "inbox.md"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s still present", name)
		}
	}
	events, err := LoadEvents(dir)
	if err != nil {
		t.Fatalf("LoadEvents: %v", err)
	}
	s := mustProject(t, events)
	if s.Current != "write RFC" {
		t.Fatalf("current = %q", s.Current)
	}
	if s.Threads["write RFC"].Context != "stuck on auth" {
		t.Fatalf("write RFC = %+v", s.Threads["write RFC"])
	}
	if !s.Threads["old task"].Finished.Equal(time.Date(2026, 12, 18, 10, 0, 0, 0, time.FixedZone("CST", 8*60*60))) {
		t.Fatalf("old task = %+v", s.Threads["old task"])
	}
	if len(s.Notes) != 2 {
		t.Fatalf("notes = %+v", s.Notes)
	}
	if s.Notes[0].Text != "first" || s.Notes[0].Done || s.Notes[0].Created.Local().Format("2006-01-02 15:04") != "2026-12-19 14:32" {
		t.Fatalf("first note = %+v", s.Notes[0])
	}
	if s.Notes[1].Text != "done one" || !s.Notes[1].Done {
		t.Fatalf("second note = %+v", s.Notes[1])
	}
	before, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatalf("read events: %v", err)
	}
	if err := MigrateLegacy(dir, testNow.Add(2*time.Hour)); err != nil {
		t.Fatalf("MigrateLegacy again: %v", err)
	}
	after, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatalf("read events again: %v", err)
	}
	if string(before) != string(after) {
		t.Fatal("second migration changed events")
	}
}

func TestSnapshotCacheAndFallbacks(t *testing.T) {
	dir := t.TempDir()
	if err := AppendEvent(dir, Event{Time: testNow, Type: EventThreadSelected, Title: "write RFC"}); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}
	if err := AppendEvent(dir, Event{Time: testNow, Type: EventNoteAdded, NoteID: "n1", Text: "first"}); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}

	// Without a snapshot, LoadState replays the whole log.
	s, err := LoadState(dir)
	if err != nil || s.Current != "write RFC" || len(s.Notes) != 1 {
		t.Fatalf("load without snapshot: %+v err=%v", s, err)
	}
	if _, err := RefreshSnapshot(dir); err != nil {
		t.Fatalf("RefreshSnapshot: %v", err)
	}
	logInfo, err := os.Stat(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatalf("stat events: %v", err)
	}
	snap, ok := readSnapshot(dir)
	if !ok || snap.Offset != logInfo.Size() {
		t.Fatalf("snapshot offset = %d, log size = %d, ok = %v", snap.Offset, logInfo.Size(), ok)
	}
	if len(snap.State.Notes) != 1 || !snap.State.Notes[0].Created.Equal(testNow) {
		t.Fatalf("snapshot state = %+v", snap.State)
	}

	// Appending without refreshing: LoadState replays only the tail.
	if err := AppendEvent(dir, Event{Time: testNow.Add(time.Minute), Type: EventNoteDone, NoteID: "n1"}); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}
	s, err = LoadState(dir)
	if err != nil || len(OpenNotes(s.Notes)) != 0 || !s.Notes[0].Done {
		t.Fatalf("tail replay: %+v err=%v", s, err)
	}

	// A corrupt snapshot falls back to a full replay.
	if err := os.WriteFile(filepath.Join(dir, "snapshot.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatalf("write corrupt snapshot: %v", err)
	}
	s, err = LoadState(dir)
	if err != nil || len(s.Notes) != 1 || !s.Notes[0].Done {
		t.Fatalf("corrupt snapshot fallback: %+v err=%v", s, err)
	}

	// An outdated projection version is ignored.
	if _, err := RefreshSnapshot(dir); err != nil {
		t.Fatalf("RefreshSnapshot: %v", err)
	}
	snap, ok = readSnapshot(dir)
	if !ok {
		t.Fatal("snapshot missing after refresh")
	}
	snap.Version = snapshotVersion + 1
	data, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "snapshot.json"), data, 0o644); err != nil {
		t.Fatalf("write outdated snapshot: %v", err)
	}
	s, err = LoadState(dir)
	if err != nil || len(s.Notes) != 1 || !s.Notes[0].Done {
		t.Fatalf("outdated snapshot fallback: %+v err=%v", s, err)
	}

	// Deleting the snapshot changes nothing, and a truncated log ignores a
	// snapshot whose offset is past the log end.
	if _, err := RefreshSnapshot(dir); err != nil {
		t.Fatalf("RefreshSnapshot: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "snapshot.json")); err != nil {
		t.Fatalf("remove snapshot: %v", err)
	}
	s, err = LoadState(dir)
	if err != nil || len(s.Notes) != 1 || !s.Notes[0].Done {
		t.Fatalf("load without snapshot file: %+v err=%v", s, err)
	}
	if _, err := RefreshSnapshot(dir); err != nil {
		t.Fatalf("RefreshSnapshot: %v", err)
	}
	logData, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatalf("read events: %v", err)
	}
	firstLine := strings.SplitN(string(logData), "\n", 2)[0] + "\n"
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(firstLine), 0o644); err != nil {
		t.Fatalf("truncate log: %v", err)
	}
	s, err = LoadState(dir)
	if err != nil || s.Current != "write RFC" || len(s.Notes) != 0 {
		t.Fatalf("truncated log fallback: %+v err=%v", s, err)
	}
}

func TestThreadTimingAccumulatesSegments(t *testing.T) {
	t0 := testNow
	t1 := t0.Add(10 * time.Minute)
	events := []Event{
		{Time: t0, Type: EventThreadSelected, Title: "A"},
		{Time: t1, Type: EventThreadSelected, Title: "B"},
		{Time: t1.Add(5 * time.Minute), Type: EventThreadSelected, Title: "B"},
		{Time: t1.Add(15 * time.Minute), Type: EventThreadSelected, Title: "A"},
		{Time: t1.Add(25 * time.Minute), Type: EventThreadFinished, Title: "A"},
	}
	s := mustProject(t, events)
	if got := s.Threads["A"].Spent; got != 20*time.Minute {
		t.Fatalf("A spent = %v, want 20m", got)
	}
	if got := ThreadSpent(s, "B", t1.Add(25*time.Minute)); got != 15*time.Minute {
		t.Fatalf("B spent = %v, want 15m", got)
	}
	if s.Current != "" || !s.ActiveSince.IsZero() {
		t.Fatalf("finished thread must stop timing: current=%q since=%v", s.Current, s.ActiveSince)
	}

	later := t1.Add(50 * time.Minute)
	s2 := mustProject(t, append(events, Event{Time: later, Type: EventThreadSelected, Title: "B"}))
	if got := CurrentElapsed(s2, later.Add(5*time.Minute)); got != 5*time.Minute {
		t.Fatalf("current elapsed = %v, want 5m", got)
	}
	if got := ThreadSpent(s2, "B", later.Add(5*time.Minute)); got != 20*time.Minute {
		t.Fatalf("B total = %v, want 20m", got)
	}

	// Timestamps that go backwards add nothing instead of subtracting.
	back := mustProject(t, []Event{
		{Time: t1, Type: EventThreadSelected, Title: "X"},
		{Time: t0, Type: EventThreadSelected, Title: "Y"},
	})
	if got := back.Threads["X"].Spent; got != 0 {
		t.Fatalf("X spent with backwards clock = %v, want 0", got)
	}
}

func TestFormatDuration(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "0s"},
		{-time.Second, "0s"},
		{45 * time.Second, "45s"},
		{5*time.Minute + 30*time.Second, "5m30s"},
		{2*time.Hour + 15*time.Minute, "2h15m"},
	}
	for _, c := range cases {
		if got := FormatDuration(c.d); got != c.want {
			t.Errorf("FormatDuration(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

func TestFormatClock(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "00:00"},
		{-time.Minute, "00:00"},
		{45 * time.Second, "00:00"},
		{30 * time.Minute, "00:30"},
		{time.Hour + 34*time.Minute + 20*time.Second, "01:34"},
		{2*time.Hour + 15*time.Minute, "02:15"},
		{100*time.Hour + 5*time.Minute, "100:05"},
	}
	for _, c := range cases {
		if got := formatClock(c.d); got != c.want {
			t.Errorf("formatClock(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

func TestCollectStats(t *testing.T) {
	old := testNow.AddDate(0, 0, -10)
	day1 := time.Date(2026, 12, 18, 9, 0, 0, 0, testNow.Location())
	events := []Event{
		{Time: old, Type: EventThreadSelected, Title: "A"},
		{Time: old, Type: EventNoteAdded, NoteID: "n0", Text: "old open"},
		{Time: day1, Type: EventThreadSelected, Title: "B"},
		{Time: day1, Type: EventContextSaved, Title: "B", Context: "ctx"},
		{Time: day1, Type: EventThreadSelected, Title: "B"},
		{Time: day1, Type: EventNoteAdded, NoteID: "n1", Text: "done"},
		{Time: day1, Type: EventNoteDone, NoteID: "n1"},
		{Time: day1, Type: EventNoteAdded, NoteID: "n2", Text: "open"},
		{Time: testNow, Type: EventThreadSelected, Title: "A"},
		{Time: testNow, Type: EventThreadSelected, Title: "C"},
		{Time: testNow, Type: EventThreadFinished, Title: "C"},
		{Time: testNow, Type: EventThreadSelected, Title: "D"},
	}
	stats := CollectStats(events, testNow, 7)
	if stats.Days != 7 || stats.Switches != 3 {
		t.Fatalf("stats = %+v", stats)
	}
	if diff := stats.SwitchesPerDay - 3.0/7.0; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("switches per day = %v", stats.SwitchesPerDay)
	}
	if stats.ThreadsTouched != 4 || stats.Captures != 2 || stats.OpenInbox != 2 {
		t.Fatalf("stats = %+v", stats)
	}
	wantTop := []ThreadCount{{"B", 2}, {"A", 1}, {"C", 1}, {"D", 1}}
	if len(stats.TopThreads) != len(wantTop) {
		t.Fatalf("top threads = %+v", stats.TopThreads)
	}
	for i, want := range wantTop {
		if stats.TopThreads[i] != want {
			t.Fatalf("top threads[%d] = %+v, want %+v", i, stats.TopThreads[i], want)
		}
	}
	if empty := CollectStats(nil, testNow, 0); empty.Days != 1 || len(empty.TopThreads) != 0 {
		t.Fatalf("empty stats = %+v", empty)
	}
}

func TestDigestRecordedProjection(t *testing.T) {
	events := []Event{
		{Time: testNow, Type: EventDigestRecorded, Period: DigestDay, Key: "2026-12-19"},
		{Time: testNow.Add(time.Minute), Type: EventDigestRecorded, Period: DigestDay, Key: "2026-12-19"},
		{Time: testNow.Add(2 * time.Minute), Type: EventDigestRecorded, Period: DigestWeek, Key: "2026-W51"},
	}
	s := mustProject(t, events)
	if len(s.Digests) != 2 {
		t.Fatalf("digests = %+v, want one record per window", s.Digests)
	}
	if !HasDigest(s, DigestDay, "2026-12-19") || !HasDigest(s, DigestWeek, "2026-W51") {
		t.Fatalf("HasDigest = false for recorded windows: %+v", s.Digests)
	}
	if HasDigest(s, DigestDay, "2026-12-18") || HasDigest(s, DigestWeek, "2026-12-19") {
		t.Fatalf("HasDigest = true for an unknown window")
	}
}

func TestDigestEventValidation(t *testing.T) {
	bad := []Event{
		{Time: testNow, Type: EventDigestRecorded},
		{Time: testNow, Type: EventDigestRecorded, Period: "month", Key: "2026-12"},
		{Time: testNow, Type: EventDigestRecorded, Period: DigestDay, Key: "2026-W51"},
		{Time: testNow, Type: EventDigestRecorded, Period: DigestWeek, Key: "2026-12-19"},
		{Time: testNow, Type: EventDigestRecorded, Period: DigestWeek, Key: "2026-W00"},
		{Time: testNow, Type: EventDigestRecorded, Period: DigestWeek, Key: "2026-W54"},
	}
	for _, ev := range bad {
		if err := validateEvent(ev); err == nil {
			t.Errorf("validateEvent(%+v) succeeded, want error", ev)
		}
	}
}

func TestUpdateDailyDigestKeepsExistingSections(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "daily", "2026-12-19.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte("# 2026-12-19\n\n## 14:32 - legacy\n- learned: L\n"), 0o644); err != nil {
		t.Fatalf("write daily note: %v", err)
	}
	if _, err := UpdateDailyDigest(dir, "2026-12-19", "body one"); err != nil {
		t.Fatalf("UpdateDailyDigest: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read daily note: %v", err)
	}
	content := string(data)
	for _, want := range []string{
		"# 2026-12-19\n",
		digestStartMarker + "\n## digest\n\nbody one\n" + digestEndMarker + "\n",
		"## 14:32 - legacy\n- learned: L\n",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("daily note missing %q:\n%s", want, content)
		}
	}
	if strings.Index(content, digestStartMarker) > strings.Index(content, "## 14:32 - legacy") {
		t.Fatalf("digest block should sit above existing sections:\n%s", content)
	}

	if _, err := UpdateDailyDigest(dir, "2026-12-19", "body two"); err != nil {
		t.Fatalf("UpdateDailyDigest rerun: %v", err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatalf("read daily note: %v", err)
	}
	content = string(data)
	if strings.Count(content, digestStartMarker) != 1 || strings.Contains(content, "body one") || !strings.Contains(content, "body two") {
		t.Fatalf("rerun should replace the block in place:\n%s", content)
	}
	if !strings.Contains(content, "- learned: L") {
		t.Fatalf("rerun dropped the wrap section:\n%s", content)
	}

	freshDir := t.TempDir()
	fresh, err := UpdateDailyDigest(freshDir, "2026-12-19", "fresh body")
	if err != nil {
		t.Fatalf("UpdateDailyDigest on fresh dir: %v", err)
	}
	freshData, err := os.ReadFile(fresh)
	if err != nil {
		t.Fatalf("read fresh daily note: %v", err)
	}
	if !strings.HasPrefix(string(freshData), "# 2026-12-19\n\n"+digestStartMarker+"\n") {
		t.Fatalf("fresh daily note = %q", string(freshData))
	}

	brokenDir := t.TempDir()
	brokenPath := filepath.Join(brokenDir, "daily", "2026-12-19.md")
	if err := os.MkdirAll(filepath.Dir(brokenPath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(brokenPath, []byte("# 2026-12-19\n\n"+digestStartMarker+"\n"), 0o644); err != nil {
		t.Fatalf("write broken note: %v", err)
	}
	if _, err := UpdateDailyDigest(brokenDir, "2026-12-19", "body"); err == nil {
		t.Fatalf("UpdateDailyDigest succeeded on a note with an unclosed marker")
	}
}

func TestWriteWeeklyDigestReplacesFile(t *testing.T) {
	dir := t.TempDir()
	path, err := WriteWeeklyDigest(dir, "2026-W51", "first\n")
	if err != nil {
		t.Fatalf("WriteWeeklyDigest: %v", err)
	}
	if want := filepath.Join(dir, "weekly", "2026-W51.md"); path != want {
		t.Fatalf("path = %q, want %q", path, want)
	}
	if _, err := WriteWeeklyDigest(dir, "2026-W51", "second\n"); err != nil {
		t.Fatalf("WriteWeeklyDigest rerun: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read weekly digest: %v", err)
	}
	if string(data) != "second\n" {
		t.Fatalf("weekly digest = %q, want replaced content", string(data))
	}
}
