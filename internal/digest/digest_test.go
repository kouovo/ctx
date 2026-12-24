package digest

import (
	"strings"
	"testing"
	"time"

	"ctx/internal/state"
)

var testNow = time.Date(2026, 12, 20, 23, 0, 0, 0, time.FixedZone("CST", 8*60*60))

func TestDayWindowBounds(t *testing.T) {
	window := DayWindow(time.Date(2026, 12, 20, 15, 30, 0, 0, testNow.Location()))
	if window.Period != state.DigestDay || window.Key != "2026-12-20" {
		t.Fatalf("window = %+v", window)
	}
	if want := time.Date(2026, 12, 20, 0, 0, 0, 0, testNow.Location()); !window.Start.Equal(want) {
		t.Fatalf("start = %v, want %v", window.Start, want)
	}
	if want := time.Date(2026, 12, 21, 0, 0, 0, 0, testNow.Location()); !window.End.Equal(want) {
		t.Fatalf("end = %v, want %v", window.End, want)
	}
	if window.Days() != 1 {
		t.Fatalf("days = %d, want 1", window.Days())
	}
}

func TestWeekWindowIsISOWeek(t *testing.T) {
	for _, day := range []int{14, 17, 20} {
		window := WeekWindow(time.Date(2026, 12, day, 12, 0, 0, 0, testNow.Location()))
		if window.Period != state.DigestWeek || window.Key != "2026-W51" {
			t.Fatalf("day %d window = %+v", day, window)
		}
		if want := time.Date(2026, 12, 14, 0, 0, 0, 0, testNow.Location()); !window.Start.Equal(want) {
			t.Fatalf("day %d start = %v, want Monday %v", day, window.Start, want)
		}
		if want := time.Date(2026, 12, 21, 0, 0, 0, 0, testNow.Location()); !window.End.Equal(want) {
			t.Fatalf("day %d end = %v, want %v", day, window.End, want)
		}
		if window.Days() != 7 {
			t.Fatalf("day %d days = %d, want 7", day, window.Days())
		}
	}
	next := WeekWindow(time.Date(2026, 12, 21, 0, 0, 0, 0, testNow.Location()))
	if next.Key == "2026-W51" {
		t.Fatalf("Monday 12-21 should start a new ISO week: %+v", next)
	}
}

func TestBuildDailyReport(t *testing.T) {
	day := time.Date(2026, 12, 20, 0, 0, 0, 0, testNow.Location())
	events := []state.Event{
		{Time: day.Add(-2 * time.Hour), Type: state.EventThreadSelected, Title: "before"},
		{Time: day, Type: state.EventThreadSelected, Title: "A"},
		{Time: day.Add(time.Hour), Type: state.EventThreadSelected, Title: "B"},
		{Time: day.Add(2 * time.Hour), Type: state.EventNoteAdded, NoteID: "n1", Text: "keep me"},
		{Time: day.Add(2*time.Hour + time.Minute), Type: state.EventNoteDone, NoteID: "n1"},
		{Time: day.Add(2*time.Hour + 2*time.Minute), Type: state.EventNoteAdded, NoteID: "n2", Text: "still open"},
	}
	report, err := Build(events, DayWindow(day), "| sessions |", testNow)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if report.Switches != 2 {
		t.Fatalf("switches = %d, want 2", report.Switches)
	}
	if len(report.Threads) != 2 || report.Threads[0].Title != "B" {
		t.Fatalf("threads = %+v", report.Threads)
	}
	if report.Threads[0].Spent != 22*time.Hour || report.Threads[0].Selections != 1 {
		t.Fatalf("thread B = %+v", report.Threads[0])
	}
	if report.Threads[1].Title != "A" || report.Threads[1].Spent != time.Hour {
		t.Fatalf("thread A = %+v", report.Threads[1])
	}
	if len(report.NotesAdded) != 2 || len(report.NotesDone) != 1 || report.NotesDone[0].Text != "keep me" {
		t.Fatalf("notes = %+v / %+v", report.NotesAdded, report.NotesDone)
	}
	if report.OpenInbox != 1 {
		t.Fatalf("open inbox = %d, want 1", report.OpenInbox)
	}

	text := Render(report)
	for _, want := range []string{
		"- switches: 2 (avg 2.0/day)",
		"- threads: 2",
		"- captures: 2 added, 1 done, 1 inbox open at end",
		"| B | 1 | 22h00m |",
		"| A | 1 | 1h00m |",
		"- 02:00 n1 keep me",
		"- 02:01 n1 keep me",
		"### sessions\n\n| sessions |",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("render missing %q:\n%s", want, text)
		}
	}
}

func TestBuildClipsRunningSegmentToWindowEnd(t *testing.T) {
	day := time.Date(2026, 12, 20, 0, 0, 0, 0, testNow.Location())
	events := []state.Event{
		{Time: day.Add(22 * time.Hour), Type: state.EventThreadSelected, Title: "late"},
	}
	report, err := Build(events, DayWindow(day), "", day.Add(30*time.Hour))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(report.Threads) != 1 || report.Threads[0].Spent != 2*time.Hour {
		t.Fatalf("threads = %+v, want 2h clipped at midnight", report.Threads)
	}
}

func TestRenderEmpty(t *testing.T) {
	report, err := Build(nil, DayWindow(testNow), "", testNow)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	text := Render(report)
	if strings.Contains(text, "### sessions") {
		t.Fatalf("render without sessions markdown should omit the section:\n%s", text)
	}
	if got := strings.Count(text, "(none)"); got != 3 {
		t.Fatalf("empty sections = %d, want 3:\n%s", got, text)
	}
}
