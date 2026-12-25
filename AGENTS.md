# AGENTS.md

Guidance for AI coding agents interacting with this repository. Two
audiences:

1. **Agents USING `aii` as a tool** (via MCP or CLI) to recall past
   conversations — most of this file.
2. **Agents WORKING ON `aii`'s code** — the last section.

If you're a human, read `README.md` instead.

---

## 1. Using `aii` as an agent

`aii` is a local SQLite FTS index over your user's Claude Code / Codex
/ Cursor / pi / opencode / Gemini CLI / GitHub Copilot Chat / Aider / Cline / Roo Code transcripts. You can query it to recover context the user
expects you to "remember" — prior decisions, commands run, error
messages seen, implementations discussed.

### Preferred interface: MCP

If the user's client speaks MCP (Claude Code, Cursor, modern Codex),
`aii` runs as a registered MCP server and exposes these tools:

| Tool             | When to call                                                 |
|------------------|--------------------------------------------------------------|
| `search`         | Any "what did we...", "have I...", "how did I fix..." question |
| `list_sessions`  | "What was I working on last week?", time-window or workspace browse — no query needed |
| `get_session`    | After a search/list, to read exact surrounding messages       |
| `related`        | "Find more threads on this topic" after locating one         |
| `stats`          | Sanity check; only if you suspect the index is empty         |

**The chain pattern** — this is the #1 thing to learn:

```
search("webhook retry")          → hit with cite "cc/32e869ac:319"
get_session("cc/32e869ac:319")   → messages around ordinal 319
```

When you pass a cite token as the `session` arg and omit
`around`/`from`/`to`, the tool anchors on that cite's ordinal
automatically with `span` context. This is almost always what you
want — the snippet in search results is truncated, but `get_session`
returns full message text.

### CLI fallback

If MCP isn't wired up, shell out to `aii` directly. When stdout is
piped, `aii` switches to ndjson automatically — you don't need a
flag.

```sh
aii search 'webhook retry' --limit 5
aii sessions --since 7d --agent cc --ndjson    # browse a time window
aii show cc/32e869ac:319 --span 3 --max-msg-chars 2000 --format ndjson
aii related 32e869ac --limit 5
aii help --json                      # schema of commands + flags
```

Each ndjson line is a self-contained object; you don't need to track
state across lines.

### Cite tokens

`aii` stamps every excerpt and every message with a stable cite token:

```
<agent_code>/<short_uid>:<ordinal>    e.g.  cc/32e869ac:319
```

- `agent_code` ∈ {`cc`, `cdx`, `cur`, `pi`, `oc`, `gem`, `cop`, `aid`, `cln`, `roo`} (Claude Code, Codex, Cursor, pi, opencode, Gemini CLI, Copilot Chat, Aider, Cline, Roo Code)
- `short_uid` = shortest unique prefix, at least 8 chars, of the stored session uid (`store.CiteUID`). For opencode the stored uid drops the `ses_` prefix; for pi it starts with the id's last group, because pi's UUIDv7 ids start with a timestamp. Cline and Roo Code store the task ID as is; it starts with a timestamp, so tasks started close together get longer short ids.
- `ordinal` = 0-indexed position within the session

Regex: `^(cc|cdx|cur|pi|oc|gem|cop|aid|cln|roo)/[0-9A-Za-z_-]{8,}:\d+$`

Lookup (`store.SessionByRef`) prefers an exact id, then an exact id ignoring ASCII case, then an id prefix ignoring ASCII case. The token's agent code scopes the lookup first, so two agents' sessions that share an id stay reachable. A ref that still matches several sessions returns `*store.AmbiguousUIDError`; never pick one of its candidates.

**When you cite a claim to the user, use this token.** It's
copy-pasteable, unambiguous, and round-trips to `get_session` /
`aii show`.

### Token budgets

Sessions can be huge (tool-result dumps often exceed 10k tokens each).
Be defensive:

- `max_msg_chars` (MCP) / `--max-msg-chars` (CLI) — truncate each
  message. `4000` is a good default; `2000` when you want a lot of
  messages in one call.
- `--max-bytes N` (CLI only) — cap total output. Truncation marker is
  emitted so the stream stays parseable.
- `span` — stay tight. `span=3` gets you 7 messages; `span=10` gets
  you 21 and often blows your context.

If you need more context after truncation, make a second call with
`from`/`to` for the specific range you need.

### Role filter

