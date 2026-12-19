// Package state stores ctx's external working memory on disk.
//
// state.json holds named threads and the current thread. inbox.md is an
// append-only markdown checkbox list of quick captures. daily/*.md holds
// end-of-session wrap notes.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// ErrNoCurrentThread is returned when a command needs a selected thread.
var ErrNoCurrentThread = errors.New("no current thread")

// Thread is the saved context of one task thread.
type Thread struct {
	Context string    `json:"context"`
	Updated time.Time `json:"updated"`
}

// State is the persisted set of threads and the selected thread.
type State struct {
	Current string            `json:"current"`
	Threads map[string]Thread `json:"threads"`
}

// ThreadSummary is a thread with its display title and selection flag.
type ThreadSummary struct {
	Title   string
	Thread  Thread
	Current bool
}

// InboxItem is one unchecked item in inbox.md.
type InboxItem struct {
	Line int    // 1-based line number in inbox.md
	Body string // text after the "- [ ] " marker
}

// Wrap is the answer to the three end-of-session questions.
type Wrap struct {
	Learned string
	Stuck   string
	Next    string
}

// Review is the list of open inbox items and recent learned notes.
type Review struct {
	Inbox   []InboxItem
	Learned []string
}

// Status is the compact bar state encoded as JSON for eww.
type Status struct {
	Text    string `json:"text"`
	State   string `json:"state"`
	Title   string `json:"title"`
	Context string `json:"context"`
	Inbox   int    `json:"inbox"`
}

func statePath(dir string) string { return filepath.Join(dir, "state.json") }
func inboxPath(dir string) string { return filepath.Join(dir, "inbox.md") }
func dailyDir(dir string) string  { return filepath.Join(dir, "daily") }

// Load reads state.json. A missing file is an empty state.
func Load(dir string) (State, error) {
	data, err := os.ReadFile(statePath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return State{}, nil
	}
	if err != nil {
		return State{}, fmt.Errorf("read state: %w", err)
	}
	var s State
	if err := json.Unmarshal(data, &s); err != nil {
		return State{}, fmt.Errorf("parse state: %w", err)
	}
	if s.Threads == nil {
		s.Threads = map[string]Thread{}
	}
	return s, nil
}

// Save writes state.json atomically.
func Save(dir string, s State) error {
	if s.Threads == nil {
		s.Threads = map[string]Thread{}
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("encode state: %w", err)
	}
	data = append(data, '\n')
	if err := writeFileAtomic(statePath(dir), data); err != nil {
		return fmt.Errorf("save state: %w", err)
	}
	return nil
}

// SelectThread returns a state whose current thread is title, creating the
// thread when it does not exist yet. Existing threads keep their context and
// timestamp.
func SelectThread(s State, title string, now time.Time) State {
	threads := cloneThreads(s.Threads)
	if _, ok := threads[title]; !ok {
		threads[title] = Thread{Updated: now}
	}
	return State{Current: title, Threads: threads}
}

