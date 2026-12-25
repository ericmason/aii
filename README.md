# aii — search every AI chat you've had locally

[![CI](https://github.com/ericmason/aii/actions/workflows/ci.yml/badge.svg)](https://github.com/ericmason/aii/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

`aii` indexes every conversation from your local AI coding agents into a
SQLite FTS5 database and makes them searchable from the CLI, a minimal
TUI, a local web UI, or — most importantly — as a tool your coding
agents can call directly over MCP.

Three things keep it useful:

- **One static binary.** Pure-Go SQLite (`modernc.org/sqlite`). No cgo,
  no extensions to load, no Python sidecar.
- **Local-first.** Nothing leaves your machine unless you opt in.
  `aii ask` can shell out to a local LLM CLI (`claude`, `codex`,
  `ollama`), and `aii sync` can replicate your index — end-to-end
  encrypted — to storage *you* control, but both are off until you
  turn them on. Indexing, search, and MCP work fully offline.
- **Agent-native.** A stdio MCP server, stable cite tokens, ndjson
  output on pipes, token budgets, and sliced reads — so an agent can
  drive it without regex-parsing pretty tables.

Indexed sources:
- **Claude Code** — `~/.claude/projects/*/*.jsonl`
- **Codex** — `~/.codex/sessions/**/rollout-*.jsonl` + `~/.codex/history.jsonl`
- **Cursor** — `~/Library/Application Support/Cursor/User/{workspaceStorage,globalStorage}/state.vscdb`
- **pi** — `~/.pi/agent/sessions/*/*.jsonl` (honors `PI_CODING_AGENT_SESSION_DIR` and `PI_CODING_AGENT_DIR`)
- **opencode** — `~/.local/share/opencode/opencode.db`, opened read-only (honors `XDG_DATA_HOME` and `OPENCODE_DB`)
- **Gemini CLI** — `~/.gemini/tmp/*/chats/` (honors `GEMINI_CLI_HOME`)
- **GitHub Copilot Chat in VS Code** — `chatSessions/` under each VS Code `workspaceStorage` folder, plus `globalStorage/emptyWindowChatSessions/`, for VS Code, VS Code Insiders, and VSCodium on macOS, Linux, and Windows
- **Aider** — `.aider.chat.history.md` in each project. Aider has no central store, so aii looks next to every workspace already in the index (and that workspace's git root), plus any directories listed in `AII_AIDER_ROOTS`.
- **Cline** — `~/.cline/data` (Cline CLI, or `$CLINE_DATA_DIR`, or `$CLINE_DIR/data`) and the VS Code extension's `globalStorage/saoudrizwan.claude-dev`
- **Roo Code** — the VS Code extension's `globalStorage/rooveterinaryinc.roo-cline` and the Roo CLI's `~/.vscode-mock/global-storage`

## Install

### One-line install (macOS / Linux)

```sh
curl -fsSL https://raw.githubusercontent.com/ericmason/aii/main/scripts/install.sh | sh
```

No Go toolchain required. This downloads the right prebuilt static
binary for your platform from the latest
[release](https://github.com/ericmason/aii/releases), verifies its
SHA-256 checksum, and installs it to `~/.local/bin/aii`.

Pin a version or change the target directory:

```sh
AII_VERSION=v0.5.1 curl -fsSL https://raw.githubusercontent.com/ericmason/aii/main/scripts/install.sh | sh
AII_INSTALL_DIR=/usr/local/bin curl -fsSL https://raw.githubusercontent.com/ericmason/aii/main/scripts/install.sh | sh
```

### Manual download

Every release ships prebuilt static binaries on the [releases
page](https://github.com/ericmason/aii/releases/latest). Each archive is
named `aii-<version>-<os>-<arch>.(tar.gz|zip)` and contains a single
`aii` binary (`aii.exe` on Windows). Pick the one for your platform:

| OS      | Apple Silicon / ARM      | Intel / x86-64           |
|---------|--------------------------|--------------------------|
| macOS   | `darwin-arm64` (.tar.gz) | `darwin-amd64` (.tar.gz) |
| Linux   | `linux-arm64` (.tar.gz)  | `linux-amd64` (.tar.gz)  |
| Windows | `windows-arm64` (.zip)   | `windows-amd64` (.zip)   |

For example, on Apple Silicon macOS:

```sh
ver=v0.5.1
curl -fsSLO https://github.com/ericmason/aii/releases/download/$ver/aii-$ver-darwin-arm64.tar.gz
tar xzf aii-$ver-darwin-arm64.tar.gz
mv aii-$ver-darwin-arm64/aii ~/.local/bin/
```

Each release also publishes `SHA256SUMS` if you want to verify the
download. Make sure your install dir is on `PATH` — `~/.local/bin`
usually is; otherwise add `export PATH="$HOME/.local/bin:$PATH"` to your
shell rc.

### From source (Go developers)

```sh
go install github.com/ericmason/aii/cmd/aii@latest
```

Or clone and build locally:

```sh
git clone https://github.com/ericmason/aii.git
cd aii
go build -o ~/.local/bin/aii ./cmd/aii
```

That's it. The database lives at `$AII_DB` or
`~/.local/share/aii/aii.db`, created on first run.

## Quick start

```sh
aii index                      # scan every source, incrementally
aii search "webhook retry"     # find conversations that touched it
aii sessions --since 7d        # browse everything from the last week
aii show <session-uid>         # print the whole session
aii ask  "how did I fix the webhook retries?"  # RAG over your chats
```

Run `aii help` for a command list, or `aii help --json` to dump a
machine-readable schema (commands, flags, cite-token grammar).

## Commands

### `aii index` — build/update the index

```
aii index [--source all|cc|codex|cursor|pi|opencode|gemini|copilot|aider|cline|roo] [--full] [--verbose]
          [--no-redact] [--redact-sources]
```

Each source parses its own format and emits batches of
`(session, new-messages)`. JSONL sources tail-follow by byte offset;
Cursor composers are fingerprinted by bubble count, so only new bubbles
are re-read. Aider history files are re-read from the start of their
last chat session; Cline and Roo Code tasks are re-read when the file
changes, and only messages past the previously indexed prefix are
added. A single writer goroutine applies batches inside
per-session transactions.

pi files are append-only and tail-follow by byte offset like the other JSONL sources. opencode, Gemini CLI, and Copilot Chat rewrite earlier messages in place, so aii re-reads a whole session when it changes (by row counts and update times for opencode, by file size and mtime for the others) and replaces what it had indexed for it.

Incremental by default; `--full` reads every transcript again and
replaces what it had indexed for it. Codex sessions that Codex has since
trimmed from `history.jsonl` stay as they are, so a full run can't redact
them. A full run then merges the full-text indexes, so they do not keep a
copy of everything it replaced; run
[`aii compact`](#aii-compact--shrink-the-database-file) afterwards to
return the space that merge frees to the filesystem. `--verbose`
logs each session as it's written, logs each item a source skips, and
runs an `ANALYZE` at the end. Without it, a source logs only its
summary line, so a scheduled run stays a few lines long however many
items it walks past.

**Redaction.** By default, common secret shapes (Anthropic/OpenAI/GitHub
tokens, AWS access keys, JWTs, PEM-armored private keys, passwords in
URLs, Authorization headers, …) are scrubbed out of message content
*before* it lands in the index, replaced with `[REDACTED:<label>]`.
Pass `--no-redact` to keep raw content. Pass `--redact-sources` to also
rewrite the underlying transcript files in place — this is destructive
and only touches JSONL sources (Claude Code + Codex); Cursor's SQLite
store is skipped, and so are pi, opencode, Gemini CLI, Copilot Chat, Aider, Cline, and Roo Code, which aii only reads. The list of patterns lives in
[`internal/redact/redact.go`](internal/redact/redact.go); add to it if
your workflow has a proprietary token shape.

### `aii search` — hybrid full-text search

```
aii search <query> [--agent cc|codex|cursor|pi|opencode|gemini|copilot|aider|cline|roo] [--workspace DIR] [--role user|assistant|tool|thinking|system]
                   [--since 7d|2026-01-01] [--limit 20] [--offset 0]
                   [--pretty|--ndjson|--json] [--agent-mode] [--max-bytes N]
```

Searches two FTS5 indexes in parallel (see **Query syntax** below),
dedupes by message id, returns one `Result` per session with up to 3
top excerpts each.

Output mode resolution:
- `--json`, `--ndjson`, `--pretty` win explicitly, in that order.
- If none: **pretty** on a TTY, **ndjson** when piped.
- `--agent-mode` or `AII_AGENT=1` force ndjson regardless.

### `aii sessions` — browse sessions by time / agent / workspace

```
aii sessions [--agent cc|codex|cursor|pi|opencode|gemini|copilot|aider|cline|roo] [--workspace DIR]
             [--since 7d|2026-01-01] [--until 1d|2026-01-15]
             [--limit 50] [--offset 0] [--order asc|desc]
             [--pretty|--ndjson|--json] [--max-bytes N]
```

The "what was I working on last week?" entry point. No full-text
query — just a metadata listing of sessions ordered by time, with
title, workspace, and message count per session. Pair with
`aii show <uid>` to open any thread, or pipe to your shell:

```sh
aii sessions --since 7d                           # last week
aii sessions --since 30d --until 7d --agent cc    # 3-week window, Claude Code only
aii sessions --workspace "$HOME/code/myproject"   # everything in one repo
aii sessions --since 1d --ndjson | jq .uid        # pipe-friendly
aii sessions --since 7d --ended-mid-task          # interrupted threads only
```

`--ended-mid-task` filters to sessions whose final message was from
the user or a tool — meaning the assistant never got the last word.
Useful for finding threads where you closed the terminal mid-task or
the agent crashed before responding.

### `aii show` — print a session (full or sliced)

```
aii show <uid>|--last [--format md|plain|ndjson]
                      [--around N --span M] [--from N --to M]
                      [--role ...] [--max-msg-chars N] [--max-bytes N]
```

Accepts a full uid or any prefix that matches one session. Slicing options:
- `--around 42 --span 3` — ±3 messages around ordinal 42.
- `--from 40 --to 60` — inclusive ordinal range.
- Neither — full session.

`--role user` is great for "remind me what I was asking about."
`--max-msg-chars` truncates each message; `--max-bytes` caps the total
output. `ndjson` format emits one JSON object per message with a cite
token.

### `aii ask` — retrieval-augmented Q&A over your corpus

```
aii ask <question> [--k 6] [--context 2]
                   [--agent ..] [--workspace ..] [--since ..]
                   [--cmd "claude -p"] [--dry-run] [--show-sources]
                   [--max-msg-chars 4000]
```

Runs `search`, pulls ±`context` messages around each hit's best
excerpt, builds a grounded markdown prompt with citation instructions
(`[uid:ordinal]`), and pipes it to a local LLM CLI.

Command resolution: `--cmd` → `$AII_ASK_CMD` → `claude -p` if on PATH →
`codex exec` if on PATH → error.

`--dry-run` prints the prompt to stdout instead of running anything;
use it for composition: `aii ask "..." --dry-run | ollama run llama3`.

### `aii related` — pivot to similar sessions

```
aii related <uid> [--limit 10] [--agent ..] [--since ..]
                  [--json|--ndjson|--pretty] [--max-bytes N]
```

Uses the source session's title (falling back to summary, then first
substantive user message) as a query seed and runs hybrid search with
the source uid excluded. Good for "I remember discussing this across a
few threads — find them all."

### `aii mcp` — run as an MCP server

```
aii mcp
```

Stdio JSON-RPC 2.0 MCP server. Exposes four tools: `search`,
`get_session`, `related`, `stats`. See **Using from coding agents**
below.

### `aii stats` / `aii doctor`

`stats` prints session/message counts per agent and the latest
timestamp. `doctor` shows the DB path, source paths, and per-agent
counts — run it first if something looks off.

### `aii compact` — shrink the database file

```
aii compact [--no-vacuum] [--quiet]
```

Merges both full-text indexes and then rewrites the database without
the pages that merge frees.

FTS5 does not erase a deleted message's terms. The delete trigger
appends a marker, and the terms and the marker both stay on disk until
a merge discards them. Reindexing a transcript deletes and reinserts
its messages, so an index that has been rebuilt a few times holds
several copies of text no search can return. SQLite merges small runs
of segments as they are written, but on a large index those automatic
merges never reach the oldest segments.

`aii index --full` merges the indexes itself, which stops the growth.
`aii compact` is what gives the space back: run it once on a database
that is already large, or after a full reindex when you want the file
smaller rather than reused.

Both steps hold SQLite's write lock for minutes on a large database,
so `aii compact` takes the index lock and refuses to run while an
indexer holds it.

Emptying the write-ahead log is what hands the space back, and that
needs every reader out of the way. If another aii process is reading
the database — `aii serve`, `aii tui`, a query — `aii compact` waits a
few seconds, then says so and exits non-zero. The database is intact
and the merge is kept; only the space is still spoken for, and the
next index run or `aii compact` releases it. `aii index` reports the
same condition and still indexes.

Both also need temporary disk space. The merge goes through the
write-ahead log, which grows to about the size of the indexes it
rewrites. `VACUUM` writes a second copy of the database and a
temporary file alongside it, so it can need [up to twice the size of
the database](https://www.sqlite.org/lang_vacuum.html), part of it in
the temporary directory, which may be on another volume. Keep that
much free; `VACUUM` rolls back and leaves the original intact if it
runs out. Pass `--no-vacuum` to merge the indexes and leave the freed
pages inside the file for later writes to reuse.

### `aii usage` — token usage over time

```
aii usage --since 2026-01-01 --by month
aii usage --since 30d --by day,model
aii usage --since 7d --by session --limit 10
aii usage --agent codex --by workspace --json
```

Reports the input, output, cache write, and cache read tokens that the index recorded from Claude Code and Codex transcripts. `--by` takes one or more of `day`, `month`, `model`, `agent`, `workspace`, and `session` (default `day`). Days and months use your local time zone. A bare date in `--since` or `--until` is a whole local day, so `--since 2026-01-05 --until 2026-01-05` covers that one day. Output follows the other list commands: a table on a terminal, ndjson when piped, or `--json` for one object with `rows` and `totals`.

aii records usage as it indexes and keeps it after the agent deletes the transcript, so history extends past Claude Code's 30-day transcript retention. To record usage for transcripts indexed before this feature existed, run `aii index --full` once.

- **Claude Code**: each API response counts once, keyed by its message id and request id (the message id alone when the line has no request id). Claude Code writes one transcript line per content block of a response, and a resumed session copies earlier responses into its new transcript; neither is counted twice. Subagent transcripts (`<session>/subagents/`) count toward the session that started them.
- **Codex**: rollouts log a running total for the session (`token_count` events). Each day gets the increase recorded that day. When the running total starts over, for example after the session is resumed, aii counts the new total in full instead of losing it. Codex counts cached input inside its input tokens; aii reports that part as cache read and the rest as input.
- Other agents don't record usage yet. Cursor stores token counts on only a small fraction of its messages, and the remaining agents are not wired up.

### `aii serve` / `aii ui` / `aii tui`

Local web UI (`serve` binds to 127.0.0.1:8723 by default, `ui` also
opens your browser) and a two-pane bubbletea TUI (`tui`). These are
human-facing; agents should prefer MCP or the CLI.

## Query syntax

`aii search` hits two FTS5 indexes and unions the results:

- **`messages_fts`** — `tokenize='porter unicode61 remove_diacritics 2'`.
  Good at natural language. Ranks by bm25.
- **`messages_fts_tri`** — `tokenize='trigram case_sensitive 0'`. Finds
  any 3+ char substring. Essential for code identifiers
  (`SessionUID`, `snake_case`, `normalizeMatch`) that porter splits on
  case/underscore boundaries.

A hit in both tables is deduped to its best score; trigram scores are
scaled by 0.7 so porter wins ties. Queries shorter than 3 chars skip
the trigram branch entirely.

Query-string rules (applied by the normalizer):
- Bare words become prefix terms — `webhook auth` → `webhook* auth*`
  on porter, `"webhook" "auth"` on trigram.
- Double-quoted phrases are preserved verbatim — `"api key rotation"`.
- A word with punctuation inside is matched as written — `store.go` →
  `"store.go"*`, which finds `store` followed by `go` — or without the
  punctuation, so `sub-agent` also finds `subagent`. Punctuation around a
  word is dropped.
- Uppercase `AND`, `OR`, and `NOT` between terms are boolean operators.
  Other FTS5 syntax (`NEAR`, `:`, parens) is treated as plain text.

Examples:

```sh
aii search 'webhook retry'                 # natural language
aii search 'SessionUID'                    # CamelCase identifier (trigram wins)
aii search '"api key rotation"'            # exact phrase
aii search 'webhook' --agent cc --since 7d # filter
aii search 'deploy' --role user            # only what you asked
aii search 'flakey tests' --workspace "$HOME/code/myproject"
```

## Output modes & agent behavior

Every `aii` command that returns data supports the same three output
modes. The right one gets picked automatically most of the time.

| Mode   | How it renders                                            | Default when…        |
|--------|-----------------------------------------------------------|----------------------|
| pretty | Colored terminal output with tree glyphs and badges       | stdout is a TTY      |
| ndjson | One compact JSON object per line (excerpt/message/hit)    | stdout is piped      |
| json   | A single pretty-printed JSON array (whole result)         | `--json` requested   |

Override with `--pretty`, `--ndjson`, `--json`, `--agent-mode`, or the
`AII_AGENT=1` env var.

### Cite tokens

Every excerpt and every message aii emits carries a stable **cite
token** in the format:

```
<agent_code>/<short_uid>:<ordinal>
```

- `agent_code` — `cc` (Claude Code), `cdx` (Codex), `cur` (Cursor), `pi` (pi), `oc` (opencode), `gem` (Gemini CLI), `cop` (Copilot Chat), `aid` (Aider), `cln` (Cline), `roo` (Roo Code).
- `short_uid` — the shortest prefix of the session id, at least 8 chars, that no other indexed session shares. Most are 8 chars; Codex ids started within the same minute get a longer one. A prefix that matches more than one session is an error that lists the matches, never a guess. For opencode, the `ses_` prefix of the session id is dropped first. For pi, whose session ids start with a timestamp, the id starts at its last group, so sessions started in the same minute get different short ids; `aii show` also accepts the full session id pi prints. Aider has no session IDs, so aii derives a hex ID from the history file path and the session's position in it. Cline and Roo Code task IDs also start with a timestamp, so tasks started close together get longer short ids (the full task ID for Cline tasks started within a few milliseconds of each other).
- `ordinal` — 0-indexed position of the message within the session.

Example: `cc/32e869ac:319`. You can hand this token back to `aii show`
or the MCP `get_session` tool as the session ref — the ordinal will be
used as the anchor if you don't pass one explicitly. Regex:

```
^(cc|cdx|cur|pi|oc|gem|cop|aid|cln|roo)/[0-9A-Za-z_-]{8,}:\d+$
```

### Token budgets

`--max-bytes N` caps total output on search, show, and related. For
ndjson, emission stops at the last complete line under the budget and
a marker `{"truncated":true,"skipped_rows":N}` is appended, so the
stream stays parseable. For pretty and markdown, the output is trimmed
at the last newline within the budget and `…[truncated]` is appended.

`aii show --max-msg-chars 4000` bounds each message individually,
useful for sessions with huge tool-result dumps.

## Using from coding agents

### MCP (recommended)

```sh
# Claude Code
claude mcp add aii aii mcp

# Or manually, in ~/.claude.json (or equivalent for your client):
#   "mcpServers": { "aii": { "command": "aii", "args": ["mcp"] } }
```

Five tools. Full grammar is embedded in their descriptions — an agent
can discover the cite-token convention just by listing tools.

- `search(query, agent?, workspace?, role?, since?, limit?, offset?)`
  → hits with cite tokens.
- `list_sessions(agent?, workspace?, since?, until?, limit?, offset?, order?)`
  — browse sessions in a time window without a full-text query. Use
  for "what was I working on last week?" questions.
- `get_session(session, around?, span?, from?, to?, role?, max_msg_chars?)`
  — accepts full uid, short uid, or a full cite token. If the cite
  carries an ordinal and you don't pass `around`/`from`/`to`, the
  ordinal is used as the anchor automatically.
- `related(session, limit?, agent?, since?)` — pivot to similar
  sessions.
- `stats()` — sanity check.

Each tool returns both `structuredContent` (JSON) and a plain-text
fallback so every MCP client flavor works.

### From the CLI

Agents that shell out can just invoke `aii` directly. When stdout is
piped, aii switches to ndjson automatically — no flag needed. Typical
chain: `aii search` → pick a cite from the stream → `aii show --around
<ord>` to expand context.

```sh
aii search 'webhook retry' --limit 5 --max-bytes 8000
aii show cc/32e869ac:319 --span 3 --max-msg-chars 2000 --format ndjson
```

For agents that want the full command surface upfront, dump a schema:

```sh
aii help --json
```

See `AGENTS.md` for a condensed agent-facing manual with call patterns.

### Claude Code skill

This repo ships a Claude Code skill at `skills/aii/SKILL.md` that
teaches the agent when to search, the chain pattern (`search` →
`get_session`), cite-token grammar, and the query idioms that actually
work. Install it once:

```sh
# user-wide (all projects)
mkdir -p ~/.claude/skills
cp -R skills/aii ~/.claude/skills/aii

# or per-project
mkdir -p .claude/skills
cp -R skills/aii .claude/skills/aii
```

Claude Code auto-loads skills on startup and will trigger this one
whenever the user says "remember when…", "last time…", "how did I
fix…", etc. Pairs with either the MCP server or the CLI.

## Sync across machines (end-to-end encrypted)

`aii sync` replicates your indexed sessions between machines through
storage you already have — an S3-compatible bucket (AWS, Cloudflare R2,
Backblaze B2, MinIO) or any synced folder (Dropbox, iCloud Drive,
Syncthing, an NFS mount). There is no aii server and no account:
everything is encrypted and authenticated on your machine before
upload, with a key derived from a passphrase only you know.

```sh
# First machine — creates the encrypted repo
aii sync init --remote s3://my-bucket/aii        # or: --remote ~/Dropbox/aii-sync
aii sync                                          # pull + push

# Every other machine — same command, same passphrase
aii sync init --remote s3://my-bucket/aii
aii sync

# Keep it fresh automatically (runs sync after each background index)
aii cron install --sync
```

S3 credentials come from `AII_SYNC_S3_ACCESS_KEY_ID` /
`AII_SYNC_S3_SECRET_ACCESS_KEY`, the standard `AWS_*` variables, or
flags at init (stored 0600). Non-AWS endpoints work via
`--endpoint https://... --region auto`.

**What the storage provider can see:** object sizes, upload timing, and
pseudonymous object names (HMAC of session ids). **What it cannot see:**
any message content, titles, workspaces, or session identifiers. Every
object is age-encrypted and HMAC-authenticated; a tampered, replayed, or
foreign object is rejected before decryption. Note that anyone with
*read* access to your bucket can try passphrases offline — pick a long
one (a diceware phrase, not a word).

Details worth knowing:

- **Conflict-safe by construction.** Sessions sync as immutable,
  versioned bundles; two machines pushing concurrently can't clobber
  each other. Divergent histories (e.g. a rotated transcript) supersede
  by epoch — they are never interleaved, and cite tokens stay stable
  across machines.
- **Redaction still applies.** Content is scrubbed at index time, and
  re-scrubbed on pull, so a `--no-redact` machine can't seed secrets
  into the others.
- **Deleting something everywhere:** `aii sync purge <session>` removes
  a session from the remote and stops all future pushes; each machine
  additionally runs `purge --local` to drop its own copy. Plain local
  deletion would be re-pulled — purge is the supported path.
- **Recovery:** the passphrase (plus the wrapped key object in your
  bucket) is the only way to join new machines. Lose the passphrase and
  every machine's key file, and the remote data is unrecoverable.
- **First pull is slow on big corpora.** Joining a machine to a large
  repo rebuilds the local FTS index message-by-message, which is
  CPU-bound and takes about as long as the first `aii index` did
  (~50 min for ~300k messages on an M-series Mac; progress is
  reported). Every sync after that is incremental and takes seconds.
  The indexer is never blocked: the index lock is only held in short
  bursts between network fetches.
- **v1 limitations:** no key rotation (re-init under a new prefix to
  rotate), no automatic deletion propagation beyond purge, and
  `--workspace` filters won't match sessions whose workspace path came
  from another machine.

## Configuration

Environment variables:

| Var             | What it does                                             |
|-----------------|----------------------------------------------------------|
| `AII_DB`        | Override DB path. Default: `~/.local/share/aii/aii.db`. |
| `AII_AGENT`     | Force ndjson output regardless of TTY.                   |
| `AII_ASK_CMD`   | Default command for `aii ask` (e.g. `ollama run llama3`).|
| `AII_AIDER_ROOTS` | Extra directories to search for `.aider.chat.history.md`, separated by `:` (`;` on Windows). |
| `NO_COLOR`      | Disable ANSI color in pretty output.                     |
| `FORCE_COLOR`   | Force ANSI color even when piped.                        |
| `AII_SYNC_PASSPHRASE` | Sync passphrase for non-interactive `sync init`.   |
| `AII_SYNC_S3_ACCESS_KEY_ID` / `AII_SYNC_S3_SECRET_ACCESS_KEY` | S3 credentials for `aii sync` (fall back to `AWS_*`, then the sync config file). |

## Architecture

```
cmd/aii/                 # CLI entry, color + tty helpers
internal/source/         # pluggable source.Source interface
internal/source/claudecode   # claude code jsonl parser
internal/source/codex        # codex rollouts + history parser
internal/source/cursor       # cursor sqlite storage parser
internal/source/pi           # pi session jsonl parser
internal/source/opencode     # opencode sqlite parser (read-only)
internal/source/gemini       # gemini cli chat recording parser
internal/source/copilot      # vs code copilot chat session parser
internal/source/aider        # aider .aider.chat.history.md parser
internal/source/cline        # cline + roo code task storage parser
internal/indexer/        # orchestrates sources → single writer goroutine
internal/store/          # sqlite schema, search (hybrid FTS), migrations
internal/web/            # local HTTP UI
internal/tui/            # bubbletea TUI
internal/mcpserver/      # MCP stdio server (tools: search/get_session/related/stats)
```

Data flow: each `source.Source` emits `source.Batch`es. A single writer
goroutine applies them inside per-session transactions. Two FTS5
virtual tables (`messages_fts`, `messages_fts_tri`) are kept in sync
via triggers. `store.Search` UNIONs both, dedupes by message id, ranks
sessions by best bm25, and returns the top-K with up to 3 excerpts.

Schema lives in `internal/store/schema.go`. Opening the database applies
the cheap idempotent migrations: the added columns (`summary`,
`token_usage.seq`, `index_state.needs_reindex`) and the trigram
triggers. The rebuilds that read every message — the trigram shadow
index and the search covering index — run only in `store.OpenForIndex`,
which `aii index` calls while it holds the index lock. A query command
would otherwise hold SQLite's single write lock for minutes and the
index run would lose batches to `SQLITE_BUSY`.

A batch that still cannot be written sets `index_state.needs_reindex`
for its file, and the next run reads that file from the start instead
of skipping it as unchanged.

## Troubleshooting

- **`aii search "SessionUID"` returns nothing.** The trigram index is
  probably empty. Check with `sqlite3 $DB "SELECT COUNT(*) FROM
  messages_fts_tri_docsize;"` — it should equal the `messages` count.
  If not, run `sqlite3 $DB "INSERT INTO messages_fts_tri(messages_fts_tri)
  VALUES('rebuild');"` or `aii index --full`.
- **`aii ask` says "no LLM command available".** Either `claude` / `codex`
  isn't on PATH, or set `AII_ASK_CMD` (e.g. `export AII_ASK_CMD="ollama
  run llama3"`). `--dry-run` always works without an LLM.
- **MCP server seems silent.** Stdio MCP is JSON-RPC, not human-facing.
  Confirm it's running with `echo '{"jsonrpc":"2.0","id":1,"method":"initialize",
  "params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":
  {"name":"smoke","version":"0"}}}' | aii mcp` — you should see a JSON
  response. Real errors go to stderr.
- **The database is much larger than the transcripts it indexes.** The
  full-text indexes are probably holding text that reindexing
  replaced. Run `aii compact`.
- **`aii doctor`** is the canonical "is everything wired up" check.

## Contributing

Issues and pull requests are welcome. The codebase is small and
documented — `AGENTS.md` has a condensed tour aimed at agents working
on this repo, but it's equally useful for humans.

## License

MIT — see [LICENSE](LICENSE).
