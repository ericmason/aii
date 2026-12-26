// Package claudecode parses Claude Code JSONL session transcripts from
// ~/.claude/projects/*/*.jsonl and emits per-file Batch deltas.
//
// Each file corresponds to exactly one session (identified by the
// `sessionId` field inside the records, not the filename). The parser
// tracks incremental progress via store.IndexState so repeated scans
// only re-read new bytes appended to the file since the last run.
package claudecode

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericmason/aii/internal/source"
	"github.com/ericmason/aii/internal/store"
)

const (
	agentName = "claude_code"
	// Existing Claude transcripts need one pass to recover mid-turn prompts.
	transcriptVersion = "queued-prompts-v1"

	// Truncation budgets for noisy content.
	maxToolResult = 4 * 1024
	maxToolInput  = 1 * 1024
	maxTitleRunes = 200

	// Scanner buffer sizes. Claude Code lines can be multi-megabyte
	// (large Read/Bash tool results), so we bump way past the 64 KB
	// default.
	scannerInitial = 1 << 20  // 1 MiB
	scannerMax     = 16 << 20 // 16 MiB
)

// Source implements source.Source for Claude Code.
type Source struct {
	// Root overrides the default scan root. Empty means ~/.claude/projects.
	Root string
}

// New returns a default Source rooted at ~/.claude/projects.
func New() *Source { return &Source{} }

// Name returns the agent identifier used for sessions.agent.
func (s *Source) Name() string { return agentName }

// resolveRoot returns the directory containing per-project session folders.
func (s *Source) resolveRoot() (string, error) {
	if s.Root != "" {
		return s.Root, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude", "projects"), nil
}

// Scan walks the Claude Code projects tree and emits one Batch per JSONL
// file that has new content (or all files when full=true).
func (s *Source) Scan(ctx context.Context, db *store.DB, full bool, out chan<- source.Batch) error {
	root, err := s.resolveRoot()
	if err != nil {
		return err
	}
	entries, err := filepath.Glob(filepath.Join(root, "*", "*.jsonl"))
	if err != nil {
		return fmt.Errorf("glob %s: %w", root, err)
	}
	for _, path := range entries {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if err := s.scanFile(ctx, db, path, full, false, out); err != nil {
			log.Printf("claudecode: %s: %v", path, err)
			continue
		}
	}

	// Subagent transcripts live under <project>/<session>/subagents/,
	// sometimes in nested folders. Their messages are not indexed, but
	// their token usage counts toward the parent session: every line
	// carries the parent's sessionId.
	subDirs, err := filepath.Glob(filepath.Join(root, "*", "*", "subagents"))
	if err != nil {
		return fmt.Errorf("glob subagents: %w", err)
	}
	for _, dir := range subDirs {
		werr := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
				return nil
			}
			if err := s.scanFile(ctx, db, path, full, true, out); err != nil {
				log.Printf("claudecode: %s: %v", path, err)
			}
			return nil
		})
		if werr != nil {
			return werr
		}
	}
	return nil
}