`role=user` returns **only what the user typed** — extremely
high-signal when you're trying to reconstruct "what was I trying to
do?" as opposed to "what did the previous agent say?". `role=assistant`
is useful for "what solution was proposed." `role=tool` is tool output,
and `role=system` is text the agent's harness wrote on the user's
behalf (for Claude Code: skill bodies, local command output, task
notifications, messages from other agent sessions).

A source parser must not store harness-injected text or tool output as
role `user`. For Claude Code, the prefixes that mark injected text are
in `store.ClaudeCodeInjectedPrefixes`, which the parser and the data
migration in `internal/store/datamigrate.go` both read.

### Query idioms that work

- **Natural language** — `"webhook retry logic"` uses the porter
  tokenizer; handles stemming.
- **Code identifiers** — `"SessionUID"`, `"normalize_match"` — the
  trigram tokenizer finds these even though porter splits them.
- **Names with punctuation** — `store.go`, `my-plugin`, `isn't` — search
  for them as written.
- **Boolean operators** — uppercase `AND`, `OR`, and `NOT` between terms:
  `webhook NOT stripe`.
- **Exact phrases** — `'"api key rotation"'` (note the inner double
  quotes).
- **Narrow scope** early: `agent=cc since=30d workspace=/path` before
  widening.

### Query idioms that DON'T work

- Regexes — not supported.
- Short tokens (< 3 chars) — the trigram branch is skipped; porter
  still runs as prefix-match.

### When to search vs. when to trust context

Search when any of these are true:
- The user says "remember", "last time", "what did we", "how did I".
- A fact is load-bearing and you don't have it in the current
  conversation.
- You're about to make a recommendation that references prior work.

Don't search when:
- The answer is already in the current conversation.
- It's a general programming question unrelated to this user's work.
- You'd just be showing off — each search costs time and tokens.

---

## 2. Working on `aii`'s code as an agent

### Build / test

```sh
go build ./...                          # everything
go build -o /tmp/aii ./cmd/aii          # binary
go vet ./...                            # static check
```

```sh
go test ./...                           # parser fixtures and CLI unit tests
```

Tests cover the source parsers and parts of the CLI. Back them with a
live smoke test against a *copy* of `~/.local/share/aii/aii.db`
(`AII_DB=/path/to/copy aii index`), never the real one. Install to
`~/.local/bin/aii` after changes.

### Logging from a source

A source's scan walks thousands of items on every scheduled run, so a
line per item fills the scheduler's log forever. Log expected per-item
outcomes — a skipped record, a store the parser already counts in its
summary — through `logx.Verbosef`, which prints only under
`aii index --verbose`. Keep `log.Printf` for real errors and for the
one summary line a source writes per scan, and count every item in
that summary so a reader can tell nothing went missing.

Quiet one named condition, never a whole error path. A helper that
returns both "this record is empty" and "this database is locked" has
to tell them apart for you: give the expected case a sentinel error,
match it with `errors.Is`, and let everything else print. Reading the
error's text is not telling them apart — check the catalog, the file,
or whatever states the condition directly. `errEmptyValue` and
`errNoItemTable` in `internal/source/cursor/cursor.go` are the
examples.

### The index lock

One indexer runs at a time, and `aii compact` counts as one because it
is the other command that writes. `acquireIndexLock` in `cmd/aii/autoindex.go`
holds an exclusive advisory lock on `.index.lock` (`flock` on unix,
`LockFileEx` on Windows — `cmd/aii/filelock_*.go`) for the whole run, so
the kernel releases it when the process exits or is killed. Two rules
keep it sound:

- **Never unlink the lock file.** One process can lock an unlinked inode
  while another locks a new file at the same path, and both would run.
  Release truncates the file instead.
- **The PID in the file is for display only.** `aii cron status` prints
  it. Deciding ownership from a PID's liveness is what let two runs that
  both saw a dead PID remove the file and each claim the lock. The one
  exception is the transitional block in `acquireIndexLock`, which
  stands aside while the file names another live process because aii
  0.6.0 and earlier took no advisory lock; delete it, and its twin in
  `indexLocked`, once no such binary is in use. A process that exited
  but has not been reaped still has a process table entry, so a zombie
  indexer reads as live and costs a skipped interval until its parent
  reaps it.
- **"The lock cannot be evaluated" is a third outcome, never "held".**
  `acquireIndexLock` and `indexLocked` return an error for a lock file
  they cannot open and for a filesystem whose locks fail (ENOLCK,
  ENOTSUP). Folding that into "another indexer is running" stops
  scheduled indexing silently, because `--quiet` hides the message and
  the exit status stays 0. `aii index` returns the error; `aii cron
  status` prints `Lock:  unknown`.
