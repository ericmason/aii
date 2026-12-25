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
	return h.s.scanHistory(ctx, db, full, out, h.path)
}

func TestFullIndexKeepsHistoryOnlySessions(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "aii.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Session "r" also has a rollout, which is the better copy of it.
	rollout := filepath.Join(t.TempDir(), "rollout-r.jsonl")
	if err := os.WriteFile(rollout, []byte(metaLine("r", "")+msgLine("user", "from the rollout")), 0o644); err != nil {
		t.Fatal(err)
	}
	index(t, db, rollout, false)
	path := filepath.Join(t.TempDir(), "history.jsonl")
	lines := `{"session_id":"r","ts":1,"text":"in both"}
{"session_id":"a","ts":2,"text":"first a"}
{"session_id":"a","ts":3,"text":"second a"}
{"session_id":"b","ts":4,"text":"first b"}
`
	if err := os.WriteFile(path, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, full := range []bool{false, true, true} {
		if _, err := indexer.Run(context.Background(), db, []srcpkg.Source{historySource{New(), path}}, indexer.Options{Full: full}); err != nil {
			t.Fatal(err)
		}
		for uid, want := range map[string]string{"r": "from the rollout", "a": "first a", "b": "first b"} {
			s, err := db.SessionByUID("codex", uid)
			if err != nil || s == nil {
				t.Fatalf("full=%v: session %s = %v, %v", full, uid, s, err)
			}
			rows, err := db.SessionMessages(s.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 1 || rows[0].Content != want || s.Title != want {
				t.Errorf("full=%v: session %s has title %q and %d messages, want one, %q", full, uid, s.Title, len(rows), want)
			}
		}
	}
}