// scanFile processes a single JSONL file, emitting at most one Batch.
// With usageOnly, the Batch carries only token usage and index state.
func (s *Source) scanFile(ctx context.Context, db *store.DB, path string, full, usageOnly bool, out chan<- source.Batch) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	info, err := os.Stat(abs)
	if err != nil {
		return fmt.Errorf("stat: %w", err)
	}
	size := info.Size()
	mtimeNs := info.ModTime().UnixNano()

	prev, err := db.GetState(abs)
	if err != nil {
		return fmt.Errorf("get state: %w", err)
	}
	full = source.FullForFile(full, prev)
	upgrade := !full && !usageOnly && prev != nil && prev.Fingerprint != transcriptVersion
	full = full || upgrade

	var startOffset int64
	truncate := false
	switch {
	case prev != nil && prev.Size > size:
		// File shrank: rotation or manual edit. Re-index from scratch.
		truncate = true
		startOffset = 0
	case !full && prev != nil && prev.Size == size && prev.MtimeNs == mtimeNs:
		return nil
	case prev != nil && !truncate:
		startOffset = prev.LastOffset
	}
	if full {
		truncate = true
		startOffset = 0
	}

	f, err := os.Open(abs)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer f.Close()
	if startOffset > 0 {
		if _, err := f.Seek(startOffset, io.SeekStart); err != nil {
			return fmt.Errorf("seek: %w", err)
		}
	}

	dl, err := parse(ctx, f, startOffset, size, abs)
	if err != nil {
		return err
	}
	sess, msgs, newOffset := dl.sess, dl.msgs, dl.offset
	state := store.IndexState{
		SourcePath: abs,
		MtimeNs:    mtimeNs,
		Size:       size,
		LastOffset: newOffset,
	}
	if !usageOnly {
		state.Fingerprint = transcriptVersion
	}
	if upgrade && size >= prev.Size && newOffset < prev.LastOffset {
		return fmt.Errorf("incomplete read during upgrade at %d, expected at least %d bytes", newOffset, prev.LastOffset)
	}
	if upgrade && size == prev.Size && mtimeNs == prev.MtimeNs && newOffset == prev.LastOffset && !dl.needsRewrite {
		// No new turns. Preserve the session and both full-text indexes.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case out <- source.Batch{State: state}:
		}
		return nil
	}
	if usageOnly {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case out <- source.Batch{State: state, Usage: dl.usage, Truncate: truncate}:
		}
		return nil
	}
	// On an incremental run the derived title comes from a later turn.
	// Keep it only if the stored session has no title yet, which happens
	// when earlier runs saw no user message. An ai-title always wins: it
	// is Claude Code's own, newer summary of the session.
	if !truncate && !dl.aiTitle && sess.Title != "" && sess.UID != "" {
		prior, err := db.SessionByUID(agentName, sess.UID)
		if err != nil {
			return fmt.Errorf("lookup session: %w", err)
		}
		// A stored slash command or "!" command was only a stand-in
		// for a session with no typed prompt yet; a typed prompt in
		// this read replaces it.
		replaceCommandTitle := prior != nil && hasAnyPrefix(prior.Title, store.ClaudeCodeCommandPrefixes) &&
			!hasAnyPrefix(sess.Title, store.ClaudeCodeCommandPrefixes)
		if prior != nil && prior.Title != "" && !replaceCommandTitle {
			sess.Title = ""
		}
	}
	if sess.UID == "" && len(msgs) == 0 {
		// Nothing useful — still persist state so we don't re-read next time.
		out <- source.Batch{
			Session:  store.Session{Agent: agentName, SourcePath: abs, SourceMtimeNs: mtimeNs, SourceSize: size},
			Messages: nil,
			State:    state,
			Usage:    dl.usage,
			Truncate: truncate,
		}
		return nil
	}

	// Apply baseOrdinal so these messages continue after whatever the DB
	// already has for this session.
	baseOrdinal := 0
	if !truncate && sess.UID != "" {
		baseOrdinal, err = nextOrdinalForUID(db, sess.UID)
		if err != nil {
			return fmt.Errorf("base ordinal: %w", err)
		}
	}
	for i := range msgs {
		msgs[i].Ordinal += baseOrdinal
	}

	sess.Agent = agentName
	sess.SourcePath = abs
	sess.SourceMtimeNs = mtimeNs
	sess.SourceSize = size

	select {
	case <-ctx.Done():
		return ctx.Err()
	case out <- source.Batch{
		Session:  sess,
		Messages: msgs,
		State:    state,
		Usage:    dl.usage,
		Truncate: truncate,
	}:
	}
	return nil
}

// nextOrdinalForUID returns the next ordinal for an existing claude_code
// session identified by session_uid, or 0 if no prior session exists.
func nextOrdinalForUID(db *store.DB, uid string) (int, error) {
	const q = `SELECT COALESCE(MAX(ordinal), -1) + 1
	           FROM messages
	           WHERE session_id = (SELECT id FROM sessions WHERE agent = ? AND session_uid = ?)`
	var n sql.NullInt64
	if err := db.DB.QueryRow(q, agentName, uid).Scan(&n); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return 0, err
	}
	if !n.Valid {
		return 0, nil
	}
	return int(n.Int64), nil
}

