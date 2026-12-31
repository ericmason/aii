# Changelog

All notable changes to aii are documented here. Format follows [Keep a
Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/spec/v2.0.0.html). aii is
pre-1.0, so minor bumps may carry small breaking changes — those are
called out under **Changed** when they happen.

## [Unreleased]

### Fixed

- `aii search` and `aii show` now include Codex custom tool calls and text results from both custom and ordinary tools, including results split into blocks. To recover older calls, run `aii index --source codex --full`. Reindexing can shift later message numbers in those sessions.
- Claude Code searches now include prompts delivered while the agent was working. The next index run rereads available Claude Code transcripts once. Recovered messages can shift later message numbers in those sessions. Timers and forwarded agent messages appear as system messages.

## [0.7.0] - 2026-12-25

### Added
- Claude Code sessions take their title from Claude Code's own
  `ai-title` (for example, "Tab size reduction") when the transcript
  has one. Otherwise the title is the first line of the first prompt
  you typed; a slash command or `!` shell command is the title only
  when the session has no other prompt, and a session indexed while it
  had only a command gets your first typed prompt as its title once
  `aii index` reads one.
- `--role system` for `aii search` and `aii show`, and `role=system`
  in MCP `search` and `get_session`, return text an agent's harness
  wrote on your behalf. For Claude Code that is skill bodies, local
  command output and caveats, background task notifications,
  interruption notices, image metadata, messages from other agent
  sessions, and the summary that continues a compacted conversation.
- **End-to-end encrypted cloud sync** (`aii sync`) — replicate your
  indexed sessions across machines through storage you control: an
  S3-compatible bucket (AWS, Cloudflare R2, Backblaze B2, MinIO — no
  AWS SDK, SigV4 on the stdlib) or any synced folder (Dropbox, iCloud
  Drive, Syncthing, NFS). Everything is encrypted (age) and
  authenticated (HMAC, verified before decryption) on your machine; the
  provider sees only sizes, timing, and pseudonymous names. One
  passphrase joins new machines (`aii sync init --remote …`); syncs run
  unattended after that. Sessions travel as immutable versioned
  bundles with hash-chain prefix checking, so concurrent pushes can't
  clobber each other, divergent histories supersede rather than
  interleave, and cite tokens stay stable across machines. Includes
  `aii sync status [--json]`, `push`/`pull [--dry-run]`, and
  `aii sync purge <session> [--local]` to delete a session from the
  remote and stop future pushes. Pulled content re-passes redaction, so
  a `--no-redact` machine can't seed secrets into the others.
- `aii cron install --sync` — run `aii sync --quiet` after each
  scheduled background index, on all three platform schedulers.
- `aii doctor` now reports sync configuration and last-sync freshness.

### Changed
- The README's "zero network" promise is now "local-first": indexing,
  search, and MCP still work fully offline and nothing leaves your
  machine unless you explicitly enable `aii sync` (or `aii ask`).
- `aii index` uses much less CPU. Redaction runs a secret pattern only
  on messages that contain a fixed string the pattern needs, such as
  `ghp_`, and redacts exactly what it did before.

### Fixed
- `aii index` keeps every message of a Codex session that grows between
  runs. Before, it numbered new messages from 0 again and dropped those
  whose number was taken, lost a line that was half-written when it ran,
  and changed the session's title to a later prompt. To get back what
  earlier versions dropped, run `aii index --source codex --full`.
- `aii index` keeps Codex sessions that it knows only from
  `history.jsonl`. Before, `--full` deleted them, and so did a normal
  run after Codex trimmed that file.
- `aii search` finds words that contain punctuation, such as `store.go`,
  `my-plugin`, `ABC-123`, and `isn't`. Before, it removed the punctuation
  and looked only for `storego`, so a query with one of these words
  often returned nothing. It still finds the spelling without the
  punctuation: `sub-agent` also finds `subagent`.
