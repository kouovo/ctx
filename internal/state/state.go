// Package state keeps ctx's external working memory as an append-only event
// log (events.jsonl) and projects the current state from it.
//
// Events are the source of truth: thread selection, pauses, and context
// checkpoints, note captures and completions, thread finishes, and periodic
// digests.
// State is rebuilt by replaying the whole log; daily/*.md and weekly/*.md are
// reading views of digest events, not sources.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Event types written to events.jsonl.
const (
	EventNoteAdded      = "note_added"
	EventNoteDone       = "note_done"
	EventThreadCreated  = "thread_created"
	EventThreadSelected = "thread_selected"
	EventContextSaved   = "context_saved"
	EventThreadPaused   = "thread_paused"
	EventThreadFinished = "thread_finished"
	EventDigestRecorded = "digest_recorded"
)

// legacyEventWrapRecorded appears in logs written before the wrap feature was
// removed; it is accepted and ignored so old logs still replay.
const legacyEventWrapRecorded = "wrap_recorded"

// DigestPeriod is the window a digest covers: one local day or one ISO week.
type DigestPeriod string

const (
	DigestDay  DigestPeriod = "day"
	DigestWeek DigestPeriod = "week"
)

// Event is one line of events.jsonl. Fields are flat so the log stays cheap to
// read and grep; only the fields named by Type are set, and validateEvent
// enforces that at the parse boundary.
type Event struct {
	Time    time.Time    `json:"time"`
	Type    string       `json:"type"`
	Title   string       `json:"title,omitempty"`
	Context string       `json:"context,omitempty"`
	NoteID  string       `json:"id,omitempty"`
	Text    string       `json:"text,omitempty"`
	Thread  string       `json:"thread,omitempty"`
	Period  DigestPeriod `json:"period,omitempty"`
	Key     string       `json:"key,omitempty"`
}

// Note is one captured line projected from the log. Thread is the title of the
// thread that owns it; an empty Thread means a public note, shown in the inbox
// whatever thread is current.
type Note struct {
	ID      string    `json:"id"`
	Thread  string    `json:"thread,omitempty"`
	Text    string    `json:"text"`
	Created time.Time `json:"created"`
	Done    bool      `json:"done,omitzero"`
	DoneAt  time.Time `json:"doneAt,omitzero"`
}

// Thread is the saved context of one task thread. A zero Finished time means
// the thread is active; Spent accumulates closed timing segments.
type Thread struct {
	Context  string        `json:"context"`
	Updated  time.Time     `json:"updated"`
	Finished time.Time     `json:"finished,omitzero"`
	Spent    time.Duration `json:"spent,omitzero"`
}

// DigestRecord is one digest written to disk: which window it summarized.
type DigestRecord struct {
	Time   time.Time    `json:"time"`
	Period DigestPeriod `json:"period"`
	Key    string       `json:"key"`
}

// State is the projection of events.jsonl.
type State struct {
	Current     string            `json:"current,omitempty"`
	Threads     map[string]Thread `json:"threads,omitempty"`
	Notes       []Note            `json:"notes,omitempty"`
	Digests     []DigestRecord    `json:"digests,omitempty"`
	ActiveSince time.Time         `json:"activeSince,omitzero"`
}

// ThreadSummary is a thread with its display title and selection flag.
type ThreadSummary struct {
	Title   string
	Thread  Thread
	Current bool
}

// ThreadCount is how many times one thread was selected within the window.
type ThreadCount struct {
	Title string `json:"title"`
	Count int    `json:"count"`
}

// Stats is the read-only summary of event activity over the last Days days.
type Stats struct {
	Days           int           `json:"days"`
	Switches       int           `json:"switches"`
	SwitchesPerDay float64       `json:"switchesPerDay"`
	ThreadsTouched int           `json:"threadsTouched"`
	TopThreads     []ThreadCount `json:"topThreads"`
	Captures       int           `json:"captures"`
	OpenInbox      int           `json:"openInbox"`
}