// -------------------------------------------------------------------
// JSONL record parsing
// -------------------------------------------------------------------

// rawLine is the outer envelope common to all Claude Code records.
// We only decode the fields we care about; unknown fields are ignored.
type rawLine struct {
	Type       string          `json:"type"`
	SessionID  string          `json:"sessionId"`
	CWD        string          `json:"cwd"`
	Timestamp  string          `json:"timestamp"`
	Message    json.RawMessage `json:"message"`
	Attachment json.RawMessage `json:"attachment"`
	// IsMeta marks text Claude Code injected on the user's behalf: skill
	// bodies, local-command caveats, messages from other agents.
	IsMeta bool `json:"isMeta"`
	// IsCompactSummary marks the summary Claude Code writes as the first
	// user line after it compacts a conversation.
	IsCompactSummary bool `json:"isCompactSummary"`
	// AITitle is set on "ai-title" records: Claude Code's own short
	// title for the session. Later records supersede earlier ones.
	AITitle string `json:"aiTitle"`
}

// innerMessage is what's inside the "message" field for user/assistant lines.
type innerMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

// contentPart covers all nested content shapes (text, thinking, tool_use,
// tool_result). Not every field is populated for every type.
type contentPart struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	Content   json.RawMessage `json:"content"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
}

// parseDelta reads the file from its current position up to `size` (the
// size stat'd before reading), parsing one JSON record per line. Bytes
// appended after the stat are left for the next run. It returns the
// collected session metadata, message list (ordinals starting at 0), and
// the byte offset immediately after the last newline-terminated line
// consumed. A trailing line with no newline yet is left for the next run.
func parseDelta(ctx context.Context, r io.Reader, startOffset, size int64) (store.Session, []store.Message, int64, error) {
	dl, err := parse(ctx, r, startOffset, size, "")
	return dl.sess, dl.msgs, dl.offset, err
}

// delta is what one read of a transcript yields.
type delta struct {
	needsRewrite bool
	sess         store.Session
	msgs         []store.Message
	usage        []store.Usage
	offset       int64
	// aiTitle is true when sess.Title came from an ai-title record
	// rather than being derived from a user message.
	aiTitle bool
}

// parse is parseDelta plus token usage. path keys usage records that
// carry no message id.
func parse(ctx context.Context, r io.Reader, startOffset, size int64, path string) (delta, error) {
	var sess store.Session
	var msgs []store.Message
	var usage []store.Usage
	needsRewrite := false
	aiTitle := false
	wrap := func(off int64, err error) (delta, error) {
		return delta{needsRewrite: needsRewrite, sess: sess, msgs: msgs, usage: usage, offset: off, aiTitle: aiTitle}, err
	}

	br := bufio.NewReaderSize(io.LimitReader(r, size-startOffset), scannerInitial)

	offset := startOffset        // byte position of the NEXT unread line
	lastCompleteOffset := offset // where to resume on next run

	ordinal := 0
	for {
		select {
		case <-ctx.Done():
			return wrap(lastCompleteOffset, ctx.Err())
		default:
		}
		lineStart := offset
		line, n, terminated, tooLong, err := readLine(br, scannerMax)
		if err != nil {
			return wrap(lastCompleteOffset, fmt.Errorf("read at offset %d: %w", lastCompleteOffset, err))
		}
		if n == 0 {
			break // EOF
		}
		if !terminated {
			// A line still being written: leave the offset at its start
			// so the next run reads it whole once it's complete.
			break
		}
		if tooLong {
			log.Printf("claudecode: skipping %d-byte line over %d-byte limit at offset %d", n, scannerMax, lineStart)
			offset += n
			lastCompleteOffset = offset
			continue
		}
		offset += n
		lastCompleteOffset = offset

		trimmed := trimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		if bytes.Contains(trimmed, []byte(`"usage"`)) {
			usage = append(usage, lineUsage(trimmed, lineStart, path)...)
		}
		m, recovered := handleLine(trimmed, lineStart, &sess)
		needsRewrite = needsRewrite || recovered
		for _, em := range m {
			em.Ordinal = ordinal
			ordinal++
			msgs = append(msgs, em)
		}
	}
	// Only ai-title records set the title while reading lines.
	aiTitle = sess.Title != ""

	// Finalize session bookkeeping.
	if len(msgs) > 0 {
		if sess.StartedAt == 0 {
			sess.StartedAt = msgs[0].TS
		}
		sess.EndedAt = msgs[len(msgs)-1].TS
		// This is the first user message in this read. On an incremental
		// run it may be a later turn; scanFile drops it when the stored
		// session already has a title.
		if sess.Title == "" {
			sess.Title = firstUserText(msgs)
		}
	}
	return wrap(lastCompleteOffset, nil)
}

// usageLine is the part of a transcript record that carries token usage.
type usageLine struct {
	SessionID string `json:"sessionId"`
	RequestID string `json:"requestId"`
	Timestamp string `json:"timestamp"`
	Message   struct {
		ID    string       `json:"id"`
		Model string       `json:"model"`
		Usage *claudeUsage `json:"usage"`
	} `json:"message"`
}

type tokenCounts struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	CacheCreation            *struct {
		Ephemeral5m int64 `json:"ephemeral_5m_input_tokens"`
		Ephemeral1h int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

func (t tokenCounts) cacheCreation() int64 {
	if t.CacheCreationInputTokens == 0 && t.CacheCreation != nil {
		return t.CacheCreation.Ephemeral5m + t.CacheCreation.Ephemeral1h
	}
	return t.CacheCreationInputTokens
}

type claudeUsage struct {
	tokenCounts
	Speed      string `json:"speed"`
	Iterations []struct {
		tokenCounts
		Type  string `json:"type"`
		Model string `json:"model"`
	} `json:"iterations"`
}

// lineUsage returns the token usage a record reports: the response's own
// usage, plus one entry per advisor model call it made.
//
// Claude Code writes one line per content block of a response, each with
// the same message id, request id, and usage, so the key is the message id
// and request id together; the store keeps one row per key. Resumed
// sessions copy earlier lines into a new file under a new session id, so
// with no request id the key is the message id alone. A record with no
// message id has nothing that survives a copy and is keyed by its file
// and byte offset.
func lineUsage(line []byte, lineStart int64, path string) []store.Usage {
	var rec usageLine
	if err := json.Unmarshal(line, &rec); err != nil || rec.Message.Usage == nil {
		return nil
	}
	u := rec.Message.Usage
	var key string
	switch {
	case rec.Message.ID != "" && rec.RequestID != "":
		key = rec.Message.ID + "|" + rec.RequestID
	case rec.Message.ID != "":
		key = rec.Message.ID
	default:
		key = fmt.Sprintf("%s@%d", path, lineStart)
	}
	model := rec.Message.Model
	if model == "<synthetic>" {
		model = ""
	} else if model != "" && u.Speed == "fast" {
		model += "-fast"
	}
	ts := parseTS(rec.Timestamp)
	mk := func(key, model string, t tokenCounts) store.Usage {
		return store.Usage{
			Agent:         agentName,
			SessionUID:    rec.SessionID,
			Key:           key,
			TS:            ts,
			Model:         model,
			Input:         t.InputTokens,
			Output:        t.OutputTokens,
			CacheCreation: t.cacheCreation(),
			CacheRead:     t.CacheReadInputTokens,
		}
	}
	var out []store.Usage
	if main := mk(key, model, u.tokenCounts); main.Total() > 0 && rec.SessionID != "" {
		out = append(out, main)
	}
	n := 0
	for _, it := range u.Iterations {
		if it.Type != "advisor_message" || it.Model == "" {
			continue
		}
		adv := mk(fmt.Sprintf("%s|advisor=%d", key, n), it.Model, it.tokenCounts)
		n++
		if adv.Total() > 0 && rec.SessionID != "" {
			out = append(out, adv)
		}
	}
	return out
}

// readLine reads one '\n'-terminated line from br. It returns the line
// without its trailing newline, the number of bytes consumed (including
// the newline), and whether a newline terminated it. A line longer than
// max is consumed in full but not buffered: tooLong is set and line is
// nil. At EOF with nothing left, n is 0 and err is nil.
func readLine(br *bufio.Reader, max int) (line []byte, n int64, terminated, tooLong bool, err error) {
	var buf []byte
	for {
		chunk, rerr := br.ReadSlice('\n')
		n += int64(len(chunk))
		if !tooLong {
			content := len(buf) + len(chunk)
			if rerr == nil {
				content-- // the newline doesn't count toward max
			}
			if content > max {
				tooLong = true
				buf = nil
			} else {
				buf = append(buf, chunk...)
			}
		}
		switch {
		case rerr == nil:
			terminated = true
		case errors.Is(rerr, bufio.ErrBufferFull):
			continue
		case errors.Is(rerr, io.EOF):
		default:
			return nil, n, false, tooLong, rerr
		}
		break
	}
	if tooLong {
		return nil, n, terminated, true, nil
	}
	if terminated {
		buf = buf[:len(buf)-1]
	}
	return buf, n, terminated, false, nil
}

// handleLine decodes a single JSONL record and returns 0, 1, or 2 messages.
// It also updates per-session metadata on `sess` in place. The bool marks
// turns older indexes skipped or attributed to the user in error.
//
// `lineStart` is the byte offset where this line began in the file, used
// to set Message.SourceOffset.
func handleLine(line []byte, lineStart int64, sess *store.Session) ([]store.Message, bool) {
	var rec rawLine
	if err := json.Unmarshal(line, &rec); err != nil {
		log.Printf("claudecode: bad json at offset %d: %v", lineStart, err)
		return nil, false
	}

	// Set session-level metadata opportunistically.
	if sess.UID == "" && rec.SessionID != "" {
		sess.UID = rec.SessionID
	}
	if sess.Workspace == "" && rec.CWD != "" {
		sess.Workspace = rec.CWD
	}

	switch rec.Type {
	case "attachment":
		m := queuedMessage(rec, lineStart)
		return m, len(m) > 0
	case "user":
		m := userMessage(rec, lineStart)
		return m, len(m) > 0 && m[0].Role == "system" && hasAnyPrefix(m[0].Content, store.ClaudeCodeForwardedPrefixes)
	case "assistant":
		return assistantMessage(rec, lineStart), false
	case "ai-title":
		// A resumed or forked file can hold records from another session;
		// only take this session's own title.
		if rec.SessionID != "" && sess.UID != "" && rec.SessionID != sess.UID {
			return nil, false
		}
		if t := strings.Join(strings.Fields(rec.AITitle), " "); t != "" {
			sess.Title = truncateRunes(t, maxTitleRunes)
		}
		return nil, false
	case "progress", "hook_progress", "file-history-snapshot",
		"queue-operation", "system", "last-prompt":
		return nil, false
	default:
		// Unknown type: ignore silently, forward-compatible.
		return nil, false
	}
}

// Claude delivers a prompt either as a normal user record or, when it
// interrupts a running turn, as a queued_command attachment. Enqueue
// and remove records are bookkeeping, including for cancelled prompts.
// Reading only delivery records works across incremental scan boundaries.
func queuedMessage(rec rawLine, offset int64) []store.Message {
	var a struct {
		Type      string          `json:"type"`
		Mode      string          `json:"commandMode"`
		Prompt    json.RawMessage `json:"prompt"`
		Timestamp string          `json:"timestamp"`
		Human     *bool           `json:"humanTurn"`
		Origin    struct {
			Kind string `json:"kind"`
		} `json:"origin"`
	}
	if json.Unmarshal(rec.Attachment, &a) != nil || a.Type != "queued_command" {
		return nil
	}
	text, _ := extractUserContent(a.Prompt)
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	ts := parseTS(a.Timestamp)
	if ts == 0 {
		ts = parseTS(rec.Timestamp)
	}
	// Codello can deliver timers and other sessions' messages through
	// the same channel that marks an actual reply as human.
	// An unknown sender is searchable, but cannot establish approval.
	human := a.Origin.Kind == "human"
	if a.Human != nil {
		human = *a.Human && (human || a.Origin.Kind == "")
	}
	role := "system"
	if human && (a.Mode == "prompt" || a.Mode == "") && !rec.IsMeta && !hasAnyPrefix(text, store.ClaudeCodeInjectedPrefixes) {
		role = "user"
	}
	return []store.Message{{Role: role, TS: ts, Content: text, SourceOffset: offset}}
}

// userMessage extracts up to two messages from a "type":"user" line: what
// the user typed (role "user") and any tool results riding on the same
// line (role "tool"), so a role=user filter returns only typed text.
// Text Claude Code wrote on the user's behalf is role "system": isMeta
// lines, the summary that continues a compacted conversation, and text
// that starts with one of store.ClaudeCodeInjectedPrefixes.
// Content may be a bare string or an array of content parts.
func userMessage(rec rawLine, lineStart int64) []store.Message {
	var inner innerMessage
	if len(rec.Message) == 0 || json.Unmarshal(rec.Message, &inner) != nil {
		return nil
	}
	text, tool := extractUserContent(inner.Content)
	text = strings.TrimSpace(text)
	ts := parseTS(rec.Timestamp)
	role := "user"
	if rec.IsMeta || rec.IsCompactSummary || hasAnyPrefix(text, store.ClaudeCodeInjectedPrefixes) {
		role = "system"
	}

	var out []store.Message
	if s := strings.TrimSpace(text); s != "" {
		out = append(out, store.Message{
			Role:         role,
			TS:           ts,
			Content:      s,
			SourceOffset: lineStart,
		})
	}
	if s := strings.TrimSpace(tool); s != "" {
		out = append(out, store.Message{
			Role:         "tool",
			TS:           ts,
			Content:      s,
			SourceOffset: lineStart,
		})
	}
	return out
}

// extractUserContent handles the three shapes a user content field can
// take, returning the typed text and the tool results separately.
func extractUserContent(raw json.RawMessage) (text, tool string) {
	if len(raw) == 0 {
		return "", ""
	}
	// Case 1: plain string.
	var asString string
	if err := json.Unmarshal(raw, &asString); err == nil {
		return asString, ""
	}
	// Case 2: array of parts.
	var parts []contentPart
	if err := json.Unmarshal(raw, &parts); err != nil {
		return "", ""
	}
	var b, tb strings.Builder
	for _, p := range parts {
		switch p.Type {
		case "text":
			if s := strings.TrimSpace(p.Text); s != "" {
				if b.Len() > 0 {
					b.WriteString("\n")
				}
				b.WriteString(s)
			}
		case "tool_result":
			body := extractToolResultContent(p.Content)
			body = truncateRunes(body, maxToolResult)
			if tb.Len() > 0 {
				tb.WriteString("\n")
			}
			tag := "[tool_result"
			if p.IsError {
				tag += " error"
			}
			if p.ToolUseID != "" {
				tag += " id=" + shortID(p.ToolUseID)
			}
			tag += "] "
			tb.WriteString(tag)
			tb.WriteString(body)
		}
	}
	return b.String(), tb.String()
}

// extractToolResultContent handles the two shapes a tool_result content
// field can take: a plain string or an array of {type:text,text} parts.
func extractToolResultContent(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var asString string
	if err := json.Unmarshal(raw, &asString); err == nil {
		return asString
	}
	var parts []contentPart
	if err := json.Unmarshal(raw, &parts); err != nil {
		return ""
	}
	var b strings.Builder
	for _, p := range parts {
		if p.Type == "text" && p.Text != "" {
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// assistantMessage extracts up to two messages per assistant line: a main
// assistant message (text + tool_use) and an optional thinking message.
func assistantMessage(rec rawLine, lineStart int64) []store.Message {
	var inner innerMessage
	if len(rec.Message) == 0 || json.Unmarshal(rec.Message, &inner) != nil {
		return nil
	}
	var parts []contentPart
	if err := json.Unmarshal(inner.Content, &parts); err != nil {
		return nil
	}

	ts := parseTS(rec.Timestamp)

	var mainBuf, thinkBuf strings.Builder
	for _, p := range parts {
		switch p.Type {
		case "text":
			if s := strings.TrimSpace(p.Text); s != "" {
				if mainBuf.Len() > 0 {
					mainBuf.WriteString("\n")
				}
				mainBuf.WriteString(s)
			}
		case "thinking":
			if s := strings.TrimSpace(p.Thinking); s != "" {
				if thinkBuf.Len() > 0 {
					thinkBuf.WriteString("\n")
				}
				thinkBuf.WriteString(s)
			}
		case "tool_use":
			compact := compactJSON(p.Input)
			compact = truncateRunes(compact, maxToolInput)
			if mainBuf.Len() > 0 {
				mainBuf.WriteString("\n")
			}
			fmt.Fprintf(&mainBuf, "[tool_use name=%s] %s", p.Name, compact)
		}
	}

	var out []store.Message
	if s := strings.TrimSpace(mainBuf.String()); s != "" {
		out = append(out, store.Message{
			Role:         "assistant",
			TS:           ts,
			Content:      s,
			SourceOffset: lineStart,
		})
	}
	if s := strings.TrimSpace(thinkBuf.String()); s != "" {
		out = append(out, store.Message{
			Role:         "thinking",
			TS:           ts,
			Content:      s,
			SourceOffset: lineStart,
		})
	}
	return out
}

// -------------------------------------------------------------------
// Helpers
// -------------------------------------------------------------------

// parseTS converts an RFC3339(Nano) timestamp to unix seconds; 0 on failure.
func parseTS(s string) int64 {
	if s == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return 0
	}
	return t.UTC().Unix()
}

// compactJSON re-serializes a RawMessage with no superfluous whitespace.
// Falls back to the original bytes if re-encoding fails.
func compactJSON(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "{}"
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return string(raw)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return string(raw)
	}
	return string(b)
}

// truncateRunes shortens s to at most n runes, appending an ellipsis if
// it was trimmed. Safe on invalid UTF-8.
func truncateRunes(s string, n int) string {
	if n <= 0 || s == "" {
		return s
	}
	if len(s) <= n {
		return s
	}
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "…"
}

// firstUserText returns the first user message's content, truncated for
// title use. A typed prompt beats a slash-command invocation, which is
// used only when the read has nothing else.
func firstUserText(msgs []store.Message) string {
	fallback := ""
	for _, m := range msgs {
		if m.Role != "user" {
			continue
		}
		t := strings.TrimSpace(m.Content)
		// Single-line: titles shouldn't contain newlines.
		if i := strings.IndexByte(t, '\n'); i >= 0 {
			t = t[:i]
		}
		t = truncateRunes(t, maxTitleRunes)
		if !hasAnyPrefix(t, store.ClaudeCodeCommandPrefixes) {
			return t
		}
		if fallback == "" {
			fallback = t
		}
	}
	return fallback
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// shortID trims Claude's tool_use_... ids to something more eyeball-friendly.
func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// trimSpace is a byte-slice wrapper around strings.TrimSpace to avoid an
// allocation when the line is already clean. Returns the same slice when
// no trimming is needed.
func trimSpace(b []byte) []byte {
	start, end := 0, len(b)
	for start < end {
		c := b[start]
		if c != ' ' && c != '\t' && c != '\r' && c != '\n' {
			break
		}
		start++
	}
	for end > start {
		c := b[end-1]
		if c != ' ' && c != '\t' && c != '\r' && c != '\n' {
			break
		}
		end--
	}
	return b[start:end]
}
