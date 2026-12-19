package state

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 19, 14, 32, 0, 0, time.FixedZone("CST", 8*60*60))

func TestSelectThreadAndSaveContext(t *testing.T) {
	base := State{Current: "a", Threads: map[string]Thread{
		"a": {Context: "old", Updated: testNow.Add(-time.Hour)},
	}}
	s := SelectThread(base, "b", testNow)
	if s.Current != "b" {
		t.Fatalf("current = %q, want b", s.Current)
	}
	if _, ok := s.Threads["b"]; !ok {
		t.Fatal("new thread missing")
	}
	if _, ok := base.Threads["b"]; ok {
		t.Fatal("SelectThread mutated the caller's map")
	}

	updated, err := SaveContext(s, "stuck on auth", testNow.Add(time.Minute))
	if err != nil {
		t.Fatalf("SaveContext: %v", err)
	}
	got := updated.Threads["b"]
	if got.Context != "stuck on auth" {
		t.Fatalf("context = %q", got.Context)
	}
	if !got.Updated.Equal(testNow.Add(time.Minute)) {
		t.Fatalf("updated = %v", got.Updated)
	}

	again := SelectThread(updated, "b", testNow.Add(2*time.Minute))
	if again.Threads["b"].Context != "stuck on auth" {
		t.Fatal("reselecting a thread must keep its context")
	}
}

func TestSaveContextWithoutCurrent(t *testing.T) {
	_, err := SaveContext(State{}, "x", testNow)
	if !errors.Is(err, ErrNoCurrentThread) {
		t.Fatalf("err = %v, want ErrNoCurrentThread", err)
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

func TestInboxLifecycle(t *testing.T) {
	dir := t.TempDir()
	items, err := OpenInbox(dir)
	if err != nil || len(items) != 0 {
		t.Fatalf("missing inbox: items=%v err=%v", items, err)
	}
	if err := AppendInbox(dir, testNow, "remember X"); err != nil {
		t.Fatalf("AppendInbox: %v", err)
	}
	if err := AppendInbox(dir, testNow.Add(time.Minute), "second"); err != nil {
		t.Fatalf("AppendInbox: %v", err)
	}
	items, err = OpenInbox(dir)
	if err != nil {
		t.Fatalf("OpenInbox: %v", err)
	}
	if len(items) != 2 || !strings.HasSuffix(items[0].Body, "remember X") {
		t.Fatalf("unexpected items: %+v", items)
	}

	body, err := CompleteInbox(dir, 1)
	if err != nil {
		t.Fatalf("CompleteInbox: %v", err)
	}
	if !strings.HasSuffix(body, "remember X") {
		t.Fatalf("done body = %q", body)
	}
	items, err = OpenInbox(dir)
	if err != nil || len(items) != 1 || !strings.HasSuffix(items[0].Body, "second") {
		t.Fatalf("after done: items=%+v err=%v", items, err)
	}
	data, err := os.ReadFile(inboxPath(dir))
	if err != nil {
		t.Fatalf("read inbox: %v", err)
	}
	if !strings.Contains(string(data), "- [x] ") {
		t.Fatalf("inbox missing checked item: %q", string(data))
	}
	if _, err := CompleteInbox(dir, 9); err == nil {
		t.Fatal("out-of-range index should fail")
	}
}

func TestWrapAndReview(t *testing.T) {
	dir := t.TempDir()
	path, err := AppendWrap(dir, testNow, "write RFC", Wrap{
		Learned: "read returns updated state",
		Stuck:   "auth handler location",
		Next:    "read auth handler",
	})
	if err != nil {
		t.Fatalf("AppendWrap: %v", err)
	}
	wantPath := filepath.Join(dir, "daily", "2026-12-19.md")
	if path != wantPath {
		t.Fatalf("path = %q, want %q", path, wantPath)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read daily note: %v", err)
	}
	for _, want := range []string{"## 14:32 - write RFC", "- learned: read returns updated state", "- stuck: auth handler location", "- next: read auth handler"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("daily note missing %q:\n%s", want, string(data))
		}
	}

	old := filepath.Join(dir, "daily", "2026-12-01.md")
	if err := os.WriteFile(old, []byte("- learned: old fact\n"), 0o644); err != nil {
		t.Fatalf("write old daily note: %v", err)
	}
	review, err := CollectReview(dir, testNow, 7)
	if err != nil {
		t.Fatalf("CollectReview: %v", err)
	}
	if len(review.Learned) != 1 || !strings.Contains(review.Learned[0], "read returns updated state") {
		t.Fatalf("learned = %v", review.Learned)
	}

	emptyPath, err := AppendWrap(dir, testNow, "", Wrap{})
	if err != nil || emptyPath != "" {
		t.Fatalf("empty wrap: path=%q err=%v", emptyPath, err)
	}
}

func TestStatus(t *testing.T) {
	st := BuildStatus(State{}, 0)
	if st.Text != "CTX --" || st.State != "off" {
		t.Fatalf("empty status = %+v", st)
	}
	s := State{Current: "write RFC", Threads: map[string]Thread{
		"write RFC": {Context: "stuck", Updated: testNow},
	}}
	st = BuildStatus(s, 2)
	if st.Text != "CTX write RFC | stuck | +2" || st.State != "active" || st.Inbox != 2 {
		t.Fatalf("active status = %+v", st)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s := SelectThread(State{}, "thread", testNow)
	s, err := SaveContext(s, "ctx", testNow)
	if err != nil {
		t.Fatalf("SaveContext: %v", err)
	}
	if err := Save(dir, s); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Current != "thread" || loaded.Threads["thread"].Context != "ctx" {
		t.Fatalf("loaded = %+v", loaded)
	}
	empty, err := Load(t.TempDir())
	if err != nil || empty.Current != "" || len(empty.Threads) != 0 {
		t.Fatalf("empty load: %+v err=%v", empty, err)
	}
}
