package cloudsync

import (
	"context"
	"strings"
	"testing"

	"github.com/ericmason/aii/internal/store"
)

// indexOpen reopens the machine's database the way `aii index` does,
// which runs the pending data migrations.
func (m *machine) indexOpen(t *testing.T) {
	t.Helper()
	m.db.Close()
	db, err := store.OpenForIndex(m.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	m.db = db
	m.eng.DB = db
}

func (m *machine) roles(t *testing.T, agent, uid string) string {
	t.Helper()
	s, err := m.db.SessionByUID(agent, uid)
	if err != nil {
		t.Fatal(err)
	}
	if s == nil {
		return ""
	}
	rows, err := m.db.SessionMessages(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Role
	}
	return strings.Join(out, ",")
}

func mustPush(t *testing.T, m *machine) PushStats {
	t.Helper()
	st, err := m.eng.Push(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func mustPull(t *testing.T, m *machine) PullStats {
	t.Helper()
	st, err := m.eng.Pull(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// The data migration must leave copies pulled from another machine
// alone. The sync chain covers each message's role, so a relabeled copy
// no longer matches the owner's history. Here A's migration hasn't run
// (its database was busy, or it runs an older build) and A has indexed
// two messages it hasn't pushed. If B relabeled its copy, B's push
// would claim a newer epoch with three messages, and A's pull would
// replace its five with them.
func TestDataMigrationLeavesPulledCopiesAlone(t *testing.T) {
	repo := newTestRepo(t)
	a, b := newMachine(t, repo), newMachine(t, repo)

	sid := a.seed(t, "claude_code", "u1", "/a/u1.jsonl", "[tool_result] output one", "assistant reply", "typed prompt")
	mustPush(t, a)
	mustPull(t, b)

	b.indexOpen(t)
	if got := b.roles(t, "claude_code", "u1"); got != "user,assistant,user" {
		t.Errorf("B relabeled its pulled copy: roles = %s", got)
	}

	a.appendMsgs(t, sid, 3, "fourth", "fifth")
	mustPull(t, b)
	mustPush(t, b)
	mustPull(t, a)
	want := []string{"[tool_result] output one", "assistant reply", "typed prompt", "fourth", "fifth"}
	if got := a.contents(t, "claude_code", "u1"); !eq(got, want) {
		t.Fatalf("A contents = %v, want %v", got, want)
	}

	// The owner relabels its own session, and the copy on B follows.
	a.indexOpen(t)
	if ps := mustPush(t, a); ps.Pushed != 1 {
		t.Fatalf("A push after its migration = %+v, want 1 pushed", ps)
	}
	if pl := mustPull(t, b); pl.Superseded != 1 || pl.Conflicts != 0 {
		t.Fatalf("B pull = %+v, want 1 superseded and no conflicts", pl)
	}
	if got := b.contents(t, "claude_code", "u1"); !eq(got, want) {
		t.Errorf("B contents = %v, want %v", got, want)
	}
	if got := b.roles(t, "claude_code", "u1"); got != "tool,assistant,user,assistant,user" {
		t.Errorf("B roles = %s, want the owner's relabeled roles", got)
	}
}

// After the owner's migration relabels a session it already pushed, the
// next push uploads the relabeled copy even though no message was
// added, and a machine that pulls it gets role "tool". Afterward both
// sides settle: nothing more is pushed and nothing is lost.
func TestDataMigrationRelabelReachesOtherMachines(t *testing.T) {
	repo := newTestRepo(t)
	a, c := newMachine(t, repo), newMachine(t, repo)

	a.seed(t, "claude_code", "u1", "/a/u1.jsonl", "[tool_result] output one", "assistant reply", "typed prompt")
	a.seed(t, "claude_code", "u2", "/a/u2.jsonl", "nothing to relabel", "assistant reply")
	if ps := mustPush(t, a); ps.Pushed != 2 {
		t.Fatalf("first push = %+v, want 2 pushed", ps)
	}

	a.indexOpen(t)
	if ps := mustPush(t, a); ps.Pushed != 1 || ps.UpToDate != 1 {
		t.Fatalf("push after the migration = %+v, want the relabeled session pushed and the other up to date", ps)
	}

	mustPull(t, c)
	if got := c.roles(t, "claude_code", "u1"); got != "tool,assistant,user" {
		t.Errorf("C roles = %s, want tool,assistant,user", got)
	}

	if ps := mustPush(t, a); ps.Pushed != 0 || ps.Conflicts != 0 {
		t.Errorf("A push once settled = %+v, want nothing pushed", ps)
	}
	if ps := mustPush(t, c); ps.Pushed != 0 || ps.Conflicts != 0 {
		t.Errorf("C push = %+v, want nothing pushed", ps)
	}
	if pl := mustPull(t, a); pl.Superseded != 0 || pl.Conflicts != 0 || pl.Extended != 0 {
		t.Errorf("A pull once settled = %+v, want no changes", pl)
	}
	if got := a.contents(t, "claude_code", "u1"); len(got) != 3 {
		t.Errorf("A contents = %v, want 3 messages", got)
	}
}