- `aii search --role user` on Claude Code sessions no longer returns
  tool output and text Claude Code wrote on your behalf. Tool results
  are now role `tool`, as they already were for Codex, pi, Cline,
  Aider, and Gemini CLI, and injected text is role `system`. Session
  titles no longer start with `[tool_result …]`,
  `<local-command-caveat>`, or a skill body. The next `aii index` fixes
  rows already in the database, including sessions whose transcript
  Claude Code has since deleted, without growing the full-text
  indexes; it skips the fix and tries again on the following run if
  another process is writing to the database. With `aii sync`, each
  machine relabels roles only in the sessions it indexed from its own
  transcripts, on its next `aii index`, and leaves the roles in copies
  pulled from other machines alone; it fixes the titles of both. Its
  next `aii sync` uploads the relabeled sessions under a newer
  version, and other machines replace their copies when they pull it.
  A copy whose owning machine hasn't run this version yet keeps the
  old roles. When two machines index the same transcript, the one
  with more messages keeps them when the other pushes its relabeled
  copy first, and uploads them on its next `aii sync`. Two kinds of stored rows
  stay role `user` until `aii index --source cc --full`
  reparses them, and only while the transcript still exists: a message
  that mixed typed text with tool output, and injected text that
  carries none of the prefixes listed in the source.
- MCP clients no longer treat aii's tools (`search`, `get_session`,
  `related`, `list_sessions`, `stats`) as destructive, so clients that
  honor MCP read-only hints stop asking for your approval before each
  call. `aii mcp` now marks every
  tool as read-only, non-destructive, and idempotent, and as reading
  only the local index.
- `aii index` no longer logs that Cursor or opencode isn't installed.
  The scheduled job wrote three of these lines to `cron.log` on every
  run. `aii index --verbose` still shows them. An opencode
  folder that can't be read is now reported as an error.

## [0.6.3] - 2026-11-10

### Added
- `aii compact` merges both full-text indexes and rewrites the
  database without the pages that merge frees. On a 12.7 GiB database
  left by two full reindexes it returned 3.8 GiB in about fifteen
  minutes. Run it once on a database that is already oversized. It
  takes the index lock, so it will not stall a scheduled index run,
  and it refuses to start while an indexer holds the lock. `VACUUM`
  can need up to twice the size of the database in free disk space,
  part of it in the temporary directory, which may be on another
  volume; pass `--no-vacuum` to merge the indexes and leave the freed
  pages inside the file for later writes to reuse. If another aii
  process is reading the database, the write-ahead log cannot be
  emptied: `aii compact` says so and exits non-zero, and `aii index`
  logs it and still reports what it indexed.

### Fixed
- `aii index --full` no longer leaves the database holding a second
  copy of every message. A full reindex deletes and reinserts the
  whole corpus, and FTS5 answers a delete by appending a marker rather
  than erasing terms, so the replaced text stayed on disk and the
  indexes kept growing — a corpus that grew 5% over two full runs
  pushed the trigram index from 5.2 GB to 9.1 GB. A full run now
  merges both indexes before it finishes, which takes a few minutes on
  a large database and runs while the index lock is held. Incremental
  runs are unchanged.

## [0.6.2] - 2026-11-10

### Fixed
- `aii index` no longer loses sessions when another aii command is
  running. A query command used to rebuild the trigram index and the
  search covering index on open, which reads every message and holds
  SQLite's write lock for minutes on a large database; every batch the
  index run tried to write in that window failed with `database is
  locked (SQLITE_BUSY)`, was logged, and was dropped. Those rebuilds
  now belong to `aii index`, which runs them while it holds the index
  lock.
- The check for a stale trigram index no longer fires spuriously. It
  compared two counts read in separate statements, so a concurrent
  writer inserting between them made a current index look empty and
  triggered a full rebuild.
- A batch `aii index` cannot write is retried, and then recorded
  instead of dropped: the file is marked so the next run reads it from
  the start, even though its size and modification time have not
  changed. Before, the next incremental run skipped the file as
  unchanged and its messages and token usage were never indexed.
- Each batch is now written in one transaction. A batch that failed
  partway through used to leave the sessions it had already deleted
  gone, along with the file's index state.