// SaveContext returns a state with the current thread's context replaced.
func SaveContext(s State, context string, now time.Time) (State, error) {
	if s.Current == "" {
		return s, ErrNoCurrentThread
	}
	threads := cloneThreads(s.Threads)
	thread, ok := threads[s.Current]
	if !ok {
		return s, fmt.Errorf("current thread %q missing from state", s.Current)
	}
	thread.Context = context
	thread.Updated = now
	threads[s.Current] = thread
	return State{Current: s.Current, Threads: threads}, nil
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

// Summaries returns all threads, newest updated first, with the current one marked.
func Summaries(s State) []ThreadSummary {
	list := make([]ThreadSummary, 0, len(s.Threads))
	for title, thread := range s.Threads {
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

// AppendInbox appends one timestamped unchecked item to inbox.md.
func AppendInbox(dir string, now time.Time, text string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create ctx dir: %w", err)
	}
	line := fmt.Sprintf("- [ ] %s %s\n", now.Format("2006-01-02 15:04"), text)
	if err := appendText(inboxPath(dir), line); err != nil {
		return fmt.Errorf("append inbox: %w", err)
	}
	return nil
}

// OpenInbox returns the unchecked items in inbox.md.
func OpenInbox(dir string) ([]InboxItem, error) {
	data, err := os.ReadFile(inboxPath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read inbox: %w", err)
	}
	var items []InboxItem
	for i, line := range strings.Split(string(data), "\n") {
		body, ok := strings.CutPrefix(line, "- [ ] ")
		if !ok || strings.TrimSpace(body) == "" {
			continue
		}
		items = append(items, InboxItem{Line: i + 1, Body: body})
	}
	return items, nil
}

// CompleteInbox marks the index-th open item (1-based) as checked and returns
// its body.
func CompleteInbox(dir string, index int) (string, error) {
	data, err := os.ReadFile(inboxPath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("inbox is empty")
	}
	if err != nil {
		return "", fmt.Errorf("read inbox: %w", err)
	}
	lines := strings.Split(string(data), "\n")
	open := 0
	for i, line := range lines {
		body, ok := strings.CutPrefix(line, "- [ ] ")
		if !ok || strings.TrimSpace(body) == "" {
			continue
		}
		open++
		if open != index {
			continue
		}
		lines[i] = "- [x] " + body
		if err := writeFileAtomic(inboxPath(dir), []byte(strings.Join(lines, "\n"))); err != nil {
			return "", fmt.Errorf("update inbox: %w", err)
		}
		return body, nil
	}
	return "", fmt.Errorf("inbox item %d out of range (have %d)", index, open)
}

// AppendWrap appends one wrap section to daily/YYYY-MM-DD.md. It returns an
// empty path when all three answers are empty.
func AppendWrap(dir string, now time.Time, thread string, w Wrap) (string, error) {
	if w.Learned == "" && w.Stuck == "" && w.Next == "" {
		return "", nil
	}
	day := now.Format("2006-01-02")
	path := filepath.Join(dailyDir(dir), day+".md")
	if err := os.MkdirAll(dailyDir(dir), 0o755); err != nil {
		return "", fmt.Errorf("create daily dir: %w", err)
	}
	_, statErr := os.Stat(path)
	newFile := errors.Is(statErr, os.ErrNotExist)
	if statErr != nil && !newFile {
		return "", fmt.Errorf("stat daily note: %w", statErr)
	}
	var b strings.Builder
	if newFile {
		fmt.Fprintf(&b, "# %s\n\n", day)
	}
	header := "## " + now.Format("15:04")
	if thread != "" {
		header += " - " + thread
	}
	b.WriteString(header + "\n")
	fields := []struct {
		label string
		value string
	}{
		{"learned", w.Learned},
		{"stuck", w.Stuck},
		{"next", w.Next},
	}
	for _, f := range fields {
		if f.value != "" {
			fmt.Fprintf(&b, "- %s: %s\n", f.label, f.value)
		}
	}
	b.WriteString("\n")
	if err := appendText(path, b.String()); err != nil {
		return "", fmt.Errorf("append daily note: %w", err)
	}
	return path, nil
}

// CollectReview returns open inbox items and learned lines from the last days
// of daily notes.
func CollectReview(dir string, now time.Time, days int) (Review, error) {
	inbox, err := OpenInbox(dir)
	if err != nil {
		return Review{}, err
	}
	entries, err := os.ReadDir(dailyDir(dir))
	if errors.Is(err, os.ErrNotExist) {
		return Review{Inbox: inbox}, nil
	}
	if err != nil {
		return Review{}, fmt.Errorf("read daily dir: %w", err)
	}
	if days < 1 {
		days = 1
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	threshold := today.AddDate(0, 0, -(days - 1))
	var names []string
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".md" {
			continue
		}
		day, err := time.ParseInLocation("2006-01-02", strings.TrimSuffix(entry.Name(), ".md"), now.Location())
		if err != nil || day.Before(threshold) {
			continue
		}
		names = append(names, entry.Name())
	}
	slices.Sort(names)
	var learned []string
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dailyDir(dir), name))
		if err != nil {
			return Review{}, fmt.Errorf("read daily note %s: %w", name, err)
		}
		day := strings.TrimSuffix(name, ".md")
		for _, line := range strings.Split(string(data), "\n") {
			rest, ok := strings.CutPrefix(line, "- learned: ")
			if ok && strings.TrimSpace(rest) != "" {
				learned = append(learned, day+" learned: "+rest)
			}
		}
	}
	return Review{Inbox: inbox, Learned: learned}, nil
}

// BuildStatus derives the compact eww bar status from state and inbox size.
func BuildStatus(s State, inbox int) Status {
	title, thread, ok := CurrentThread(s)
	st := Status{State: "off", Inbox: inbox}
	text := "CTX --"
	if ok {
		st.State = "active"
		st.Title = title
		st.Context = thread.Context
		text = "CTX " + title
		if thread.Context != "" {
			text += " | " + thread.Context
		}
	}
	if inbox > 0 {
		text += fmt.Sprintf(" | +%d", inbox)
	}
	st.Text = text
	return st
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