// Status is the compact bar state encoded as JSON for eww. Inbox counts open
// public notes, ThreadNotes the open private notes of the current thread.
type Status struct {
	Text        string `json:"text"`
	State       string `json:"state"`
	Title       string `json:"title"`
	Context     string `json:"context"`
	Inbox       int    `json:"inbox"`
	ThreadNotes int    `json:"threadNotes"`
	Elapsed     string `json:"elapsed,omitempty"`
	Spent       string `json:"spent,omitempty"`
}

func eventsPath(dir string) string   { return filepath.Join(dir, "events.jsonl") }
func snapshotPath(dir string) string { return filepath.Join(dir, "snapshot.json") }
func statePath(dir string) string    { return filepath.Join(dir, "state.json") }
func inboxPath(dir string) string    { return filepath.Join(dir, "inbox.md") }
func dailyDir(dir string) string     { return filepath.Join(dir, "daily") }
func weeklyDir(dir string) string    { return filepath.Join(dir, "weekly") }

const dayKeyLayout = "2006-01-02"

var weekKeyRe = regexp.MustCompile(`^\d{4}-W(\d{2})$`)

// validateDigestKey accepts a day key (YYYY-MM-DD) for period day and an ISO
// week key (YYYY-Www) for period week.
func validateDigestKey(period DigestPeriod, key string) error {
	switch period {
	case DigestDay:
		if _, err := time.Parse(dayKeyLayout, key); err != nil {
			return fmt.Errorf("key %q is not YYYY-MM-DD", key)
		}
	case DigestWeek:
		match := weekKeyRe.FindStringSubmatch(key)
		if match == nil {
			return fmt.Errorf("key %q is not YYYY-Www", key)
		}
		n, err := strconv.Atoi(match[1])
		if err != nil || n < 1 || n > 53 {
			return fmt.Errorf("key %q has no valid ISO week", key)
		}
	default:
		return fmt.Errorf("unknown digest period %q", period)
	}
	return nil
}

func validateEvent(ev Event) error {
	if ev.Time.IsZero() {
		return fmt.Errorf("missing time")
	}
	switch ev.Type {
	case EventNoteAdded:
		if ev.NoteID == "" || ev.Text == "" {
			return fmt.Errorf("%s needs id and text", ev.Type)
		}
	case EventNoteDone:
		if ev.NoteID == "" {
			return fmt.Errorf("%s needs id", ev.Type)
		}
	case EventThreadCreated, EventThreadSelected, EventContextSaved, EventThreadFinished:
		if ev.Title == "" {
			return fmt.Errorf("%s needs title", ev.Type)
		}
	case EventThreadPaused:
	case legacyEventWrapRecorded:
	case EventDigestRecorded:
		if err := validateDigestKey(ev.Period, ev.Key); err != nil {
			return fmt.Errorf("%s: %w", ev.Type, err)
		}
	default:
		return fmt.Errorf("unknown event type %q", ev.Type)
	}
	return nil
}

