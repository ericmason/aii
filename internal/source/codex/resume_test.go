package codex

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ericmason/aii/internal/indexer"
	srcpkg "github.com/ericmason/aii/internal/source"
	"github.com/ericmason/aii/internal/store"
)

func msgLine(role, text string) string {
	return fmt.Sprintf(`{"timestamp":"2026-01-02T10:00:01Z","type":"response_item","payload":{"type":"message","role":%q,"content":[{"type":"text","text":%q}]}}`, role, text) + "\n"
}

// Codex appends to a rollout for as long as the session lasts, so most
// messages reach the index in a run that starts partway into the file.
func TestRolloutKeepsMessagesAddedBetweenRuns(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "aii.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	path := filepath.Join(t.TempDir(), "rollout-a.jsonl")
	last := msgLine("assistant", "six")
	written := ""
	for _, part := range []string{
		metaLine("a", "") + msgLine("assistant", "one"),
		msgLine("user", "two") + msgLine("assistant", "three"),
		msgLine("user", "four") + msgLine("assistant", "five") + last[:len(last)/2], // still being written
		last[len(last)/2:],
	} {
		written += part
		if err := os.WriteFile(path, []byte(written), 0o644); err != nil {
			t.Fatal(err)
		}
		index(t, db, path, false)
	}

	s, err := db.SessionByUID("codex", "a")
	if err != nil || s == nil {
		t.Fatalf("session = %v, %v", s, err)
	}
	rows, err := db.SessionMessages(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rows {
		got = append(got, r.Content)
	}
	if want := []string{"one", "two", "three", "four", "five", "six"}; !slices.Equal(got, want) {
		t.Errorf("messages = %q, want %q", got, want)
	}
	if s.Title != "two" {
		t.Errorf("title = %q, want the first prompt, \"two\"", s.Title)
	}
}

type historySource struct {
	s    *Source
	path string
}

func (h historySource) Name() string { return "codex" }
func (h historySource) Scan(ctx context.Context, db *store.DB, full bool, out chan<- srcpkg.Batch) error {
	return h.s.scanHistory(ctx, db, full, map[string]bool{}, out, h.path)
}

func openDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "aii.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func indexHistory(t *testing.T, db *store.DB, path string, full bool) {
	t.Helper()
	if _, err := indexer.Run(context.Background(), db, []srcpkg.Source{historySource{New(), path}}, indexer.Options{Full: full}); err != nil {
		t.Fatal(err)
	}
}

// messages returns a session's title and its messages in order.
func messages(t *testing.T, db *store.DB, uid string) (title string, texts []string) {
	t.Helper()
	s, err := db.SessionByUID("codex", uid)
	if err != nil || s == nil {
		t.Fatalf("session %s = %v, %v", uid, s, err)
	}
	rows, err := db.SessionMessages(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		texts = append(texts, r.Content)
	}
	return s.Title, texts
}

func historyLineFor(uid, text string) string { return historyLineAt(uid, text, 1) }

func historyLineAt(uid, text string, ts int) string {
	return fmt.Sprintf(`{"session_id":%q,"ts":%d,"text":%q}`, uid, ts, text) + "\n"
}

// A session can have messages before its rollout is first read: from
// history.jsonl, or from another rollout with the same id.
func TestNewRolloutAddsToStoredSession(t *testing.T) {
	db, dir := openDB(t), t.TempDir()
	history := filepath.Join(dir, "history.jsonl")
	write(t, history, historyLineFor("r", "prompt"))
	indexHistory(t, db, history, false)
	for i, text := range []string{"one", "two"} {
		path := filepath.Join(dir, fmt.Sprintf("rollout-%d.jsonl", i))
		write(t, path, metaLine("r", "")+msgLine("user", text)+msgLine("assistant", text+" answer"))
		index(t, db, path, false)
	}
	title, got := messages(t, db, "r")
	if want := []string{"prompt", "one", "one answer", "two", "two answer"}; !slices.Equal(got, want) || title != "prompt" {
		t.Errorf("title %q, messages %q, want %q", title, got, want)
	}
}

// Codex drops the oldest lines of history.jsonl, and the index may then
// hold the only copy of those sessions.
func TestHistorySessionsAreNeverDeleted(t *testing.T) {
	db := openDB(t)
	path := filepath.Join(t.TempDir(), "history.jsonl")
	a1, a2 := historyLineFor("a", "first a"), historyLineFor("a", "second a")
	b, c, d := historyLineFor("b", "first b"), historyLineFor("c", "first c"), historyLineFor("d", "first d")
	for _, step := range []struct {
		text string
		full bool
	}{
		{a1 + a2 + b, false},
		{a1 + a2 + b, true},
		{a1 + a2 + b + c[:9], false}, // c is still being written
		{a1 + a2 + b + c, false},
		{d, false}, // trimmed
		{historyLineAt("a", "third a", 3) + d, true},
	} {
		write(t, path, step.text)
		indexHistory(t, db, path, step.full)
	}
	for _, uid := range []string{"a", "b", "c", "d"} {
		title, got := messages(t, db, uid)
		if want := "first " + uid; title != want || !slices.Equal(got, []string{want}) {
			t.Errorf("session %s: title %q, messages %q, want %q", uid, title, got, want)
		}
	}
}

