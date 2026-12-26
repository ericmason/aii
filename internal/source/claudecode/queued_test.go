package claudecode_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ericmason/aii/internal/indexer"
	"github.com/ericmason/aii/internal/source"
	"github.com/ericmason/aii/internal/source/claudecode"
	"github.com/ericmason/aii/internal/store"
)

func TestQueuedTurns(t *testing.T) {
	root := t.TempDir()
	proj := filepath.Join(root, "proj")
	if err := os.Mkdir(proj, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(proj, "s1.jsonl")
	db, err := store.OpenForIndex(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	run := func() indexer.Stats {
		t.Helper()
		stats, err := indexer.Run(context.Background(), db, []source.Source{&claudecode.Source{Root: root}}, indexer.Options{})
		if err != nil {
			t.Fatal(err)
		}
		return stats
	}
	queue := func(op, text string) {
		appendLine(t, path, fmt.Sprintf(`{"type":"queue-operation","sessionId":"s1","operation":%q,"content":%q}`, op, text))
	}
	delivered := func(kind, prompt string) {
		appendLine(t, path, fmt.Sprintf(`{"type":"attachment","timestamp":"2026-01-01T01:02:09Z","sessionId":"s1","attachment":{"type":"queued_command","commandMode":"prompt","origin":{"kind":%q},"prompt":%s,"timestamp":"2026-01-01T01:02:03.456Z"}}`, kind, prompt))
	}
	queue("enqueue", "cancelled")
	queue("remove", "cancelled")
	queue("enqueue", "yes")
	if got := run().MessagesAdded; got != 0 {
		t.Errorf("queue metadata added %d turns", got)
	}
	queue("remove", "yes")
	delivered("human", `"yes"`)
	run()
	queue("enqueue", "yes")
	appendLine(t, path, userRecord("yes"))
	delivered("human", `[{"type":"text","text":"second"},{"type":"image"}]`)
	delivered("human", `"[Timer tm_1] remind me"`)
	delivered("human", `"From session 'Helper' on laptop: proceed"`)
	delivered("peer", `"proceed"`)
	appendLine(t, path, `{"type":"attachment","sessionId":"s1","attachment":{"type":"queued_command","commandMode":"task-notification","prompt":"job complete"}}`)
	appendLine(t, path, `{"type":"attachment","sessionId":"s1","timestamp":"2026-01-01T01:02:09Z","attachment":{"type":"queued_command","humanTurn":true,"prompt":"last"}}`)
	appendLine(t, path, `{"type":"attachment","sessionId":"s1","attachment":{"type":"queued_command","commandMode":"prompt","prompt":"unknown"}}`)
	appendLine(t, path, `{"type":"attachment","sessionId":"s1","attachment":{"type":"queued_command","origin":{"kind":"human"},"humanTurn":false,"prompt":"automated"}}`)
	appendLine(t, path, `{"type":"attachment","sessionId":"s1","attachment":{"type":"other","prompt":"ignore"}}`)
	run()
	check := func() {
		t.Helper()
		rows, err := db.Query("SELECT role,content,COALESCE(ts,0) FROM messages ORDER BY ordinal")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var users, system []string
		for rows.Next() {
			var role, content string
			var ts int64
			if err := rows.Scan(&role, &content, &ts); err != nil {
				t.Fatal(err)
			}
			if role == "system" {
				system = append(system, content)
			}
			if role == "user" {
				users = append(users, content)
				if len(users) == 1 && ts != time.Date(2026, 1, 1, 1, 2, 3, 0, time.UTC).Unix() {
					t.Errorf("lost original time %d", ts)
				}
				if content == "last" && ts != time.Date(2026, 1, 1, 1, 2, 9, 0, time.UTC).Unix() {
					t.Errorf("bad fallback %d", ts)
				}
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if len(system) != 6 {
			t.Errorf("system events %v", system)
		}
		if fmt.Sprint(users) != "[yes yes second last]" {
			t.Errorf("got human turns %v", users)
		}
	}
	check()
	// Simulate the index and unmarked file state written by the old parser.
	if _, err := db.Exec("DELETE FROM messages WHERE content='second'"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE index_state SET fingerprint=''"); err != nil {
		t.Fatal(err)
	}
	run()
	check()
	if run().SessionsTouch != 0 {
		t.Error("unchanged files should be skipped after upgrade")
	}
}

func TestUpgradeForwardedTurn(t *testing.T) {
	root := t.TempDir()
	proj := filepath.Join(root, "proj")
	if err := os.Mkdir(proj, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := store.OpenForIndex(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	appendLine(t, filepath.Join(proj, "s1.jsonl"), userRecord("[Timer tm_123] status"))
	appendLine(t, filepath.Join(proj, "s2.jsonl"), fmt.Sprintf(`{"type":"user","sessionId":"s2","message":{"content":%q}}`, "typed"))
	for i := 0; i < 2; i++ {
		stats, err := indexer.Run(context.Background(), db, []source.Source{&claudecode.Source{Root: root}}, indexer.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if _, err := db.Exec("UPDATE index_state SET fingerprint='old'"); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("UPDATE messages SET role='user'"); err != nil {
				t.Fatal(err)
			}
		} else if stats.MessagesAdded != 1 {
			t.Fatalf("rewrote %d messages, want 1", stats.MessagesAdded)
		}
	}
	var role string
	if err := db.QueryRow("SELECT role FROM messages WHERE content LIKE '[Timer%'").Scan(&role); err != nil || role != "system" {
		t.Fatalf("timer role %q: %v", role, err)
	}
}

// Older parsers could stop on a read error after saving the file's full
// size and mtime. The upgrade must recover ordinary turns past that offset.
func TestUpgradePartialRead(t *testing.T) {
	root := t.TempDir()
	proj := filepath.Join(root, "proj")
	if err := os.Mkdir(proj, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := store.OpenForIndex(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	path := filepath.Join(proj, "s1.jsonl")
	appendLine(t, path, userRecord("first"))
	appendLine(t, path, userRecord("second"))
	run := func() {
		t.Helper()
		if _, err := indexer.Run(context.Background(), db, []source.Source{&claudecode.Source{Root: root}}, indexer.Options{}); err != nil {
			t.Fatal(err)
		}
	}
	run()
	if _, err := db.Exec("DELETE FROM messages WHERE content='second'"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE index_state SET fingerprint='',last_offset=?", len(userRecord("first"))+1); err != nil {
		t.Fatal(err)
	}
	run()
	run()
	appendLine(t, path, userRecord("third"))
	run()
	var got string
	if err := db.QueryRow("SELECT group_concat(content, ',') FROM (SELECT content FROM messages ORDER BY ordinal)").Scan(&got); err != nil || got != "first,second,third" {
		t.Fatalf("recovered %q: %v", got, err)
	}
}