// Apply returns the state after replaying ev without mutating s.
func Apply(s State, ev Event) (State, error) {
	if err := validateEvent(ev); err != nil {
		return s, err
	}
	next := cloneState(s)
	switch ev.Type {
	case EventNoteAdded:
		if slices.ContainsFunc(next.Notes, func(n Note) bool { return n.ID == ev.NoteID }) {
			return s, fmt.Errorf("note %q already exists", ev.NoteID)
		}
		if _, ok := next.Threads[ev.Thread]; ev.Thread != "" && !ok {
			return s, fmt.Errorf("thread %q not found", ev.Thread)
		}
		next.Notes = append(next.Notes, Note{ID: ev.NoteID, Thread: ev.Thread, Text: ev.Text, Created: ev.Time})
	case EventNoteDone:
		idx := slices.IndexFunc(next.Notes, func(n Note) bool { return n.ID == ev.NoteID })
		if idx < 0 {
			return s, fmt.Errorf("note %q not found", ev.NoteID)
		}
		if !next.Notes[idx].Done {
			next.Notes[idx].Done = true
			next.Notes[idx].DoneAt = ev.Time
		}
	case EventThreadCreated:
		ensureActive(&next, ev.Title, ev.Time)
	case EventThreadSelected:
		if next.Current != ev.Title {
			closeSegment(&next, ev.Time)
			next.ActiveSince = ev.Time
		}
		ensureActive(&next, ev.Title, ev.Time)
		next.Current = ev.Title
	case EventContextSaved:
		thread, ok := next.Threads[ev.Title]
		if !ok {
			return s, fmt.Errorf("thread %q not found", ev.Title)
		}
		thread.Context = ev.Context
		thread.Updated = ev.Time
		next.Threads[ev.Title] = thread
	case EventThreadPaused:
		closeSegment(&next, ev.Time)
		next.ActiveSince = time.Time{}
		next.Current = ""
	case EventThreadFinished:
		thread, ok := next.Threads[ev.Title]
		if !ok {
			return s, fmt.Errorf("thread %q not found", ev.Title)
		}
		if thread.Finished.IsZero() {
			thread.Finished = ev.Time
			next.Threads[ev.Title] = thread
			if next.Current == ev.Title {
				closeSegment(&next, ev.Time)
				next.ActiveSince = time.Time{}
				next.Current = ""
			}
		}
	case legacyEventWrapRecorded:
	case EventDigestRecorded:
		if !HasDigest(next, ev.Period, ev.Key) {
			next.Digests = append(next.Digests, DigestRecord{Time: ev.Time, Period: ev.Period, Key: ev.Key})
		}
	}
	return next, nil
}

// ensureActive creates the thread title when missing and reopens it when
// finished. It leaves the selection and an already active thread alone.
func ensureActive(s *State, title string, at time.Time) {
	thread, ok := s.Threads[title]
	if !ok {
		s.Threads[title] = Thread{Updated: at}
		return
	}
	thread.Finished = time.Time{}
	s.Threads[title] = thread
}

// Project replays the whole log into the current state.
func Project(events []Event) (State, error) {
	s := State{}
	for i, ev := range events {
		next, err := Apply(s, ev)
		if err != nil {
			return State{}, fmt.Errorf("event %d (%s): %w", i+1, ev.Type, err)
		}
		s = next
	}
	return s, nil
}

// LoadEvents reads events.jsonl. A missing file is an empty log.
func LoadEvents(dir string) ([]Event, error) {
	data, err := os.ReadFile(eventsPath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read events: %w", err)
	}
	return parseEvents(data)
}

func parseEvents(data []byte) ([]Event, error) {
	var events []Event
	for i, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var ev Event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			return nil, fmt.Errorf("parse event %d: %w", i+1, err)
		}
		if err := validateEvent(ev); err != nil {
			return nil, fmt.Errorf("event %d: %w", i+1, err)
		}
		events = append(events, ev)
	}
	return events, nil
}

// AppendEvent validates and appends one line to events.jsonl. Callers that
// derive ev from loaded state must hold Lock from the load to the append.
func AppendEvent(dir string, ev Event) error {
	if err := validateEvent(ev); err != nil {
		return err
	}
	line, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("encode event: %w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create ctx dir: %w", err)
	}
	if err := appendText(eventsPath(dir), string(line)+"\n"); err != nil {
		return fmt.Errorf("append event: %w", err)
	}
	return nil
}

// snapshotVersion changes whenever the projection rules change; an older
// snapshot is ignored and the log is replayed from the start.
const snapshotVersion = 5

// Snapshot caches the projected state of the log prefix ending at Offset
// bytes of events.jsonl. It is a derived cache: a missing, stale or corrupt
// snapshot is always rebuildable from the log.
type Snapshot struct {
	Version int   `json:"version"`
	Offset  int64 `json:"offset"`
	State   State `json:"state"`
}