// A full index has to apply redaction to a session indexed without it,
// and must not swap a rollout's messages for the one history prompt.
func TestFullHistoryReadReplacesListedSessions(t *testing.T) {
	db := openDB(t)
	path := filepath.Join(t.TempDir(), "history.jsonl")
	write(t, path, historyLineFor("a", "key AKIAIOSFODNN7EXAMPLE end")+historyLineFor("r", "prompt")+historyLineFor("p", "prompt"))
	indexHistory(t, db, path, false) // without redaction
	r, err := db.SessionByUID("codex", "r")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.Exec(`INSERT INTO messages (session_id, ordinal, role, ts, content) VALUES (?, 1, 'assistant', 1, 'answer')`, r.ID); err != nil {
		t.Fatal(err)
	}
	// Session p now comes from another machine.
	if _, err := db.DB.Exec(`UPDATE sessions SET source_path = 'aii-sync://m/p', title = 'synced' WHERE session_uid = 'p'`); err != nil {
		t.Fatal(err)
	}
	src := []srcpkg.Source{historySource{New(), path}}
	if _, err := indexer.Run(context.Background(), db, src, indexer.Options{Full: true, Redact: true}); err != nil {
		t.Fatal(err)
	}

	want := "key [REDACTED:aws-access-token] end"
	if title, got := messages(t, db, "a"); title != want || !slices.Equal(got, []string{want}) {
		t.Errorf("title %q, messages %q, want %q", title, got, want)
	}
	if _, got := messages(t, db, "r"); !slices.Equal(got, []string{"prompt", "answer"}) {
		t.Errorf("rollout session holds %q", got)
	}
	if title, _ := messages(t, db, "p"); title != "synced" {
		t.Errorf("synced session was replaced: title %q", title)
	}
}

// Older index runs could file later parts of a rollout under another id
// found there. Reading what was added since must leave that row alone.
func TestResumedRolloutKeepsMessagesUnderAnotherID(t *testing.T) {
	db := openDB(t)
	path := filepath.Join(t.TempDir(), "rollout-r.jsonl")
	text := metaLine("r", "") + msgLine("user", "one")
	write(t, path, text)
	index(t, db, path, false)
	id, err := db.UpsertSession(&store.Session{Agent: "codex", UID: "other", SourcePath: path})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.Exec(`INSERT INTO messages (session_id, ordinal, role, content) VALUES (?, 0, 'user', 'two')`, id); err != nil {
		t.Fatal(err)
	}
	write(t, path, text+metaLine("other", "")+msgLine("user", "three"))
	index(t, db, path, false)
	if _, got := messages(t, db, "other"); !slices.Equal(got, []string{"two"}) {
		t.Errorf("other session holds %q", got)
	}
	if _, got := messages(t, db, "r"); !slices.Equal(got, []string{"one", "three"}) {
		t.Errorf("session r holds %q", got)
	}
}

// Without a session_meta on line 1, a later one names the file. It must
// not be taken for the parent of a fork, whose stored row is deleted.
func TestRolloutWithoutMetaOnFirstLineGrows(t *testing.T) {
	db := openDB(t)
	path := filepath.Join(t.TempDir(), "rollout-r.jsonl")
	text := "\n" + metaLine("r", "")
	want := []string{"one", "two", "three"}
	for _, m := range want {
		text += msgLine("user", m)
		write(t, path, text)
		index(t, db, path, false)
	}
	if _, got := messages(t, db, "r"); !slices.Equal(got, want) {
		t.Errorf("messages %q, want %q", got, want)
	}
}

// The writer can lag behind the scan, so the scan itself has to remember
// that a session came from a rollout.
func TestHistorySkipsSessionsSentFromRollouts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".codex", "sessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "rollout-r.jsonl"), metaLine("r", "")+msgLine("user", "prompt"))
	write(t, filepath.Join(home, ".codex", "history.jsonl"), historyLineFor("r", "prompt")+historyLineFor("h", "other"))
	out := make(chan srcpkg.Batch, 10) // nothing is written to the database
	if err := New().Scan(context.Background(), openDB(t), false, out); err != nil {
		t.Fatal(err)
	}
	close(out)
	var got []string
	for b := range out {
		if b.Session.UID != "" {
			got = append(got, b.Session.UID+" "+filepath.Base(b.Session.SourcePath))
		}
	}
	if want := []string{"r rollout-r.jsonl", "h history.jsonl"}; !slices.Equal(got, want) {
		t.Errorf("sessions sent %q, want %q", got, want)
	}
}