- `aii index` exits non-zero and names the files when it cannot write
  a batch, and its summary line reports how many batches were deferred.
- A deferred batch now marks the file its parser reads back, so Aider
  sessions and migrated Gemini CLI and GitHub Copilot sessions recover
  on the next run. Aider files one batch per chat inside a history
  file, and Gemini and Copilot file one for a session's previous path
  when the session moves from `.json` to `.jsonl`; a mark on those keys
  was read by nobody, so an Aider chat stayed missing and a migrated
  session kept serving its old messages.
- An `aii index` run no longer fails when the trigram index needs a
  rebuild and another process holds the write lock. The rebuild is
  skipped, as the search covering index already was, and a later run
  does it.

## [0.6.1] - 2026-11-10

### Fixed
- Two indexers can no longer run at once. The index lock is now an exclusive advisory lock (`flock` on macOS and Linux, `LockFileEx` on Windows) held on `~/.local/share/aii/.index.lock` for the life of the run, so the operating system releases it when an indexer exits or is killed. Before, each run wrote its PID to the lock file and deleted the file when the owning PID looked dead, so two runs that started together could both delete it, both claim the lock, and both trim `cron.log`, losing log lines. `aii cron status` still reports the holder's PID, now read from the file for display only. **Let a running `aii index` finish before you upgrade**, because an indexer started by 0.6.0 or earlier takes no advisory lock. For this release the new binary also stands aside while the lock file names any other running process, so the two never index together; `aii cron status` reports that indexer the same way.
- `aii index` now fails with a message instead of skipping silently when it cannot tell whether another indexer is running. A lock file it cannot create, or a filesystem whose locks do not work (some network and FUSE mounts), used to read as "another indexer is running", which `--quiet` hid and which exited 0 — so scheduled indexing could stop for good without a word. `aii cron status` reports that state as `Lock:  unknown` rather than free.
- `aii cron install` run with `AII_DB` set now schedules a job that indexes that database. The LaunchAgent passes `AII_DB` to the job in `EnvironmentVariables`, the crontab line sets it before the command, and the Windows Task Scheduler action sets it through `cmd /c set`. Before, the schedule logged to the `cron.log` beside your `AII_DB` database but indexed the default `~/.local/share/aii/aii.db`, and trimmed the wrong log. A relative `AII_DB` is resolved at install time, because launchd runs the job from `/` and cron from your home directory. On Windows, a database path containing `%` is refused with an explanation, since `cmd` would expand it, and a scheduled command too long for Task Scheduler's 262-character limit is refused instead of being truncated into a task that cannot run. Installs on the default database are unchanged. Reinstall with `aii cron install` to pick up the fix.
- The crontab line `aii cron install` writes now survives a space, an apostrophe, or a `%` anywhere in the paths it names — the binary's, the log's, or the database's. Before, only an unusual character in the binary's own path was enough to produce a line that cron ran as the wrong command or not at all.

## [0.6.0] - 2026-11-10

### Added
- One-line install script for macOS and Linux — no Go toolchain
  required: `curl -fsSL
  https://raw.githubusercontent.com/ericmason/aii/main/scripts/install.sh
  | sh` auto-detects your OS/arch, downloads the matching prebuilt
  binary from the latest GitHub release, verifies its SHA-256 checksum,
  and installs it to `~/.local/bin`. Override the target dir with
  `AII_INSTALL_DIR` or pin a version with `AII_VERSION`.