// LoadState returns the projected state. When snapshot.json covers a prefix
// of events.jsonl it starts from the snapshot and replays only the tail;
// otherwise it replays the whole log.
func LoadState(dir string) (State, error) {
	s, _, err := loadState(dir)
	return s, err
}

// RefreshSnapshot replays what it must and atomically writes snapshot.json
// for the log prefix that was replayed, returning the projected state.
func RefreshSnapshot(dir string) (State, error) {
	s, offset, err := loadState(dir)
	if err != nil {
		return State{}, err
	}
	if offset == 0 {
		return s, nil
	}
	if err := SaveSnapshot(dir, s, offset); err != nil {
		return State{}, err
	}
	return s, nil
}

// SaveSnapshot atomically writes snapshot.json for the log prefix ending at
// offset.
func SaveSnapshot(dir string, s State, offset int64) error {
	snap := Snapshot{Version: snapshotVersion, Offset: offset, State: s}
	data, err := json.Marshal(snap)
	if err != nil {
		return fmt.Errorf("encode snapshot: %w", err)
	}
	data = append(data, '\n')
	if err := writeFileAtomic(snapshotPath(dir), data); err != nil {
		return fmt.Errorf("write snapshot: %w", err)
	}
	return nil
}

// loadState returns the projected state together with the exact byte length
// of the log prefix it covers.
func loadState(dir string) (State, int64, error) {
	size, err := eventsSize(dir)
	if err != nil {
		return State{}, 0, err
	}
	if size == 0 {
		return State{}, 0, nil
	}
	if snap, ok := readSnapshot(dir); ok && snap.Offset <= size {
		if snap.Offset == size {
			return snap.State, size, nil
		}
		if data, err := readEventsRange(dir, snap.Offset, size); err == nil {
			if tail, err := parseEvents(data); err == nil {
				s := snap.State
				for i, ev := range tail {
					next, err := Apply(s, ev)
					if err != nil {
						return State{}, 0, fmt.Errorf("tail event %d (%s): %w", i+1, ev.Type, err)
					}
					s = next
				}
				return s, size, nil
			}
		}
		// Misaligned or corrupt tail: fall through to a full replay so the
		// error carries the real event number.
	}
	data, err := readEventsRange(dir, 0, size)
	if err != nil {
		return State{}, 0, err
	}
	events, err := parseEvents(data)
	if err != nil {
		return State{}, 0, err
	}
	s, err := Project(events)
	if err != nil {
		return State{}, 0, err
	}
	return s, size, nil
}

func eventsSize(dir string) (int64, error) {
	info, err := os.Stat(eventsPath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("stat events: %w", err)
	}
	return info.Size(), nil
}

// readEventsRange reads exactly the byte range [offset, size) of events.jsonl
// so a concurrent append cannot leak into a snapshot's claimed prefix.
func readEventsRange(dir string, offset, size int64) ([]byte, error) {
	f, err := os.Open(eventsPath(dir))
	if err != nil {
		return nil, fmt.Errorf("open events: %w", err)
	}
	defer f.Close()
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return nil, fmt.Errorf("seek events: %w", err)
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, size-offset))
	if err != nil {
		return nil, fmt.Errorf("read events: %w", err)
	}
	return data, nil
}

func readSnapshot(dir string) (Snapshot, bool) {
	data, err := os.ReadFile(snapshotPath(dir))
	if err != nil {
		return Snapshot{}, false
	}
	var snap Snapshot
	if err := json.Unmarshal(data, &snap); err != nil || snap.Version != snapshotVersion || snap.Offset < 0 {
		return Snapshot{}, false
	}
	return snap, true
}

// PublicNotes returns the inbox: notes that belong to no thread, open or done.
func PublicNotes(s State) []Note {
	return notesOwnedBy(s, "")
}

// ThreadNotes returns the private notes of the thread title, open or done.
func ThreadNotes(s State, title string) []Note {
	if title == "" {
		panic("ThreadNotes needs a thread title")
	}
	return notesOwnedBy(s, title)
}

