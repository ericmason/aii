package store

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func userVersion(t *testing.T, db *DB) int {
	t.Helper()
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		t.Fatalf("user_version: %v", err)
	}
	return v
}

func sessionRoles(t *testing.T, db *DB, sid int64) string {
	t.Helper()
	rows, err := db.SessionMessages(sid)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range rows {
		out = append(out, r.Role)
	}
	return strings.Join(out, ",")
}

func sessionTitle(t *testing.T, db *DB, sid int64) string {
	t.Helper()
	var title string
	if err := db.QueryRow(`SELECT title FROM sessions WHERE id = ?`, sid).Scan(&title); err != nil {
		t.Fatal(err)
	}
	return title
}

// legacyDB returns a database holding Claude Code rows the way older
// parsers stored them, with PRAGMA user_version back at 0 as it is on a
// database no data migration has touched. It returns the ids of a
// Claude Code session and a Codex session.
func legacyDB(t *testing.T, path string) (cc, codex int64) {
	t.Helper()
	db, err := OpenForIndex(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cc = seed(t, db, &Session{Agent: "claude_code", UID: "cc-1", Title: "[tool_result id=toolu_01] ls output", SourcePath: "/gone.jsonl"}, []Message{
		{Ordinal: 0, Role: "user", Content: "[tool_result id=toolu_01] zebrafish listing"},
		{Ordinal: 1, Role: "user", Content: "<local-command-caveat>Caveat</local-command-caveat>"},
		{Ordinal: 2, Role: "user", Content: "<command-name>/output-style</command-name>"},
		{Ordinal: 3, Role: "user", Content: "Base directory for this skill: /x\n# skill"},
		{Ordinal: 4, Role: "user", Content: "Another Claude session sent a message:\nhi"},
		{Ordinal: 5, Role: "user", Content: "<local-command-stdout>Set model</local-command-stdout>"},
		{Ordinal: 6, Role: "user", Content: "[Request interrupted by user]"},
		{Ordinal: 7, Role: "user", Content: "<task-notification>\n<task-id>b1</task-id>"},
		{Ordinal: 8, Role: "user", Content: "fix the tabs\nplease"},
		{Ordinal: 9, Role: "assistant", Content: "[tool_result mentioned by assistant]"},
	})
	codex = seed(t, db, &Session{Agent: "codex", UID: "cdx-1", Title: "[tool_result] keep", SourcePath: "/c.jsonl"}, []Message{
		{Ordinal: 0, Role: "user", Content: "[tool_result] keep"},
	})
	if _, err := db.Exec(`PRAGMA user_version = 0`); err != nil {
		t.Fatal(err)
	}
	return cc, codex
}

const (
	legacyRoles   = "user,user,user,user,user,user,user,user,user,assistant"
	migratedRoles = "tool,system,user,system,system,system,system,system,user,assistant"
)

// An index run relabels Claude Code rows that older parsers stored as
// role "user", because the transcript may be gone and a reindex can't
// reach them. It runs once.
func TestOpenForIndex_RelabelsLegacyClaudeCodeRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aii.db")
	cc, codex := legacyDB(t, path)

	db, err := OpenForIndex(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if got := sessionRoles(t, db, cc); got != migratedRoles {
		t.Errorf("claude_code roles = %s, want %s", got, migratedRoles)
	}
	if got := sessionRoles(t, db, codex); got != "user" {
		t.Errorf("codex roles = %s, want untouched user", got)
	}
	if got := sessionTitle(t, db, cc); got != "fix the tabs" {
		t.Errorf("title = %q, want the first line of the first typed prompt", got)
	}
	if got := sessionTitle(t, db, codex); got != "[tool_result] keep" {
		t.Errorf("codex title = %q, want untouched", got)
	}
	if got := userVersion(t, db); got != len(dataMigrations) {
		t.Errorf("user_version = %d, want %d", got, len(dataMigrations))
	}

	// Search filters role on the messages table, so the relabeled row
	// must come back under role=tool and no longer under role=user.
	for role, want := range map[string]int{"tool": 1, "user": 0} {
		res, err := db.Search(Query{Text: "zebrafish", Agent: "claude_code", Role: role})
		if err != nil {
			t.Fatal(err)
		}
		if len(res) != want {
			t.Errorf("role=%s search returned %d sessions, want %d", role, len(res), want)
		}
	}

	// The migration runs once: a legacy-shaped row written after it (say
	// by an old binary) is left alone by the next index run.
	late := seed(t, db, &Session{Agent: "claude_code", UID: "cc-2", SourcePath: "/late.jsonl"}, []Message{
		{Ordinal: 0, Role: "user", Content: "[tool_result id=toolu_02] late"},
	})
	db.Close()
	again, err := OpenForIndex(path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if got := sessionRoles(t, again, late); got != "user" {
		t.Errorf("row written after the migration has role %s, want untouched user", got)
	}
}

// A session with only commands and injected text keeps the command as
// its title, as the parser does, and one with nothing typed at all
// keeps the title it had.
func TestOpenForIndex_RetitleFallsBackToCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aii.db")
	db, err := OpenForIndex(path)
	if err != nil {
		t.Fatal(err)
	}
	cmd := seed(t, db, &Session{Agent: "claude_code", UID: "cc-cmd", Title: "<local-command-caveat>x", SourcePath: "/a.jsonl"}, []Message{
		{Ordinal: 0, Role: "user", Content: "<local-command-caveat>x</local-command-caveat>"},
		{Ordinal: 1, Role: "user", Content: "<command-name>/init</command-name>"},
	})
	none := seed(t, db, &Session{Agent: "claude_code", UID: "cc-none", Title: "[tool_result id=x] out", SourcePath: "/b.jsonl"}, []Message{
		{Ordinal: 0, Role: "user", Content: "[tool_result id=x] out"},
	})
	long := seed(t, db, &Session{Agent: "claude_code", UID: "cc-long", Title: "Base directory for this skill: /y", SourcePath: "/c.jsonl"}, []Message{
		{Ordinal: 0, Role: "user", Content: "Base directory for this skill: /y"},
		{Ordinal: 1, Role: "user", Content: strings.Repeat("é", 250)},
	})
	if _, err := db.Exec(`PRAGMA user_version = 0`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	db, err = OpenForIndex(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := sessionTitle(t, db, cmd); got != "<command-name>/init</command-name>" {
		t.Errorf("title = %q, want the slash command", got)
	}
	if got := sessionTitle(t, db, none); got != "[tool_result id=x] out" {
		t.Errorf("title = %q, want the old title kept when nothing was typed", got)
	}
	if got, want := sessionTitle(t, db, long), strings.Repeat("é", 200)+"…"; got != want {
		t.Errorf("title = %q, want 200 characters and an ellipsis, as the parser cuts it", got)
	}
}

// A copy pulled with `aii sync` gets the same title its owner gets, since
// titles aren't part of what sync compares, but keeps its roles. Those
// arrive from the owner under a newer version. Its tool output and
// injected rows are still role user, so the title must skip them.
func TestOpenForIndex_RetitlesPulledCopiesWithoutRelabeling(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aii.db")
	owned, _ := legacyDB(t, path)
	db, err := OpenForIndex(path)
	if err != nil {
		t.Fatal(err)
	}
	pulled := seed(t, db, &Session{Agent: "claude_code", UID: "cc-pulled", Title: "[tool_result id=toolu_01] ls output", SourcePath: SyntheticSourcePath("claude_code", "cc-pulled")}, []Message{
		{Ordinal: 0, Role: "user", Content: "[tool_result id=toolu_01] zebrafish listing"},
		{Ordinal: 1, Role: "user", Content: "<local-command-caveat>Caveat</local-command-caveat>"},
		{Ordinal: 2, Role: "user", Content: "<command-name>/output-style</command-name>"},
		{Ordinal: 3, Role: "user", Content: "Base directory for this skill: /x\n# skill"},
		{Ordinal: 4, Role: "user", Content: "Another Claude session sent a message:\nhi"},
		{Ordinal: 5, Role: "user", Content: "<local-command-stdout>Set model</local-command-stdout>"},
		{Ordinal: 6, Role: "user", Content: "[Request interrupted by user]"},
		{Ordinal: 7, Role: "user", Content: "<task-notification>\n<task-id>b1</task-id>"},
		{Ordinal: 8, Role: "user", Content: "fix the tabs\nplease"},
		{Ordinal: 9, Role: "assistant", Content: "[tool_result mentioned by assistant]"},
	})
	pulledCmd := seed(t, db, &Session{Agent: "claude_code", UID: "cc-pulled-cmd", Title: "<local-command-caveat>x", SourcePath: SyntheticSourcePath("claude_code", "cc-pulled-cmd")}, []Message{
		{Ordinal: 0, Role: "user", Content: "[tool_result id=y] out"},
		{Ordinal: 1, Role: "user", Content: "<local-command-caveat>x</local-command-caveat>"},
		{Ordinal: 2, Role: "user", Content: "<command-name>/init</command-name>"},
	})
	pulledNone := seed(t, db, &Session{Agent: "claude_code", UID: "cc-pulled-none", Title: "[tool_result id=z] out", SourcePath: SyntheticSourcePath("claude_code", "cc-pulled-none")}, []Message{
		{Ordinal: 0, Role: "user", Content: "[tool_result id=z] out"},
		{Ordinal: 1, Role: "user", Content: "<system-reminder>r</system-reminder>"},
	})
	if _, err := db.Exec(`PRAGMA user_version = 0`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	db, err = OpenForIndex(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got, want := sessionTitle(t, db, pulled), sessionTitle(t, db, owned); got != want || got != "fix the tabs" {
		t.Errorf("pulled title = %q, owned title = %q, want both %q", got, want, "fix the tabs")
	}
	if got := sessionRoles(t, db, pulled); got != legacyRoles {
		t.Errorf("pulled roles = %s, want them untouched: %s", got, legacyRoles)
	}
	if got := sessionTitle(t, db, pulledCmd); got != "<command-name>/init</command-name>" {
		t.Errorf("pulled command title = %q, want the slash command", got)
	}
	if got := sessionTitle(t, db, pulledNone); got != "[tool_result id=z] out" {
		t.Errorf("pulled title = %q, want the old title kept when nothing was typed", got)
	}
}

// A query command must not run the data migration. It rewrites rows
// across the whole database and holds the write lock while it does,
// long enough on a large database for a concurrent index run to lose
// batches to SQLITE_BUSY.
func TestOpen_LeavesDataMigrationToTheIndexRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aii.db")
	cc, _ := legacyDB(t, path)

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := sessionRoles(t, db, cc); got != legacyRoles {
		t.Errorf("Open relabeled rows (%s); only an index run should", got)
	}
	if got := userVersion(t, db); got != 0 {
		t.Errorf("user_version = %d after Open, want 0", got)
	}
}

// An index run that would have to wait for the write lock skips the
// migration and opens anyway; the next run applies it.
func TestOpenForIndex_SkipsDataMigrationWhileDatabaseLocked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aii.db")
	cc, _ := legacyDB(t, path)

	release := holdWriteLock(t, path)
	start := time.Now()
	db, err := OpenForIndex(path)
	if err != nil {
		t.Fatalf("OpenForIndex while the write lock is held: %v", err)
	}
	if elapsed := time.Since(start); elapsed > BusyTimeout/2 {
		t.Errorf("OpenForIndex took %s; it waited for the write lock instead of skipping the migration", elapsed)
	}
	if got := sessionRoles(t, db, cc); got != legacyRoles {
		t.Errorf("roles = %s; the migration should have been skipped", got)
	}
	if got := userVersion(t, db); got != 0 {
		t.Errorf("user_version = %d, want 0 so the next run retries", got)
	}
	db.Close()
	release()

	later, err := OpenForIndex(path)
	if err != nil {
		t.Fatal(err)
	}
	defer later.Close()
	if got := sessionRoles(t, later, cc); got != migratedRoles {
		t.Errorf("roles after the lock cleared = %s, want %s", got, migratedRoles)
	}
}

// A migration that fails for a reason other than the lock (a full disk,
// say) must not fail the open: every command can still read the rows
// as they were. The transaction rolls back whole, trigger included, and
// the version stays put so a later run retries.
func TestOpenForIndex_SurvivesFailedDataMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aii.db")
	cc, _ := legacyDB(t, path)

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER block_role BEFORE UPDATE OF role ON messages
	                      BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	db, err = OpenForIndex(path)
	if err != nil {
		t.Fatalf("OpenForIndex failed on a migration error: %v", err)
	}
	if got := sessionRoles(t, db, cc); got != legacyRoles {
		t.Errorf("roles = %s; a failed migration must roll back", got)
	}
	if got := userVersion(t, db); got != 0 {
		t.Errorf("user_version = %d, want 0 after a failed migration", got)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'trigger' AND name = 'messages_au'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("messages_au trigger count = %d (err %v), want 1 after rollback", n, err)
	}
	if _, err := db.Exec(`DROP TRIGGER block_role`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	db, err = OpenForIndex(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := sessionRoles(t, db, cc); got != migratedRoles {
		t.Errorf("roles on the retry = %s, want %s", got, migratedRoles)
	}
}

// Relabeling rows must not rewrite their text in the full-text indexes.
// With the update trigger in place, every relabeled row was deleted and
// reinserted in both indexes, and FTS5 keeps the deleted copy until a
// merge: on a real 823 MB database the trigram index grew by half.
func TestDataMigration_LeavesFullTextIndexesAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aii.db")
	db, err := OpenForIndex(path)
	if err != nil {
		t.Fatal(err)
	}
	var msgs []Message
	for i := range 300 {
		msgs = append(msgs, Message{Ordinal: i, Role: "user",
			Content: fmt.Sprintf("[tool_result id=toolu_%03d] build output line %d retryWebhookHandler tok%x", i, i, i*7919)})
	}
	sid := seed(t, db, &Session{Agent: "claude_code", UID: "cc-big", Title: "[tool_result id=toolu_000] build", SourcePath: "/big.jsonl"}, msgs)
	if _, err := db.Exec(`PRAGMA user_version = 0`); err != nil {
		t.Fatal(err)
	}
	var triggerBefore string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'trigger' AND name = 'messages_au'`).Scan(&triggerBefore); err != nil {
		t.Fatal(err)
	}
	porterBefore, trigramBefore := ftsBytes(t, db, "messages_fts"), ftsBytes(t, db, "messages_fts_tri")
	db.Close()

	db, err = OpenForIndex(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := sessionRoles(t, db, sid); got != strings.TrimSuffix(strings.Repeat("tool,", 300), ",") {
		t.Fatalf("rows were not relabeled: %.40s…", got)
	}
	if got := ftsBytes(t, db, "messages_fts"); got != porterBefore {
		t.Errorf("messages_fts_data went from %d to %d bytes; the migration rewrote the porter index", porterBefore, got)
	}
	if got := ftsBytes(t, db, "messages_fts_tri"); got != trigramBefore {
		t.Errorf("messages_fts_tri_data went from %d to %d bytes; the migration rewrote the trigram index", trigramBefore, got)
	}
	for _, table := range []string{"messages_fts", "messages_fts_tri"} {
		q := fmt.Sprintf(`INSERT INTO %s(%s, rank) VALUES('integrity-check', 1)`, table, table)
		if _, err := db.Exec(q); err != nil {
			t.Errorf("%s integrity-check: %v", table, err)
		}
	}
	var triggerAfter string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'trigger' AND name = 'messages_au'`).Scan(&triggerAfter); err != nil {
		t.Fatalf("messages_au trigger missing after the migration: %v", err)
	}
	if triggerAfter != triggerBefore {
		t.Errorf("messages_au changed:\n got %s\nwant %s", triggerAfter, triggerBefore)
	}
	if got := countMatches(t, db, "messages_fts", "retryWebhookHandler"); got != 300 {
		t.Errorf("porter index matches %d rows, want 300", got)
	}
	if got := countMatches(t, db, "messages_fts_tri", `"WebhookHand"`); got != 300 {
		t.Errorf("trigram index matches %d rows, want 300", got)
	}

	// The trigger is back: a later content edit still reaches the index.
	if _, err := db.Exec(`UPDATE messages SET content = 'zanzibarquux' WHERE session_id = ? AND ordinal = 0`, sid); err != nil {
		t.Fatal(err)
	}
	if got := countMatches(t, db, "messages_fts", "zanzibarquux"); got != 1 {
		t.Errorf("content edit after the migration: porter matches %d, want 1", got)
	}
}