- **Probe with a shared lock, and retry before giving up.**
  `aii cron status` must not make a scheduled run skip its interval, so
  the probe takes `LOCK_SH` and `acquireIndexLock` retries for
  `lockRetryWindow` before concluding the lock is held.
- **On Windows the lock covers one byte past the end of the file**, not
  the whole range. Windows byte-range locks are mandatory: locking the
  range that holds the PID would make every other handle's read fail,
  and `aii cron status` would report pid 0 for every running indexer.

### The scheduled job's environment

Everything about a scheduled run follows from the DB path: which
database it indexes, and which `cron.log` it writes and trims. The
installer takes that path from `AII_DB`, so `buildLaunchdPlist`,
`cronLine`, and `schtasksAction` all pass `AII_DB` to the job when it is
set. Add any further environment the indexer needs to all three.

Three rules go with that:

- **Resolve the path at install time.** `dbEnvOverride` and `dataDir`
  return absolute paths, because launchd runs the job from `/` and cron
  from `$HOME`, so a relative `AII_DB` would send the job elsewhere.
- **Quote every path, not just the new one.** The crontab line runs
  through `/bin/sh`, so the binary's path and the log's path go through
  `shellQuote` along with the database's. `shellQuote` also escapes `%`,
  which cron reads as a newline.
- **Refuse a command Task Scheduler would mangle.** `schtasksAction`
  rejects a `%` in the path, which `cmd` expands even inside quotes with
  no escape available on a command line, and a command over the
  documented 262-character `/TR` limit.

`aii index` trims `cron.log` to its last 1 MiB once it passes 8 MiB
(`trimLogFile` in `cmd/aii/cron.go`). The trim rewrites the file in
place, because launchd and the crontab `>>` redirect both hold it open
in append mode while the indexer runs.

### Module layout

```
cmd/aii/                 # CLI. One package: main.go, color.go, sync.go, cron.go…
internal/source/         # source.Source interface + per-agent parsers.
internal/source/claudecode
internal/source/codex
internal/source/cursor
internal/source/pi           # ~/.pi/agent/sessions JSONL, offset-based
internal/source/opencode     # opencode.db, opened read-only (mode=ro)
internal/source/gemini       # ~/.gemini/tmp/*/chats JSONL record log
internal/source/copilot      # VS Code chatSessions operation log / JSON
internal/source/aider        # .aider.chat.history.md, found per workspace
internal/source/cline        # Cline and Roo Code task storage (one parser)
internal/indexer/        # orchestrates Sources → single writer goroutine
internal/redact/         # regex-based secret scrubber used by the indexer
internal/store/          # sqlite schema, hybrid FTS search, migrations
internal/cloudsync/      # E2EE cross-machine sync engine (age + HMAC)
internal/cloudsync/remote# Remote iface: dir backend + S3 (stdlib SigV4)
internal/web/            # local HTTP UI + assets (embed.FS)
internal/tui/            # bubbletea two-pane UI
internal/mcpserver/      # stdio MCP server wrapping store
```

Dependencies kept minimal: `modernc.org/sqlite` (pure Go),
`charmbracelet/bubbletea+bubbles+lipgloss`, `mark3labs/mcp-go`,
`filippo.io/age` + `golang.org/x/crypto`/`x/term` (sync),
`mattn/go-isatty` (indirect). **Don't add cgo.** The "one static
binary, local-first" promise is the whole design: the ONLY code that
may touch the network is `internal/cloudsync` behind the explicit
`aii sync` opt-in (and `aii ask` shelling to a local CLI).

### Key invariants

- **Pure-Go SQLite.** `modernc.org/sqlite` only. No `mattn/go-sqlite3`,
  no `sqlite-vec`, no loadable extensions.
- **Single writer.** The indexer runs one goroutine writing to the DB;
  everything else is readers. Don't introduce concurrent writers.
- **External-content FTS gotcha.** `messages_fts` and
  `messages_fts_tri` are external-content tables. `COUNT(*)` delegates
  to `messages`, not the FTS shadow. Use `<table>_docsize` to detect
  empty indexes — see `trigramIndexStale`, and read both counts in one
  transaction: in separate statements a concurrent writer makes a
  current index look stale.
- **A delete leaves its text in the FTS index.** FTS5 answers the
  delete trigger by appending a marker; the old terms and the marker
  both stay on disk until a merge discards them. Reindexing a
  transcript deletes and reinserts its messages, so anything that
  replaces a large share of the corpus has to merge afterwards or the
  indexes keep a copy of what it replaced. `aii index --full` calls
  `store.OptimizeFTS`; `aii compact` calls it and then `store.Vacuum`,
  which is what returns the freed pages to the filesystem. Both are
  long writes under the index lock, by the rule below. Don't add the
  merge to incremental runs: the scheduler fires every five minutes
  and the merge reads and rewrites the whole index.