func notesOwnedBy(s State, thread string) []Note {
	var owned []Note
	for _, note := range s.Notes {
		if note.Thread == thread {
			owned = append(owned, note)
		}
	}
	return owned
}

// OpenNotes returns the notes that are not done yet.
func OpenNotes(notes []Note) []Note {
	open := make([]Note, 0, len(notes))
	for _, note := range notes {
		if !note.Done {
			open = append(open, note)
		}
	}
	return open
}

// FindNote returns the note with the given id, open or done.
func FindNote(s State, id string) (Note, bool) {
	idx := slices.IndexFunc(s.Notes, func(n Note) bool { return n.ID == id })
	if idx < 0 {
		return Note{}, false
	}
	return s.Notes[idx], true
}

// NextNoteID returns the id for the next note_added event.
func NextNoteID(s State) string {
	return fmt.Sprintf("n%d", len(s.Notes)+1)
}

// closeSegment adds the running timing segment of the current thread up to at
// into that thread's Spent. Timestamps that go backwards (clock skew or
// migrated logs) add nothing instead of subtracting.
func closeSegment(s *State, at time.Time) {
	if s.Current == "" || s.ActiveSince.IsZero() || !at.After(s.ActiveSince) {
		return
	}
	thread, ok := s.Threads[s.Current]
	if !ok {
		return
	}
	thread.Spent += at.Sub(s.ActiveSince)
	s.Threads[s.Current] = thread
}

// CurrentElapsed returns how long the current thread has been selected since
// it was entered.
func CurrentElapsed(s State, now time.Time) time.Duration {
	if s.Current == "" || s.ActiveSince.IsZero() || !now.After(s.ActiveSince) {
		return 0
	}
	return now.Sub(s.ActiveSince)
}

// ThreadSpent returns the total time recorded for title: closed segments plus
// the running segment when title is the current thread.
func ThreadSpent(s State, title string, now time.Time) time.Duration {
	thread, ok := s.Threads[title]
	if !ok {
		return 0
	}
	total := thread.Spent
	if title == s.Current {
		total += CurrentElapsed(s, now)
	}
	return total
}

// formatClock renders a duration as HH:MM for the bar: 00:30, 01:34.
// Seconds are rounded first, then truncated to whole minutes.
func formatClock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	d = d.Round(time.Second)
	return fmt.Sprintf("%02d:%02d", d/time.Hour, (d%time.Hour)/time.Minute)
}