- Index and search sessions from four more agents. `aii index` picks them up by default, and `--source`/`--agent` accept their names. aii only reads their files and never modifies them.
  - **pi** (`--agent pi`, cite prefix `pi/`): `~/.pi/agent/sessions`, or `PI_CODING_AGENT_SESSION_DIR` / `PI_CODING_AGENT_DIR` when set. Session names and compaction summaries become the session title and summary. Short ids come from the random end of pi's session id, so sessions started in the same minute get different cite tokens; `aii show` also accepts the full id pi prints.
  - **opencode** (`--agent opencode` or `oc`, cite prefix `oc/`): `~/.local/share/opencode/opencode.db`, honoring `XDG_DATA_HOME` and `OPENCODE_DB`. The database is opened read-only, so indexing is safe while opencode is running.
  - **Gemini CLI** (`--agent gemini` or `gem`, cite prefix `gem/`): `~/.gemini/tmp/*/chats`, honoring `GEMINI_CLI_HOME`. Both the JSONL session log and the older single-file JSON format are read, and rewinds are respected.
  - **GitHub Copilot Chat in VS Code** (`--agent copilot` or `cop`, cite prefix `cop/`): chat sessions from VS Code, VS Code Insiders, and VSCodium, including chats opened without a folder. Each session's workspace is the folder VS Code had open.
- `aii doctor` lists the data paths it reads for the new agents, and the web UI and TUI can filter by them.
- Aider chats are now indexed. aii reads `.aider.chat.history.md` from every workspace already in the index and its git root, plus any directories you list in the new `AII_AIDER_ROOTS` variable (a root that is your home directory skips `Library`, `AppData`, and media folders). Each `# aider chat started at` run becomes its own session. Filter with `--source aider` / `--agent aider`; cite tokens use `aid/`.
- Cline tasks are now indexed, from the VS Code extension (`globalStorage/saoudrizwan.claude-dev`, including VS Code Insiders, VSCodium, Cursor, and VS Code Server) and from the Cline CLI (`~/.cline/data`, honoring `CLINE_DATA_DIR` and `CLINE_DIR`). Filter with `--source cline` / `--agent cline`; cite tokens use `cln/`.
- Roo Code tasks are now indexed, from the VS Code extension (`globalStorage/rooveterinaryinc.roo-cline`) and the Roo CLI (`~/.vscode-mock/global-storage`). Filter with `--source roo` / `--agent roo`; cite tokens use `roo/`.
- `aii usage` reports token usage (input, output, cache write, cache read) from Claude Code and Codex transcripts, grouped with `--by day|month|model|agent|workspace|session` and filtered with `--since`, `--until`, `--agent`, and `--workspace`. `aii index` records usage as it reads transcripts and keeps it after the agent deletes them, so you keep usage history beyond Claude Code's 30-day transcript retention. Each Claude Code response counts once even though its transcript repeats it, and subagent usage counts toward the session that started the subagent. Run `aii index --full` once to record usage from transcripts already indexed. `aii help --json`, the README, and the aii skill describe the command.

### Changed
- README install instructions now lead with the one-line installer and
  manual prebuilt-binary download (with a per-platform asset table);
  `go install` / `go build` are now documented as the "from source"
  path for Go developers rather than the only option.
- `aii index --redact-sources` prints a note and skips pi, opencode, Gemini CLI, Copilot Chat, Aider, Cline, and Roo Code, because aii does not rewrite those agents' files.

### Fixed
- A forked Codex session (one started with `forked_from_id`, such as a Codex subagent) is now indexed as its own session. Before, its messages were added to the parent session, because the rollout repeats the parent's `session_meta` record. The next time aii reads a forked rollout that grew, it moves the fork's messages to the fork's own session; run `aii index --source codex --full` to split every session indexed before this fix.
- The scheduler's log, `~/.local/share/aii/cron.log`, no longer grows
  without bound. Two changes keep it small. Every `aii index` run first
  trims the log to its last 1 MiB once it passes 8 MiB, leaving a
  marker line where the older entries were; `aii cron status` now shows
  the log's path and current size. And indexing Cursor no longer writes
  a line per composer it skips: a scan that walked past thousands of
  empty Cursor records wrote thousands of
  `parse composerData: empty value` lines every five minutes, forever.
  Those per-item lines, and the one for a Cursor workspace database
  Cursor created and never filled in, now appear only under
  `aii index --verbose`. Only those two expected cases went quiet: a
  composer record aii cannot decode, and a workspace database that is
  locked, unreadable, or holding content aii cannot decode, are still
  reported on every run. The summary line now reads
  `cursor: composers seen=… emitted=… skipped=… parse_errors=…`, its
  `skipped` count includes the records it could not parse, and
  `parse_errors` counts the ones that failed for a reason worth
  looking at.
