---
name: aii
description: Search and recall past AI coding conversations (Claude Code, Codex, Cursor, pi, opencode, Gemini CLI, GitHub Copilot Chat, Aider, Cline, Roo Code) indexed locally by aii. Use when the user says "remember when", "last time", "what did we", "how did I fix", references prior decisions/commands/errors, or asks about past work that predates the current conversation. Also use proactively before making recommendations that build on prior work.
---

# aii — search past AI chats

`aii` is a local SQLite FTS index over the user's Claude Code, Codex,
Cursor, pi, opencode, Gemini CLI, GitHub Copilot Chat, Aider, Cline, and Roo Code transcripts. Query it to recover context the user expects you to
"remember" — prior decisions, commands run, error messages seen,
implementations discussed.

Prefer the MCP tools (`search`, `list_sessions`, `get_session`,
`related`, `stats`) if they're registered. Otherwise shell out to the
`aii` CLI — when stdout is piped, `aii` emits ndjson automatically.

## When to search

Search when any of these is true:
- User uses recall language: "remember", "last time", "what did we",
  "how did I fix", "did I already…".
- A load-bearing fact isn't in the current conversation.
- You're about to recommend something that references prior work.

Don't search when:
- The answer is already in this conversation.
- It's a general programming question unrelated to the user's history.

## The chain pattern (most important)

```
search("webhook retry")          → hit with cite "cc/32e869ac:319"
get_session("cc/32e869ac:319")   → full messages around ordinal 319
```

Search snippets are truncated. When a hit looks promising, pass its
cite token to `get_session` (MCP) or `aii show` (CLI) to read the real
text. If the cite carries an ordinal and you omit `around`/`from`/`to`,
the ordinal is used as the anchor automatically with `span` context.

## Cite tokens

Every excerpt and message carries a stable token:

```
<agent_code>/<short_uid>:<ordinal>     e.g.  cc/32e869ac:319
```

- `agent_code` ∈ {`cc` = Claude Code, `cdx` = Codex, `cur` = Cursor, `pi` = pi, `oc` = opencode, `gem` = Gemini CLI, `cop` = Copilot Chat, `aid` = Aider, `cln` = Cline, `roo` = Roo Code}
- `short_uid` = shortest prefix of the session id, at least 8 chars, that no other session shares; copy it whole
- `ordinal` = 0-indexed position within the session
- Regex: `^(cc|cdx|cur|pi|oc|gem|cop|aid|cln|roo)/[0-9A-Za-z_-]{8,}:\d+$`
- Keep the agent code when you pass a token back: it picks the right session when two agents share an id. Ids match without regard to case.
- If `aii show` says an id is ambiguous, it lists the matching sessions; rerun with one of the listed ids.

**When you cite a claim back to the user, use this token.** It's
copy-pasteable and round-trips to `get_session` / `aii show`.

## MCP tools (preferred)

| Tool             | When to call                                                    |
|------------------|-----------------------------------------------------------------|
| `search`         | Any "what did we…", "have I…", "how did I fix…" question        |
| `list_sessions`  | "What was I working on last week?" — browse a time window with no full-text query |
| `get_session`    | After a search/list, to read exact surrounding messages         |
| `related`        | "Find more threads on this topic" after locating one            |
| `stats`          | Sanity check; only if you suspect the index is empty            |

`search(query, agent?, workspace?, role?, since?, limit?, offset?)`
`list_sessions(agent?, workspace?, since?, until?, limit?, offset?, order?, ended_mid_task?)`
`get_session(session, around?, span?, from?, to?, role?, max_msg_chars?)`
`related(session, limit?, agent?, since?)`

`list_sessions` with `ended_mid_task=true` returns sessions whose
final message was from the user or a tool — i.e. interrupted threads
where the assistant never responded. Useful for "what did I leave
unfinished?" questions.

## CLI fallback