- **A checkpoint reports a blocked reader in its result row, not as an
  error.** `PRAGMA wal_checkpoint(TRUNCATE)` returns `busy, log,
  checkpointed`; a reader that holds the log gives `busy` 1 and a
  non-zero `log`, and the pragma itself succeeds. Run it through
  `Exec` and the log keeps a full copy of the database while the code
  reads it as emptied. Call `store.CheckpointTruncate`, which reads
  the row, retries, and returns `store.ErrCheckpointBusy`.
- **Only an index run rebuilds.** `store.Open` applies the cheap
  migrations; the rebuilds that read every message belong to
  `store.OpenForIndex`, which runs under the index lock. A query
  command that rebuilds holds the write lock for minutes and the
  indexer loses batches to `SQLITE_BUSY`.
- **A batch is one transaction, and a batch that fails is reindexed.**
  `indexer.apply` writes the delete, the session, the messages, the
  usage, and the index state together, retrying while the lock is held.
  A batch that still fails sets `index_state.needs_reindex` for its
  file; every source turns that into a from-the-start reparse through
  `source.FullForFile`. Never advance index state for a batch that did
  not commit.
- **A batch marks the `index_state` row its source reads back.** The
  indexer marks `Batch.MarkKey()`, which is `State.SourcePath` unless
  the source set `ReindexKey`. A source whose batch carries a key it
  never looks up again (Aider's per-chat key, the old path Gemini and
  Copilot delete when a session migrates) must set `ReindexKey` to the
  file it does look up, or a deferred batch is lost for good.
- **Triggers must be rewired, not additive.** `CREATE TRIGGER IF NOT
  EXISTS` is a no-op when the trigger exists with a different body.
  The trigram migration drops and recreates all three message
  triggers.
- **modernc.org/sqlite planner quirks.** Hits CTE in search.go MUST
  stay `AS MATERIALIZED` — the planner otherwise tries to inline
  `bm25()`/`snippet()` into window functions and errors with
  "unable to use function bm25 in the requested context".
- **Sync invariants** (`internal/cloudsync`):
  - Pull-imported sessions get synthetic `aii-sync://` source paths
    (`store.SyntheticSourcePath`). Never write one from an indexer
    path, and never let a pull overwrite a real path — that's what
    `UpsertSessionFromSync` exists for.
  - Remote bundle objects are immutable: written only via
    `PutIfAbsent`, never overwritten. New content = new version key
    `bundles/<name>/<epoch>-<count>-<head8>.age`.
  - Consistency is hash-chain prefix + epoch, never raw message
    counts. Divergence supersedes (epoch bump); it must never be
    merged by ordinal.
  - Exactly one side resolves a same-epoch conflict, and it is the
    pull: `applyBundle` keeps local content and claims the next epoch,
    so the following push supersedes. Push can't do it — when the
    remote is the longer side it has to defer — so if you remove the
    bump, the session stays in conflict on both sides forever.
  - GC only deletes a version it can prove is obsolete: any lower
    epoch, or a shorter same-epoch version whose chain head matches a
    prefix of the local copy that best holds. A shorter count alone is
    not proof of ancestry — a divergent sibling can be shorter.
  - `PutIfAbsent`'s check-then-put fallback (providers without
    `If-None-Match`) is only safe for keys under `bundles/`, which name
    their own contents. `keys/master.age` and the repo marker get a
    read-back, and a mismatch is reported as `ErrExists`.
  - Bundles are Encrypt-then-MAC; verify the MAC (which binds the
    object key) before any decryption. The age recipient key never
    lands on the remote in plaintext.
  - Lock discipline: `.sync.lock` serializes the sync workflow;
    `.index.lock` is taken only around local SQLite apply phases.
    Network I/O must never run while holding `.index.lock`.

### Adding a new source

1. Drop a package under `internal/source/<name>/` implementing
   `source.Source`:
   ```go
   type Source interface {
       Name() string
       Collect(ctx context.Context, state StateReader, out chan<- Batch) error
   }
   ```
2. Register it in `cmd/aii/main.go#selectSources`.
3. Agent-code mapping (the 3-letter cite prefix): update `shortAgent`
   in `cmd/aii/main.go` and `ShortAgent` in
   `internal/mcpserver/helpers.go`. Update `agent_codes` in `help
   --json` and the cite-token regex.