- `aii search` no longer fails with `fts5: syntax error near "*"` when
  the query contains an uppercase `AND`, `OR`, or `NOT`. These words
  now work as boolean operators between terms, so
  `aii search 'download OR extract'` matches either word and
  `aii search 'extract NOT download'` excludes the second. Lowercase
  `and`/`or`/`not` are still ordinary search terms. A query that starts
  with `NOT` matches nothing instead of everything containing the
  excluded word.
- A cite token such as `cdx/019a1b2c:12` no longer opens the wrong
  session. Codex session ids start with a timestamp, so sessions
  started within about a minute of each other shared the same 8-char
  short id, and `aii show`, `aii related`, and the MCP `get_session`
  and `related` tools opened an arbitrary one of them. Cite tokens now
  use the shortest id prefix that matches only one session (8 chars
  for most sessions, longer for those that would collide). An id that
  still matches several sessions is now an error that lists each
  match with its agent, id, start time, and title. A token you saved
  earlier still opens its session when it is that session's full id,
  or when no other session's id starts with the same characters.
  The token's agent code now picks the session when two agents share
  an id, and id matching ignores case again. `aii ui` shows the same
  short ids, and its preview opens the session you clicked even when
  another agent has one with the same id; so does the `aii tui`
  preview.
- `aii search` no longer hangs when the query contains a newline or
  carriage return.
- Claude Code sessions keep their original title when new turns are indexed. Before, each incremental index run retitled the session with the first user message it had just read.
- A Claude Code transcript line larger than 16 MiB no longer stops indexing of that file. aii logs a warning, skips the line, and indexes everything after it; before, nothing past that line was ever indexed.
- Indexing a Claude Code transcript while Claude Code is writing to it no longer drops or duplicates messages. aii now waits for a line to be complete before indexing it, and leaves lines written during the index run for the next run.
- `aii search` returns in seconds instead of minutes for common words
  such as `app` or `download` on a large index. Search now builds
  excerpt snippets only for the sessions it returns, not for every
  matching message, and looks up each match's session through a new
  index. The first command after upgrading builds that index once,
  which can take a minute or two on a multi-gigabyte index. Other aii
  commands keep working while it builds; their searches skip the index
  until it is ready.

## [0.5.1] - 2026-05-27

### Added
- `aii show --last --workspace DIR` (use `.` for the current directory)
  picks the most recent session in that workspace — handy when a fresh
  agent wants to pick up where the last one left off. By default the
  command skips any session whose transcript was touched in the last
  ~30 seconds, so a newly-started agent doesn't see its own in-flight
  session; pass `--include-active` to include it. The live file mtime
  is stat'd at call time so the filter works even when the index is
  minutes stale.

### Changed
- `--workspace` on `aii search`, `aii sessions`, `aii ask`, and the new
  `aii show --last --workspace` all resolve relative paths (including
  `.`) against the current directory. Previously `--workspace .`
  silently matched nothing because the index stores absolute paths.

## [0.5.0] - 2026-05-01

### Added
- `aii search`, `aii sessions`, and `aii related` now accept
  `--format pretty|json|ndjson` as an alternative to the
  `--pretty`/`--json`/`--ndjson` boolean flags.
- `aii show` now accepts `--ndjson`, `--json`, and `--pretty` boolean
  flags as aliases for `--format ndjson` / `--format ndjson` /
  `--format md`. `aii show <cite> --ndjson` no longer errors with
  `flag provided but not defined: -ndjson`.

### Changed
- `aii show --format` also tolerates `pretty`/`human` (→ `md`) and
  `json` (→ `ndjson`) so chained `search → show` works regardless of
  which format vocabulary the caller reaches for.

## [0.4.2] - 2026-05-01