```sh
aii search 'webhook retry' --limit 5 --max-bytes 8000
aii sessions --since 7d --agent cc                    # browse a time window
aii sessions --since 7d --ended-mid-task              # only interrupted threads
aii show cc/32e869ac:319 --span 3 --max-msg-chars 2000 --format ndjson
aii related 32e869ac --limit 5
aii help --json                      # schema of commands + flags
```

Each ndjson line is self-contained — no cross-line state to track.

## Query idioms that work

- **Natural language** — `"webhook retry logic"` (porter tokenizer,
  handles stemming).
- **Code identifiers** — `"SessionUID"`, `"normalize_match"` (trigram
  tokenizer finds these even though porter splits on case/underscore).
- **Names with punctuation** — `store.go`, `my-plugin`, `isn't` — search
  for them as written.
- **Boolean operators** — uppercase `AND`, `OR`, and `NOT` between terms:
  `webhook NOT stripe`.
- **Exact phrases** — `'"api key rotation"'` (inner double quotes).
- **Narrow scope early** — `agent=cc since=30d workspace=/path`, then
  widen only if empty.

## Query idioms that DON'T work

- Regexes — not supported.
- Short tokens (< 3 chars) — the trigram branch is skipped; porter
  still runs as prefix-match.

## Role filter

Claude Code records some mid-turn replies as queued attachments. AII uses the original prompt time when available and indexes the delivery once. An enqueue alone does not prove delivery. When reconstructing an approval, check the raw transcript for queued, cancelled and delivered messages and verify who sent them. Recovered replies can shift older citations.

- `role=user` — **only what the user typed.** High-signal when
  reconstructing "what was I trying to do?" vs. "what did the previous
  agent say?".
- `role=assistant` — proposed solutions and explanations.
- `role=tool` — tool output (command results, file reads).
- `role=system` — text the agent's harness injected, not typed by the
  user (Claude Code skill bodies, command caveats, agent hand-offs).

## Token budgets — be defensive

Sessions can be huge (tool-result dumps often exceed 10k tokens each).

- `max_msg_chars` (MCP) / `--max-msg-chars` (CLI) — truncate each
  message. `4000` is a sane default; `2000` when you want many
  messages in one call.
- `--max-bytes N` (CLI) — cap total output. A truncation marker is
  emitted so the stream stays parseable.
- `span` — stay tight. `span=3` returns 7 messages; `span=10` returns
  21 and often blows the context window.

If you still need more after truncation, make a second call with
`from`/`to` for just the range you need.

## Common patterns

### Reconstruct what the user was trying to do

```sh
aii search 'flakey tests' --workspace "$HOME/code/myproject" --role user --limit 5
```

Then expand the best hit:

```sh
aii show cc/abc12345:42 --span 5 --role user --max-msg-chars 2000
```

### Pick up where the last agent left off

```sh
aii show --last --workspace . --role assistant --max-msg-chars 2000
```

Returns the most recent session in the current directory, defaulting to
skipping any session whose transcript was touched in the last ~30s — so
a fresh agent doesn't pull its own in-flight session. Add
`--include-active` to override.

### Find the fix for a recurring issue

```sh
aii search '"connection refused" redis' --since 30d --limit 10
```

Scan hits for one that looks like the resolution, then pivot:

```sh
aii related <uid> --limit 5
```

### Verify the index is populated

```sh
aii stats
aii doctor       # DB path, source paths, per-agent counts
```

### Token usage

For "how many tokens did I use" questions, read the usage the index recorded from Claude Code and Codex transcripts. It covers days whose transcripts the agent has since deleted.

```sh
aii usage --since 30d --by day             # daily totals (local days)
aii usage --since 2026-01-01 --by month,model
aii usage --since 7d --by session --limit 10 --json   # biggest sessions, with cite tokens
```

`--by` accepts `day`, `month`, `model`, `agent`, `workspace`, and `session`, comma-separated. Report the four counts (input, output, cache write, cache read) as tokens, not money.

## Citing back to the user

Format: `Last time you hit this (cc/32e869ac:319), you …`. The user
can paste that token into `aii show` to jump straight to the moment.
Don't paraphrase the cite — emit it verbatim.