4. Update `README.md` (source list) and this file.
5. Never write to the agent's data. Open SQLite stores with `mode=ro` (not `immutable=1`, which ignores a live WAL), and skip the source in `--redact-sources`.
6. If the agent's files record token counts, put them in `Batch.Usage` (`store.Usage`). Give each API request a stable `Key` so reading the same bytes twice stores one row, and set `Cumulative` when the agent logs running totals instead of per-request counts. For running totals, set `Seq` to the line's absolute byte offset in the file (not the offset within the bytes read this run); reports order running totals by timestamp, then `Seq`, and treat any count that drops as a restart. Usage rows are keyed by session uid, not `sessions.id`, and `DeleteBySourcePath` leaves them in place; keep it that way, because usage must outlive the transcript.
7. Test the parser with synthetic fixtures in `internal/source/<name>/*_test.go`, including a second index pass that adds no rows.

### Recording real sessions for parser tests

`scripts/agent-fixtures/run.sh` installs the newest pi and opencode releases in a Docker container and runs a short two-turn chat with each through OpenRouter (read `README.md`, then write `notes.txt`). The container's HOME is a host directory under `~/scratch/aii-agent-runs/`, so the session files land on the host, where `aii` can index them with a throwaway `AII_DB`:

```sh
OPENROUTER_API_KEY=... scripts/agent-fixtures/run.sh all   # or pi, opencode
PI_CODING_AGENT_SESSION_DIR=~/scratch/aii-agent-runs/pi/home/.pi/agent/sessions AII_DB=/tmp/t.db aii index --source pi
XDG_DATA_HOME=~/scratch/aii-agent-runs/opencode/home/.local/share AII_DB=/tmp/t.db aii index --source opencode
```

The script header lists its settings (model, versions, output dir). A run costs under one cent with the default model. Gemini CLI is not covered because it only speaks Google's Gemini API, and Copilot Chat cannot run outside VS Code. Trimmed recordings live in `internal/source/pi/testdata/` and `internal/source/opencode/testdata/`; they contain only the script's prompts.

Aider, Cline CLI, and Roo CLI each have their own image and runner: `scripts/agent-fixtures/<tool>-run.sh <output-dir>` builds `<tool>.Dockerfile` and runs two short tasks with `<output-dir>` as the container's HOME. Pass the key as `OPENROUTER_API_KEY` or through a Docker env file named by `ENV_FILE`. The Roo CLI writes the key to `<output-dir>/.vscode-mock/global-storage/secrets.json`, so delete that file after the run. Trimmed recordings live in `internal/source/aider/testdata/recorded.md` and `internal/source/cline/testdata/recorded/`.

### Agent-mode CLI changes

Any new command that emits data should:

- Accept `--json`, `--ndjson`, `--pretty`, `--agent-mode` and respect
  them via `pickSearchFormat` (or similar). Default to ndjson when
  `!stdoutIsTTY`.
- Emit cite tokens in all outputs (pretty + ndjson + json).
- Accept `--max-bytes` and truncate with a marker, not a hard cut.
- If sliceable, accept `--around/--span`, `--from/--to`, `--role`,
  `--max-msg-chars`.

### MCP changes

Tool descriptions are the tool's documentation — agents read them at
listing time. When adding or changing a tool:

- Explain **when** to call it, not just what it does.
- Reference the cite-token grammar if it takes a session ref.
- Note mutual exclusions between params (e.g. `around` vs `from`/`to`).
- Keep required params genuinely required. Default sane values for
  everything else.

Both `structuredContent` and a text fallback must be set. Use
`mcp.NewToolResultStructured(payload, fallback)`.

### Redaction

`internal/redact` holds the secret patterns. The indexer applies them to
every message's content (and session title/summary) before writing,
unless the user passes `aii index --no-redact`. `--redact-sources` also
rewrites the JSONL transcript files in place — Cursor's SQLite store is
skipped, as are pi, opencode, Gemini CLI, Copilot Chat, Aider, Cline, and Roo Code. If you add a new secret shape, keep the placeholder pure ASCII
and free of `"` or `\` so running the pattern over a raw JSONL line
still leaves a parseable document.

### What to avoid

- Don't break the cite-token format. It's referenced in tool
  descriptions and by user-facing docs; agents have been taught it.
- Don't add a network dependency to the default path. Optional is
  fine (`aii ask` shells to an LLM CLI), but `aii index`, `aii search`,
  and MCP tools must work fully offline.
- Don't remove `--dry-run` from `aii ask`. It's how the tool composes
  with everything else.
- Don't index more than FTS can handle. Per-message is fine
  (~160k messages runs smoothly); per-token would not be.