// FormatDuration renders a duration compactly: 45s, 5m30s, 2h15m.
func FormatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	d = d.Round(time.Second)
	h := d / time.Hour
	d %= time.Hour
	m := d / time.Minute
	d %= time.Minute
	s := d / time.Second
	if h > 0 {
		return fmt.Sprintf("%dh%02dm", h, m)
	}
	if m > 0 {
		return fmt.Sprintf("%dm%02ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}

// CurrentThread returns the selected thread when one exists.
func CurrentThread(s State) (string, Thread, bool) {
	if s.Current == "" {
		return "", Thread{}, false
	}
	thread, ok := s.Threads[s.Current]
	if !ok {
		return "", Thread{}, false
	}
	return s.Current, thread, true
}

// Summaries returns the active threads, newest updated first, with the current
// one marked. Finished threads are excluded.
func Summaries(s State) []ThreadSummary {
	return collectSummaries(s, false)
}

// AllSummaries returns active and finished threads, newest updated first.
func AllSummaries(s State) []ThreadSummary {
	return collectSummaries(s, true)
}

func collectSummaries(s State, includeFinished bool) []ThreadSummary {
	list := make([]ThreadSummary, 0, len(s.Threads))
	for title, thread := range s.Threads {
		if !includeFinished && !thread.Finished.IsZero() {
			continue
		}
		list = append(list, ThreadSummary{
			Title:   title,
			Thread:  thread,
			Current: title == s.Current,
		})
	}
	slices.SortFunc(list, func(a, b ThreadSummary) int {
		if c := b.Thread.Updated.Compare(a.Thread.Updated); c != 0 {
			return c
		}
		return strings.Compare(a.Title, b.Title)
	})
	return list
}

const topThreadsLimit = 5

// CollectStats summarizes event activity over the last days days. Switches
// count thread_selected events that move from a non-empty thread to a
// different one; re-selecting the current thread or starting from no thread
// is not a switch. OpenInbox counts the public notes left open after all
// events; Captures counts public and private notes.
func CollectStats(events []Event, now time.Time, days int) Stats {
	if days < 1 {
		days = 1
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	threshold := today.AddDate(0, 0, -(days - 1))
	stats := Stats{Days: days, TopThreads: []ThreadCount{}}
	current := ""
	selections := map[string]int{}
	touched := map[string]bool{}
	openNotes := map[string]bool{}
	for _, ev := range events {
		inWindow := !ev.Time.Before(threshold)
		switch ev.Type {
		case EventNoteAdded:
			if ev.Thread == "" {
				openNotes[ev.NoteID] = true
			}
			if inWindow {
				stats.Captures++
			}
		case EventNoteDone:
			delete(openNotes, ev.NoteID)
		case EventThreadFinished:
			if current == ev.Title {
				current = ""
			}
		case EventThreadSelected:
			if inWindow {
				if current != "" && current != ev.Title {
					stats.Switches++
				}
				selections[ev.Title]++
				touched[ev.Title] = true
			}
			current = ev.Title
		case EventContextSaved:
			if inWindow {
				touched[ev.Title] = true
			}
		}
	}
	stats.OpenInbox = len(openNotes)
	stats.ThreadsTouched = len(touched)
	stats.SwitchesPerDay = float64(stats.Switches) / float64(days)
	top := make([]ThreadCount, 0, len(selections))
	for title, count := range selections {
		top = append(top, ThreadCount{Title: title, Count: count})
	}
	slices.SortFunc(top, func(a, b ThreadCount) int {
		if c := b.Count - a.Count; c != 0 {
			return c
		}
		return strings.Compare(a.Title, b.Title)
	})
	if len(top) > topThreadsLimit {
		top = top[:topThreadsLimit]
	}
	stats.TopThreads = top
	return stats
}

// BuildStatus derives the compact eww bar status from the projected state.
func BuildStatus(s State, now time.Time) Status {
	title, thread, ok := CurrentThread(s)
	open := len(OpenNotes(PublicNotes(s)))
	st := Status{State: "off", Inbox: open}
	text := "CTX --"
	if ok {
		st.State = "active"
		st.Title = title
		st.Context = thread.Context
		st.Elapsed = formatClock(CurrentElapsed(s, now))
		st.Spent = formatClock(ThreadSpent(s, title, now))
		text = "CTX " + title
		if thread.Context != "" {
			text += " | " + thread.Context
		}
		st.ThreadNotes = len(OpenNotes(ThreadNotes(s, title)))
		if st.ThreadNotes > 0 {
			text += fmt.Sprintf(" | #%d", st.ThreadNotes)
		}
	}
	if open > 0 {
		text += fmt.Sprintf(" | +%d", open)
	}
	st.Text = text
	return st
}

// The generated digest lives between these markers in daily/YYYY-MM-DD.md so
// a rerun replaces it while other sections stay untouched.
const (
	digestStartMarker = "<!-- ctx-digest:start -->"
	digestEndMarker   = "<!-- ctx-digest:end -->"
)

// WeeklyDigestPath is the weekly digest file for an ISO week key.
func WeeklyDigestPath(dir, key string) string {
	return filepath.Join(weeklyDir(dir), key+".md")
}

// UpdateDailyDigest inserts or replaces the generated digest block in
// daily/YYYY-MM-DD.md. Sections outside the markers are kept.
func UpdateDailyDigest(dir, day, body string) (string, error) {
	path := filepath.Join(dailyDir(dir), day+".md")
	existing, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read daily note: %w", err)
	}
	block := digestStartMarker + "\n## digest\n\n" + strings.TrimRight(body, "\n") + "\n" + digestEndMarker + "\n"
	content, err := upsertDigestBlock(string(existing), day, block)
	if err != nil {
		return "", err
	}
	if err := writeFileAtomic(path, []byte(content)); err != nil {
		return "", fmt.Errorf("write daily note: %w", err)
	}
	return path, nil
}

// upsertDigestBlock places block under the day heading of a fresh note,
// replaces the marked block in an existing note, or inserts it after the
// heading when other sections already exist.
func upsertDigestBlock(existing, day, block string) (string, error) {
	if strings.TrimSpace(existing) == "" {
		return "# " + day + "\n\n" + block + "\n", nil
	}
	start := strings.Index(existing, digestStartMarker)
	if start < 0 {
		heading := "# " + day + "\n"
		rest, ok := strings.CutPrefix(existing, heading)
		if !ok {
			return block + "\n" + existing, nil
		}
		rest = strings.TrimLeft(rest, "\n")
		if rest == "" {
			return heading + "\n" + block + "\n", nil
		}
		return heading + "\n" + block + "\n" + rest, nil
	}
	endOffset := strings.Index(existing[start:], digestEndMarker)
	if endOffset < 0 {
		return "", fmt.Errorf("daily note has %s without %s", digestStartMarker, digestEndMarker)
	}
	end := start + endOffset + len(digestEndMarker)
	return existing[:start] + block + existing[end:], nil
}

// WriteWeeklyDigest replaces weekly/YYYY-Www.md with a generated digest.
func WriteWeeklyDigest(dir, key, text string) (string, error) {
	path := WeeklyDigestPath(dir, key)
	if err := writeFileAtomic(path, []byte(text)); err != nil {
		return "", fmt.Errorf("write weekly digest: %w", err)
	}
	return path, nil
}

// legacyState is the shape of the old state.json file.
type legacyState struct {
	Current string            `json:"current"`
	Threads map[string]Thread `json:"threads"`
}

const legacyStampLayout = "2006-01-02 15:04"

// MigrateLegacy converts the legacy state.json and inbox.md into events.jsonl
// once, then renames both files to *.legacy. It is a no-op when events.jsonl
// already exists or when neither legacy file is present.
func MigrateLegacy(dir string, now time.Time) error {
	if _, err := os.Stat(eventsPath(dir)); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat events: %w", err)
	}
	events, names, err := legacyEvents(dir, now)
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return nil
	}
	var b strings.Builder
	for _, ev := range events {
		if err := validateEvent(ev); err != nil {
			return fmt.Errorf("migrate legacy event: %w", err)
		}
		line, err := json.Marshal(ev)
		if err != nil {
			return fmt.Errorf("encode legacy event: %w", err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := writeFileAtomic(eventsPath(dir), []byte(b.String())); err != nil {
		return fmt.Errorf("write events: %w", err)
	}
	if len(events) > 0 {
		s, err := Project(events)
		if err != nil {
			return fmt.Errorf("project legacy events: %w", err)
		}
		if err := SaveSnapshot(dir, s, int64(b.Len())); err != nil {
			return err
		}
	}
	for _, name := range names {
		src := filepath.Join(dir, name)
		if err := os.Rename(src, src+".legacy"); err != nil {
			return fmt.Errorf("rename legacy %s: %w", name, err)
		}
	}
	return nil
}

func legacyEvents(dir string, now time.Time) ([]Event, []string, error) {
	var names []string
	var events []Event
	stateData, err := os.ReadFile(statePath(dir))
	switch {
	case err == nil:
		names = append(names, "state.json")
		var legacy legacyState
		if err := json.Unmarshal(stateData, &legacy); err != nil {
			return nil, nil, fmt.Errorf("parse legacy state.json: %w", err)
		}
		events = append(events, threadEvents(legacy, now)...)
	case !errors.Is(err, os.ErrNotExist):
		return nil, nil, fmt.Errorf("read legacy state.json: %w", err)
	}
	inboxData, err := os.ReadFile(inboxPath(dir))
	switch {
	case err == nil:
		names = append(names, "inbox.md")
		events = append(events, legacyNoteEvents(string(inboxData), now)...)
	case !errors.Is(err, os.ErrNotExist):
		return nil, nil, fmt.Errorf("read legacy inbox.md: %w", err)
	}
	return events, names, nil
}

func threadEvents(legacy legacyState, now time.Time) []Event {
	titles := make([]string, 0, len(legacy.Threads))
	for title := range legacy.Threads {
		titles = append(titles, title)
	}
	slices.SortFunc(titles, func(a, b string) int {
		// Emit the current thread last so its thread_selected sets the
		// selection without a duplicate event.
		if a == legacy.Current && b != legacy.Current {
			return 1
		}
		if b == legacy.Current && a != legacy.Current {
			return -1
		}
		ta, tb := legacy.Threads[a], legacy.Threads[b]
		if c := ta.Updated.Compare(tb.Updated); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	stamp := func(t time.Time) time.Time {
		if t.IsZero() {
			return now
		}
		return t
	}
	var events []Event
	for _, title := range titles {
		thread := legacy.Threads[title]
		at := stamp(thread.Updated)
		events = append(events, Event{Time: at, Type: EventThreadSelected, Title: title})
		if thread.Context != "" {
			events = append(events, Event{Time: at, Type: EventContextSaved, Title: title, Context: thread.Context})
		}
		if !thread.Finished.IsZero() {
			events = append(events, Event{Time: thread.Finished, Type: EventThreadFinished, Title: title})
		}
	}
	return events
}

func legacyNoteEvents(inbox string, now time.Time) []Event {
	var events []Event
	count := 0
	for _, line := range strings.Split(inbox, "\n") {
		body, ok := strings.CutPrefix(line, "- [ ] ")
		done := false
		if !ok {
			body, ok = strings.CutPrefix(line, "- [x] ")
			done = true
		}
		if !ok || strings.TrimSpace(body) == "" {
			continue
		}
		created, text := splitLegacyNote(body, now)
		count++
		id := fmt.Sprintf("n%d", count)
		events = append(events, Event{Time: created, Type: EventNoteAdded, NoteID: id, Text: text})
		if done {
			events = append(events, Event{Time: created, Type: EventNoteDone, NoteID: id})
		}
	}
	return events
}

// splitLegacyNote separates the "2006-01-02 15:04 " prefix old inbox.md lines
// carried from the note text.
func splitLegacyNote(body string, fallback time.Time) (time.Time, string) {
	stampLen := len(legacyStampLayout) + 1
	if len(body) > stampLen {
		if created, err := time.ParseInLocation(legacyStampLayout, body[:len(legacyStampLayout)], time.Local); err == nil {
			text := strings.TrimSpace(body[stampLen:])
			if text != "" {
				return created, text
			}
		}
	}
	return fallback, body
}

// HasDigest reports whether the log already recorded a digest for period and
// key.
func HasDigest(s State, period DigestPeriod, key string) bool {
	return slices.ContainsFunc(s.Digests, func(d DigestRecord) bool {
		return d.Period == period && d.Key == key
	})
}

func cloneState(s State) State {
	return State{
		Current:     s.Current,
		Threads:     cloneThreads(s.Threads),
		Notes:       slices.Clone(s.Notes),
		Digests:     slices.Clone(s.Digests),
		ActiveSince: s.ActiveSince,
	}
}

func cloneThreads(in map[string]Thread) map[string]Thread {
	if in == nil {
		return map[string]Thread{}
	}
	return maps.Clone(in)
}

func appendText(path, text string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	if _, err := f.WriteString(text); err != nil {
		_ = f.Close()
		return fmt.Errorf("append %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", path, err)
	}
	return nil
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create dir %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".ctx-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmp.Name()
	remove := true
	defer func() {
		if remove {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close %s: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename %s: %w", tmpName, err)
	}
	remove = false
	return nil
}
