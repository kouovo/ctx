// Package digest builds the periodic recap of ctx events: one local day or
// one ISO week. Build and Render are pure; callers inject now and the event
// log.
package digest

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"ctx/internal/state"
)

// Window is the half-open local range [Start, End) a digest covers plus the
// period's canonical key ("YYYY-MM-DD" for a day, "YYYY-Www" for an ISO week).
type Window struct {
	Period state.DigestPeriod
	Key    string
	Start  time.Time
	End    time.Time
}

// DayWindow is the local calendar day containing day.
func DayWindow(day time.Time) Window {
	local := day.Local()
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location())
	return Window{
		Period: state.DigestDay,
		Key:    start.Format("2006-01-02"),
		Start:  start,
		End:    start.AddDate(0, 0, 1),
	}
}

// WeekWindow is the ISO week containing day: Monday 00:00 to next Monday.
func WeekWindow(day time.Time) Window {
	local := day.Local()
	monday := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location())
	offset := (int(monday.Weekday()) + 6) % 7 // Monday = 0
	monday = monday.AddDate(0, 0, -offset)
	isoYear, isoWeek := monday.ISOWeek()
	return Window{
		Period: state.DigestWeek,
		Key:    fmt.Sprintf("%04d-W%02d", isoYear, isoWeek),
		Start:  monday,
		End:    monday.AddDate(0, 0, 7),
	}
}

// Days is the number of calendar days the window spans (1 or 7).
func (w Window) Days() int {
	if w.Period == state.DigestWeek {
		return 7
	}
	return 1
}

// ThreadStat is one thread's activity inside the window.
type ThreadStat struct {
	Title      string
	Selections int
	Spent      time.Duration
}

// DoneNote is a note completed in the window together with its text.
type DoneNote struct {
	ID     string
	Thread string
	DoneAt time.Time
	Text   string
}

// Report is the material of one digest, computed from the full event log.
type Report struct {
	Window     Window
	Switches   int
	Threads    []ThreadStat
	NotesAdded []state.Note
	NotesDone  []DoneNote
	OpenInbox  int
	SessionsMD string
}

// Build computes the report for window. now closes a still-running thread
// segment; the segment is clamped to window.End.
func Build(events []state.Event, window Window, sessionsMD string, now time.Time) (Report, error) {
	report := Report{Window: window, SessionsMD: strings.TrimSpace(sessionsMD)}
	added := map[string]state.Event{}
	spent := map[string]time.Duration{}
	selections := map[string]int{}
	inWindow := func(t time.Time) bool {
		return !t.Before(window.Start) && t.Before(window.End)
	}

	open, err := openInboxAt(events, window.End)
	if err != nil {
		return Report{}, err
	}
	report.OpenInbox = open

	current := ""
	var activeSince time.Time
	closeSegment := func(at time.Time) {
		if current == "" || activeSince.IsZero() {
			return
		}
		from, to := activeSince, at
		if from.Before(window.Start) {
			from = window.Start
		}
		if to.After(window.End) {
			to = window.End
		}
		if to.After(from) {
			spent[current] += to.Sub(from)
		}
	}
	for _, ev := range events {
		switch ev.Type {
		case state.EventNoteAdded:
			added[ev.NoteID] = ev
			if inWindow(ev.Time) {
				report.NotesAdded = append(report.NotesAdded, state.Note{ID: ev.NoteID, Thread: ev.Thread, Text: ev.Text, Created: ev.Time})
			}
		case state.EventNoteDone:
			if inWindow(ev.Time) {
				report.NotesDone = append(report.NotesDone, DoneNote{
					ID:     ev.NoteID,
					Thread: added[ev.NoteID].Thread,
					DoneAt: ev.Time,
					Text:   added[ev.NoteID].Text,
				})
			}
		case state.EventThreadSelected:
			if current != "" && current != ev.Title && inWindow(ev.Time) {
				report.Switches++
			}
			if current != ev.Title {
				closeSegment(ev.Time)
				activeSince = ev.Time
			}
			if inWindow(ev.Time) {
				selections[ev.Title]++
			}
			current = ev.Title
		case state.EventThreadPaused:
			closeSegment(ev.Time)
			current = ""
			activeSince = time.Time{}
		case state.EventThreadFinished:
			if current == ev.Title {
				closeSegment(ev.Time)
				current = ""
				activeSince = time.Time{}
			}
		}
	}
	closeSegment(now)
	report.Threads = collectThreads(selections, spent)
	return report, nil
}

