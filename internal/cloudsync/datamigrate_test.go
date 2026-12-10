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

// Two machines can both index the same transcript from a real path, for
// example a synced ~/.claude. Both migrate, which clears both stored
// chains. Y has 3 messages and pushes first, under the next epoch. X
// has those 3 plus 2 it hasn't pushed. Y's copy is a prefix of X's, so
// X's pull must keep its 5 messages and adopt the epoch, and X's next
// push must extend the remote rather than bump the epoch again.
func TestHigherEpochPrefixKeepsLongerLocalCopy(t *testing.T) {
	repo := newTestRepo(t)
	x, y := newMachine(t, repo), newMachine(t, repo)

	first := []string{"[tool_result] output one", "assistant reply", "typed prompt"}
	sx := x.seed(t, "claude_code", "u1", "/x/u1.jsonl", first...)
	y.seed(t, "claude_code", "u1", "/y/u1.jsonl", first...)
	mustPush(t, x)
	mustPull(t, y)
	mustPush(t, y)

	x.appendMsgs(t, sx, 3, "fourth", "fifth")
	x.indexOpen(t)
	y.indexOpen(t)

	if ps := mustPush(t, y); ps.Pushed != 1 {
		t.Fatalf("Y push after its migration = %+v, want 1 pushed", ps)
	}
	if pl := mustPull(t, x); pl.Superseded != 0 || pl.Conflicts != 0 {
		t.Errorf("X pull = %+v, want no superseded copy and no conflict", pl)
	}
	want := []string{"[tool_result] output one", "assistant reply", "typed prompt", "fourth", "fifth"}
	if got := x.contents(t, "claude_code", "u1"); !eq(got, want) {
		t.Fatalf("X contents = %v, want its 5 messages kept", got)
	}

	if ps := mustPush(t, x); ps.Pushed != 1 || ps.Messages != 5 {
		t.Fatalf("X push = %+v, want its 5 messages pushed", ps)
	}
	if pl := mustPull(t, y); pl.Extended != 1 || pl.Conflicts != 0 {
		t.Errorf("Y pull = %+v, want 1 extended and no conflict", pl)
	}
	if got := y.contents(t, "claude_code", "u1"); !eq(got, want) {
		t.Errorf("Y contents = %v, want %v", got, want)
	}
	if got := y.roles(t, "claude_code", "u1"); got != "tool,assistant,user,assistant,user" {
		t.Errorf("Y roles = %s", got)
	}

	// Settled: nothing moves in either direction.
	for _, m := range []*machine{x, y} {
		if ps := mustPush(t, m); ps.Pushed != 0 || ps.Conflicts != 0 {
			t.Errorf("push once settled = %+v, want nothing pushed", ps)
		}
		if pl := mustPull(t, m); pl.Superseded != 0 || pl.Extended != 0 || pl.Conflicts != 0 {
			t.Errorf("pull once settled = %+v, want no changes", pl)
		}
	}
}

// Two machines index the same transcript and have both synced all 4
// messages. A's transcript shrinks to 2 and A pushes them under the next
// epoch. B already synced the longer history, so B must take A's 2
// messages; keeping its 4 would push the removed messages back to A.
// Then B's transcript shrinks too, and both machines must stay at 2.
func TestShrunkTranscriptReachesMachineThatSyncedLongerHistory(t *testing.T) {
	repo := newTestRepo(t)
	a, b := newMachine(t, repo), newMachine(t, repo)
	full := []string{"m0", "m1", "m2", "m3"}
	short := []string{"m0", "m1"}

	a.seed(t, "claude_code", "u1", "/a/u1.jsonl", full...)
	b.seed(t, "claude_code", "u1", "/b/u1.jsonl", full...)
	mustPush(t, a)
	mustPull(t, b)
	mustPush(t, b)
	if st, _ := b.db.GetSyncState("claude_code", "u1"); st == nil || st.Epoch != 1 || st.ChainCount != 4 {
		t.Fatalf("B state before the shrink = %+v, want epoch 1 with 4 messages", st)
	}

	if err := a.db.DeleteBySourcePath("/a/u1.jsonl"); err != nil {
		t.Fatal(err)
	}
	a.seed(t, "claude_code", "u1", "/a/u1.jsonl", short...)
	if ps := mustPush(t, a); ps.Pushed != 1 {
		t.Fatalf("A push after the shrink = %+v", ps)
	}
	if pl := mustPull(t, b); pl.Superseded != 1 {
		t.Errorf("B pull = %+v, want 1 superseded", pl)
	}
	if got := b.contents(t, "claude_code", "u1"); !eq(got, short) {
		t.Fatalf("B contents = %v, want %v", got, short)
	}
	mustPush(t, b)
	mustPull(t, a)
	if got := a.contents(t, "claude_code", "u1"); !eq(got, short) {
		t.Fatalf("A contents = %v, want %v", got, short)
	}

	// B's own transcript shrinks as well, and B reindexes it.
	if err := b.db.DeleteBySourcePath("/b/u1.jsonl"); err != nil {
		t.Fatal(err)
	}
	b.seed(t, "claude_code", "u1", "/b/u1.jsonl", short...)
	for _, m := range []*machine{b, a, b, a} {
		if ps := mustPush(t, m); ps.Conflicts != 0 {
			t.Errorf("push = %+v, want no conflict", ps)
		}
		if pl := mustPull(t, m); pl.Conflicts != 0 {
			t.Errorf("pull = %+v, want no conflict", pl)
		}
	}
	for name, m := range map[string]*machine{"A": a, "B": b} {
		if got := m.contents(t, "claude_code", "u1"); !eq(got, short) {
			t.Errorf("%s contents at the end = %v, want %v", name, got, short)
		}
	}
}

// When the owner's history gets shorter but stays a prefix of what it
// pushed before, a pulled copy must take the shorter version. Keeping
// the longer copy there would push the dropped messages back.
func TestPulledCopyTakesShorterOwnerVersion(t *testing.T) {
	repo := newTestRepo(t)
	a, b := newMachine(t, repo), newMachine(t, repo)

	a.seed(t, "claude_code", "u1", "/a/u1.jsonl", "m0", "m1", "m2", "m3")
	mustPush(t, a)
	mustPull(t, b)

	if err := a.db.DeleteBySourcePath("/a/u1.jsonl"); err != nil {
		t.Fatal(err)
	}
	a.seed(t, "claude_code", "u1", "/a/u1.jsonl", "m0", "m1")
	if ps := mustPush(t, a); ps.Pushed != 1 {
		t.Fatalf("A push after shortening = %+v", ps)
	}
	if pl := mustPull(t, b); pl.Superseded != 1 {
		t.Errorf("B pull = %+v, want 1 superseded", pl)
	}
	if got := b.contents(t, "claude_code", "u1"); !eq(got, []string{"m0", "m1"}) {
		t.Errorf("B contents = %v, want the owner's 2 messages", got)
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