### Fixed
- `aii show` and `aii related` now accept the full cite-token grammar
  (`<agent>/<short_uid>:<ordinal>`) that the skill docs and `aii help
  --json` already promised. Previously only a bare 8-char short_uid
  resolved; the prefixed form returned "session not found". When a
  cite carries a trailing `:<ordinal>` and no slice flag is set,
  `aii show` uses it as the implicit `--around` anchor.

## [0.4.1] - 2026-04-30

### Added
- `aii version` subcommand and top-level `--version` / `-v` / `-V`
  flags for quick version checks without parsing help text.

### Changed
- The aii skill now documents the `--ended-mid-task` filter on
  `aii sessions`.

## [0.4.0] - 2026-04-30

### Added
- `aii sessions` — browse sessions by metadata (time window, agent,
  workspace) without a full-text query. Pairs with `--since` /
  `--until` / `--order` / `--limit` / `--offset`.
- `--ended-mid-task` flag on `aii sessions` to surface only sessions
  whose final message was from a user or tool (interrupted or
  unfinished work).

## [0.3.2] - 2026-04-20

### Added
- Stale-index nudge: commands that read the index now warn when it
  hasn't been refreshed recently, prompting the user to run
  `aii index`.

## [0.3.1] - 2026-04-20

### Added
- Windows support for `aii cron install` via Task Scheduler
  (`schtasks`), matching the launchd / systemd paths on macOS / Linux.
- Cross-platform release workflow that builds and uploads binaries for
  macOS, Linux, and Windows on every tag.

## [0.3.0] - 2026-04-20

### Added
- Secret redaction during indexing: API keys, tokens, and PEM blocks
  are scrubbed from message content, titles, and summaries before
  being written. On by default; opt out with `aii index --no-redact`.
  `aii index --redact-sources` also rewrites JSONL transcripts in
  place (Cursor's SQLite store is skipped).
- Claude Code skill bundled under `skills/aii/SKILL.md` so agents
  using aii get the cite-token grammar and command surface
  automatically.
- Initial test coverage for the store and redaction packages, plus a
  Dependabot config for Go module updates.

### Changed
- `aii search` and friends no longer auto-run the indexer before
  querying. Indexing is now purely on-demand (`aii index`) or via the
  background cron, so reads are predictable and don't acquire the
  SQLite write lock.

### Internal
- The indexer ignores per-session `HANDOFF.md` notes so they don't
  pollute search results.

## [0.2.0] - 2026-04-17

### Added
- Initial public release of aii: index Claude Code, Codex, and Cursor
  transcripts into a local SQLite FTS5 database; search across all
  three; `aii show` / `aii ask` / `aii related` / `aii tui` /
  `aii serve` / MCP server over stdio.
- CI workflow and `scripts/release.sh` for tagging releases.

[Unreleased]: https://github.com/ericmason/aii/compare/v0.7.0...HEAD
[0.7.0]: https://github.com/ericmason/aii/compare/v0.6.3...v0.7.0
[0.6.3]: https://github.com/ericmason/aii/compare/v0.6.2...v0.6.3
[0.6.2]: https://github.com/ericmason/aii/compare/v0.6.1...v0.6.2
[0.6.1]: https://github.com/ericmason/aii/compare/v0.6.0...v0.6.1
[0.6.0]: https://github.com/ericmason/aii/compare/v0.5.1...v0.6.0
[0.5.1]: https://github.com/ericmason/aii/compare/v0.5.0...v0.5.1
[0.5.0]: https://github.com/ericmason/aii/compare/v0.4.2...v0.5.0
[0.4.2]: https://github.com/ericmason/aii/compare/v0.4.1...v0.4.2
[0.4.1]: https://github.com/ericmason/aii/compare/v0.4.0...v0.4.1
[0.4.0]: https://github.com/ericmason/aii/compare/v0.3.2...v0.4.0
[0.3.2]: https://github.com/ericmason/aii/compare/v0.3.1...v0.3.2
[0.3.1]: https://github.com/ericmason/aii/compare/v0.3.0...v0.3.1
[0.3.0]: https://github.com/ericmason/aii/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/ericmason/aii/releases/tag/v0.2.0