// openInboxAt counts the public notes still open right after the events before end.
func openInboxAt(events []state.Event, end time.Time) (int, error) {
	upto := make([]state.Event, 0, len(events))
	for _, ev := range events {
		if ev.Time.Before(end) {
			upto = append(upto, ev)
		}
	}
	s, err := state.Project(upto)
	if err != nil {
		return 0, fmt.Errorf("project events before %s: %w", end.Format("2006-01-02"), err)
	}
	return len(state.OpenNotes(state.PublicNotes(s))), nil
}

func collectThreads(selections map[string]int, spent map[string]time.Duration) []ThreadStat {
	stats := make([]ThreadStat, 0, len(selections)+len(spent))
	for title, count := range selections {
		stats = append(stats, ThreadStat{Title: title, Selections: count, Spent: spent[title]})
	}
	for title, d := range spent {
		if _, ok := selections[title]; !ok && d > 0 {
			stats = append(stats, ThreadStat{Title: title, Spent: d})
		}
	}
	slices.SortFunc(stats, func(a, b ThreadStat) int {
		if a.Spent != b.Spent {
			return int(b.Spent - a.Spent)
		}
		if a.Selections != b.Selections {
			return b.Selections - a.Selections
		}
		return strings.Compare(a.Title, b.Title)
	})
	return stats
}

// Render formats the report as markdown: a summary bullet list followed by
// "### " sections. The caller adds the note title or the digest heading.
func Render(r Report) string {
	var b strings.Builder
	days := float64(r.Window.Days())
	fmt.Fprintf(&b, "- switches: %d (avg %.1f/day)\n", r.Switches, float64(r.Switches)/days)
	fmt.Fprintf(&b, "- threads: %d\n", len(r.Threads))
	fmt.Fprintf(&b, "- captures: %d added, %d done, %d inbox open at end\n", len(r.NotesAdded), len(r.NotesDone), r.OpenInbox)
	renderThreads(&b, r)
	renderNotesAdded(&b, r)
	renderNotesDone(&b, r)
	if r.SessionsMD != "" {
		b.WriteString("\n### sessions\n\n" + r.SessionsMD + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func renderThreads(b *strings.Builder, r Report) {
	b.WriteString("\n### threads\n")
	if len(r.Threads) == 0 {
		b.WriteString("\n(none)\n")
		return
	}
	b.WriteString("\n| thread | selections | spent |\n| :--- | ---: | ---: |\n")
	for _, t := range r.Threads {
		title := strings.ReplaceAll(t.Title, "|", `\|`)
		fmt.Fprintf(b, "| %s | %d | %s |\n", title, t.Selections, state.FormatDuration(t.Spent))
	}
}

func renderNotesAdded(b *strings.Builder, r Report) {
	b.WriteString("\n### notes added\n")
	if len(r.NotesAdded) == 0 {
		b.WriteString("\n(none)\n")
		return
	}
	b.WriteString("\n")
	for _, note := range r.NotesAdded {
		fmt.Fprintf(b, "- %s %s %s\n", stamp(r.Window, note.Created), note.ID, threadLabel(note.Thread)+note.Text)
	}
}

func renderNotesDone(b *strings.Builder, r Report) {
	b.WriteString("\n### notes done\n")
	if len(r.NotesDone) == 0 {
		b.WriteString("\n(none)\n")
		return
	}
	b.WriteString("\n")
	for _, note := range r.NotesDone {
		fmt.Fprintf(b, "- %s %s %s\n", stamp(r.Window, note.DoneAt), note.ID, threadLabel(note.Thread)+note.Text)
	}
}

// threadLabel prefixes a private note with its thread; public notes have none.
func threadLabel(thread string) string {
	if thread == "" {
		return ""
	}
	return "(" + thread + ") "
}

func stamp(window Window, t time.Time) string {
	if window.Period == state.DigestWeek {
		return t.Local().Format("01-02 15:04")
	}
	return t.Local().Format("15:04")
}
