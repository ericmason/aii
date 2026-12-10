// Command aii indexes and searches local AI coding-agent transcripts
// (Claude Code, Codex, Cursor, pi, opencode, Gemini CLI, GitHub Copilot Chat,
// Aider, Cline, Roo Code) using a SQLite FTS5 database.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"log"
	"os/exec"
	"runtime"

	"github.com/ericmason/aii/internal/cloudsync"
	"github.com/ericmason/aii/internal/indexer"
	"github.com/ericmason/aii/internal/mcpserver"
	"github.com/ericmason/aii/internal/source"
	"github.com/ericmason/aii/internal/source/aider"
	"github.com/ericmason/aii/internal/source/claudecode"
	"github.com/ericmason/aii/internal/source/cline"
	"github.com/ericmason/aii/internal/source/codex"
	"github.com/ericmason/aii/internal/source/cursor"
	"github.com/ericmason/aii/internal/source/copilot"
	"github.com/ericmason/aii/internal/source/gemini"
	"github.com/ericmason/aii/internal/source/opencode"
	"github.com/ericmason/aii/internal/source/pi"
	"github.com/ericmason/aii/internal/store"
	"github.com/ericmason/aii/internal/tui"
	"github.com/ericmason/aii/internal/web"
)

const aiiVersion = "0.6.3"

const usageText = `aii — search every AI chat you've had locally

Usage:
  aii index   [--source all|cc|codex|cursor|pi|opencode|gemini|copilot|aider|cline|roo]
               [--full] [--verbose] [--no-redact] [--redact-sources]
  aii search  <query> [--agent cc|codex|cursor|pi|opencode|gemini|copilot|aider|cline|roo]
                       [--workspace DIR]
                       [--since 7d|2026-01-01] [--limit 20]
                       [--json|--ndjson|--pretty | --format pretty|json|ndjson]
  aii sessions [--agent ..] [--workspace DIR] [--since 7d] [--until ..]
                [--limit 50] [--offset 0] [--order asc|desc]
                [--json|--ndjson|--pretty | --format pretty|json|ndjson]
  aii show    <session-uid> | --last [--workspace DIR]
                [--format md|plain|ndjson | --ndjson | --pretty]
  aii ask     <question> [--k 6] [--context 2] [--agent ..] [--since ..]
                         [--cmd "claude -p"] [--dry-run] [--show-sources]
  aii related <uid> [--limit 10] [--agent ..]  # find similar sessions
  aii mcp                                       # stdio MCP server for agent use
  aii stats
  aii usage   [--since 30d|2026-01-01] [--until 2026-02-01] [--agent ..] [--workspace DIR]
                [--by day|month|model|agent|workspace|session[,..]] [--limit N]
                [--json|--ndjson|--pretty | --format pretty|json|ndjson]
  aii serve   [--addr 127.0.0.1:8723]
  aii ui      [--addr 127.0.0.1:8723]       # serve + open browser (alias: web)
  aii tui
  aii doctor
  aii compact [--no-vacuum] [--quiet]       # merge the full-text indexes and shrink the file
  aii cron    install|uninstall|status|run  # schedule background indexing
  aii sync    [init|status|push|pull|purge] # E2E-encrypted sync via your own
                                            # storage (S3 or a synced folder)
  aii version                                # print version and exit

The database lives at $AII_DB or ~/.local/share/aii/aii.db.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Print(usageText)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]

	// Top-level --version / -v / -V short-circuits before signal setup.
	if cmd == "--version" || cmd == "-version" || cmd == "-v" || cmd == "-V" {
		fmt.Println(aiiVersion)
		return
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	var err error
	switch cmd {
	case "index":
		err = cmdIndex(ctx, args)
	case "search":
		err = cmdSearch(args)
	case "sessions", "list":
		err = cmdSessions(args)
	case "ask":
		err = cmdAsk(ctx, args)
	case "show":
		err = cmdShow(args)
	case "stats":
		err = cmdStats(args)
	case "usage":
		err = cmdUsage(args)
	case "serve":
		err = cmdServe(ctx, args)
	case "ui", "web":
		err = cmdUI(ctx, args)
	case "tui":
		err = cmdTUI(ctx, args)
	case "doctor":
		err = cmdDoctor()
	case "compact":
		err = cmdCompact(ctx, args)
	case "related":
		err = cmdRelated(args)
	case "mcp":
		err = cmdMCP(ctx, args)
	case "cron":
		err = cmdCron(args)
	case "sync":
		err = cmdSync(ctx, args)
	case "version":
		fmt.Println(aiiVersion)
	case "help", "-h", "--help":
		if helpAsJSON(args) {
			err = cmdHelpJSON()
		} else {
			fmt.Print(usageText)
			return
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usageText)
		os.Exit(2)
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			os.Exit(130)
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// --- index -------------------------------------------------------------

func cmdIndex(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("index", flag.ExitOnError)
	which := fs.String("source", "all", "all|cc|codex|cursor|pi|opencode|gemini|copilot|aider|cline|roo")
	full := fs.Bool("full", false, "reindex from scratch")
	verbose := fs.Bool("verbose", false, "log each session indexed")
	quiet := fs.Bool("quiet", false, "suppress the summary line (used by background spawns)")
	noRedact := fs.Bool("no-redact", false, "do not scrub common secret shapes (api keys, tokens, PEM blocks) before indexing")
	redactSources := fs.Bool("redact-sources", false, "also rewrite the original JSONL transcripts with redacted content (destructive; JSONL sources only)")
	fs.Parse(reorderFlags(args))

	// One indexer at a time. Cron + manual + background-spawned runs
	// would otherwise contend on the single SQLite writer.
	release, ok, otherPID, err := acquireIndexLock()
	if err != nil {
		// Not "someone else is indexing" — the lock itself could not be
		// evaluated. Fail loudly, including under --quiet, so a
		// scheduled run that can never index says why.
		return fmt.Errorf("index lock: %w", err)
	}
	if !ok {
		if !*quiet {
			fmt.Printf("another indexer is running (pid %d); skipping\n", otherPID)
		}
		return nil
	}
	defer release()

	// The scheduler appends every run's output to cron.log and never
	// shortens it. Keep it inside its size cap before this run adds to
	// it. Safe under the index lock: no other run is writing.
	trimCronLog()

	// OpenForIndex, not Open: the one-off rebuilds that scan every
	// message belong to the process holding the index lock, where they
	// cannot stall another writer. Query commands skip them.
	db, err := store.OpenForIndex(store.DefaultPath())
	if err != nil {
		return err
	}
	defer db.Close()

	sources, err := selectSources(*which)
	if err != nil {
		return err
	}

	if *redactSources {
		n, err := redactSourceFiles(sources, *verbose)
		if err != nil {
			return fmt.Errorf("redact sources: %w", err)
		}
		if !*quiet {
			fmt.Printf("redacted %d source file%s\n", n, pluralS(n))
		}
	}

	stats, runErr := indexer.Run(ctx, db, sources, indexer.Options{
		Full:    *full,
		Verbose: *verbose,
		Redact:  !*noRedact,
	})
	markIndexed()
	if !*quiet {
		fmt.Printf("indexed %d sessions, %d messages from %d sources in %s (%d errors, %d deferred)\n",
			stats.SessionsTouch, stats.MessagesAdded, stats.Sources, stats.Duration.Truncate(time.Millisecond),
			stats.Errors, stats.Deferred)
	}

	// A full run deletes and reinserts every message, and FTS5 keeps a
	// deleted row's terms until a merge drops them, so without this the
	// indexes would be left holding a second copy of the whole corpus.
	// Merging here is safe: this process holds the index lock. It is
	// also minutes of work on a large database, which is why it does
	// not run on the incremental runs the scheduler makes every five
	// minutes. A merge that fails is reported and does not fail the
	// run, which indexed everything it was asked to.
	if *full {
		took, err := db.OptimizeFTS(ctx)
		if err != nil {
			log.Printf("merge full-text indexes: %v", err)
		} else if !*quiet {
			var total time.Duration
			for _, d := range took {
				total += d
			}
			fmt.Printf("merged the full-text indexes in %s; run `aii compact` to return the freed space to the filesystem\n",
				total.Truncate(time.Millisecond))
		}
	}

	// A reader can keep the log from being emptied. That costs disk
	// space, not data, and the next run empties it, so an index run
	// says so and still reports what it indexed.
	if *verbose {
		t := time.Now()
		if err := db.CheckpointTruncate(ctx); err != nil {
			log.Printf("checkpoint: %v", err)
		} else {
			log.Printf("checkpoint: %s", time.Since(t).Truncate(time.Millisecond))
		}
		t = time.Now()
		if _, err := db.Exec(`ANALYZE`); err != nil {
			log.Printf("analyze: %v", err)
		} else {
			log.Printf("analyze: %s", time.Since(t).Truncate(time.Millisecond))
		}
	} else if err := db.CheckpointTruncate(ctx); err != nil {
		log.Printf("checkpoint: %v", err)
	}
	// Checkpoint first, then report: a run with deferred batches exits
	// non-zero, and leaving the WAL unchecked would compound it.
	return runErr
}

func selectSources(which string) ([]source.Source, error) {
	var out []source.Source
	add := func(s source.Source) { out = append(out, s) }
	switch which {
	case "all":
		add(claudecode.New()); add(codex.New()); add(cursor.New())
		add(pi.New()); add(opencode.New()); add(gemini.New()); add(copilot.New())
		add(aider.New()); add(cline.New()); add(cline.NewRooCode())
	case "cc", "claude_code", "claude":
		add(claudecode.New())
	case "codex":
		add(codex.New())
	case "cursor":
		add(cursor.New())
	case "pi":
		add(pi.New())
	case "opencode", "oc":
		add(opencode.New())
	case "gemini", "gem":
		add(gemini.New())
	case "copilot", "cop":
		add(copilot.New())
	case "aider", "aid":
		add(aider.New())
	case "cline", "cln":
		add(cline.New())
	case "roo", "roo_code":
		add(cline.NewRooCode())
	default:
		return nil, fmt.Errorf("unknown --source %q", which)
	}
	return out, nil
}

// --- search ------------------------------------------------------------

func cmdSearch(args []string) error {
	fs := flag.NewFlagSet("search", flag.ExitOnError)
	agent := fs.String("agent", "", "cc|codex|cursor|pi|opencode|gemini|copilot|aider|cline|roo")
	workspace := fs.String("workspace", "", "exact workspace path")
	role := fs.String("role", "", "user|assistant|tool|thinking|system")
	since := fs.String("since", "", "7d | 2026-01-01")
	limit := fs.Int("limit", 20, "max results")
	offset := fs.Int("offset", 0, "skip this many results before returning (pagination)")
	jsonOut := fs.Bool("json", false, "emit a single JSON array (all results)")
	ndjsonOut := fs.Bool("ndjson", false, "emit one JSON line per excerpt (agent-friendly, streamable)")
	agentFlag := fs.Bool("agent-mode", false, "force agent-oriented output (default when stdout is piped)")
	pretty := fs.Bool("pretty", false, "force human-readable output even when piped")
	format := fs.String("format", "", "pretty|json|ndjson — alternative spelling of --pretty/--json/--ndjson")
	maxBytes := fs.Int("max-bytes", 0, "soft cap on total output bytes (default: unlimited)")
	fs.Parse(reorderFlags(args))
	if fs.NArg() == 0 {
		return errors.New("search requires a query")
	}
	q := strings.Join(fs.Args(), " ")

	warnIfIndexStale()

	sinceUnix, err := parseSince(*since)
	if err != nil {
		return err
	}

	db, err := store.Open(store.DefaultPath())
	if err != nil {
		return err
	}
	defer db.Close()
	citeDB = db

	results, err := db.Search(store.Query{
		Text:      q,
		Agent:     normalizeAgent(*agent),
		Workspace: resolveWorkspaceFlag(*workspace),
		Role:      normalizeRole(*role),
		SinceUnix: sinceUnix,
		Limit:     *limit,
		Offset:    *offset,
	})
	if err != nil {
		return err
	}

	mode, err := resolveListFormat(*format, *jsonOut, *ndjsonOut, *pretty, *agentFlag)
	if err != nil {
		return err
	}
	switch mode {
	case "json":
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(results)
	case "ndjson":
		return writeSearchNDJSON(os.Stdout, results, *offset, *maxBytes)
	default:
		return writeSearchPretty(os.Stdout, results, *offset, *maxBytes)
	}
}

// resolveListFormat folds an explicit --format string and the legacy
// boolean flags into one of "pretty" | "json" | "ndjson". --format wins
// if set; otherwise we defer to the booleans + TTY auto-detection. We
// tolerate the show-side vocabulary (md/plain/human) as aliases for
// pretty so chained `search --format md` doesn't surprise an agent.
func resolveListFormat(format string, jsonOut, ndjsonOut, pretty, agentFlag bool) (string, error) {
	switch strings.TrimSpace(format) {
	case "":
		return pickSearchFormat(jsonOut, ndjsonOut, pretty, agentFlag), nil
	case "pretty", "human", "md", "plain":
		return "pretty", nil
	case "json":
		return "json", nil
	case "ndjson":
		return "ndjson", nil
	default:
		return "", fmt.Errorf("invalid --format %q (want pretty|json|ndjson)", format)
	}
}

// pickSearchFormat resolves the four output-mode flags into one of
// "json" | "ndjson" | "pretty". Explicit flags take precedence over
// TTY detection. When stdout isn't a TTY and nothing else is set, we
// default to ndjson so piped consumers (agents, shell scripts) get
// structured output by default.
func pickSearchFormat(jsonOut, ndjsonOut, pretty, agentFlag bool) string {
	if jsonOut {
		return "json"
	}
	if ndjsonOut {
		return "ndjson"
	}
	if pretty {
		return "pretty"
	}
	if agentFlag || isAgentEnv() || !stdoutIsTTY {
		return "ndjson"
	}
	return "pretty"
}

func isAgentEnv() bool { return os.Getenv("AII_AGENT") != "" }

// writeSearchPretty is the human-readable table we've always had.
func writeSearchPretty(w *os.File, results []store.Result, offset, maxBytes int) error {
	if len(results) == 0 {
		fmt.Fprintln(w, cMuted("no results"))
		return nil
	}
	var b strings.Builder
	fmt.Fprintln(&b, cMuted(fmt.Sprintf("— %d session%s, sorted by relevance —", len(results), pluralS(len(results)))))
	b.WriteString("\n")
	for i, r := range results {
		date := store.FormatTime(r.StartedAt)
		if date == "" {
			date = "—"
		}
		ws := r.Workspace
		if ws == "" {
			ws = "—"
		}
		title := r.Title
		if title == "" {
			title = r.SessionUID
		}
		rank := cMuted(fmt.Sprintf("%2d.", i+1+offset))
		badge := cAgent(r.Agent)
		cite := cMuted(fmt.Sprintf("%s/%s", shortAgent(r.Agent), shortUID(r.SessionUID)))
		dateCol := cMuted(date)
		matches := ""
		if r.MatchCount > len(r.Excerpts) {
			matches = cMuted(fmt.Sprintf(" (+%d more hit%s)", r.MatchCount-len(r.Excerpts), pluralS(r.MatchCount-len(r.Excerpts))))
		}
		fmt.Fprintf(&b, "%s %s  %s  %s  %s %s%s\n",
			rank, badge, dateCol, cite, cMuted("·"), cHead(truncate(title, 80)), matches)
		fmt.Fprintf(&b, "     %s %s\n", cMuted("↳"), cAccent(truncate(ws, 100)))
		if s := strings.TrimSpace(r.Summary); s != "" {
			fmt.Fprintf(&b, "     %s %s\n", cMuted("▌"), cDim(truncate(s, 180)))
		}
		for j, e := range r.Excerpts {
			glyph := "├─"
			if j == len(r.Excerpts)-1 {
				glyph = "└─"
			}
			line := strings.ReplaceAll(strings.ReplaceAll(e.Snippet, "\n", " "), "\r", " ")
			line = highlightHit(line)
			cite := cMuted(fmt.Sprintf("%s:%d", shortUID(r.SessionUID), e.Ordinal))
			fmt.Fprintf(&b, "     %s %s %s  %s\n", cMuted(glyph), cRole(e.Role), cite, line)
		}
		b.WriteString("\n")
	}
	return writeCapped(w, b.String(), maxBytes)
}

// ndjsonHit is the flat, self-contained row we emit per excerpt. Agents
// can parse it as a stream and each line is complete on its own — no
// need to track prior session context across lines.
type ndjsonHit struct {
	Cite         string  `json:"cite"` // cc/abc12345:42 — agent-uid:ordinal
	Agent        string  `json:"agent"`
	UID          string  `json:"uid"`
	Ordinal      int     `json:"ordinal"`
	Role         string  `json:"role"`
	TS           int64   `json:"ts,omitempty"`
	Score        float64 `json:"score"`
	SessionScore float64 `json:"session_score"`
	MatchCount   int     `json:"match_count"`
	Rank         int     `json:"rank"`
	Title        string  `json:"title,omitempty"`
	Workspace    string  `json:"workspace,omitempty"`
	StartedAt    int64   `json:"started_at,omitempty"`
	Snippet      string  `json:"snippet"`
}

// writeSearchNDJSON streams one compact JSON object per excerpt. If a
// byte budget is set, we stop emitting and add a final {"truncated":
// true, ...} marker — never split a JSON line.
func writeSearchNDJSON(w *os.File, results []store.Result, offset, maxBytes int) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	bytesWritten := 0
	skipped := 0
	for i, r := range results {
		rank := i + 1 + offset
		for _, e := range r.Excerpts {
			hit := ndjsonHit{
				Cite:         fmt.Sprintf("%s/%s:%d", shortAgent(r.Agent), shortUID(r.SessionUID), e.Ordinal),
				Agent:        r.Agent,
				UID:          r.SessionUID,
				Ordinal:      e.Ordinal,
				Role:         e.Role,
				TS:           e.TS,
				Score:        e.Score,
				SessionScore: r.BestScore,
				MatchCount:   r.MatchCount,
				Rank:         rank,
				Title:        r.Title,
				Workspace:    r.Workspace,
				StartedAt:    r.StartedAt,
				Snippet:      e.Snippet,
			}
			// Pre-serialize to measure bytes before committing to stdout.
			buf, err := json.Marshal(hit)
			if err != nil {
				return err
			}
			line := append(buf, '\n')
			if maxBytes > 0 && bytesWritten+len(line) > maxBytes {
				skipped++
				continue
			}
			if _, err := w.Write(line); err != nil {
				return err
			}
			bytesWritten += len(line)
		}
	}
	_ = enc // reserved for future streaming extensions
	if skipped > 0 {
		fmt.Fprintf(w, "{\"truncated\":true,\"skipped_hits\":%d}\n", skipped)
	}
	return nil
}

// writeCapped honors --max-bytes for pretty output by slicing on rune
// boundaries and appending an ellipsis marker.
func writeCapped(w *os.File, s string, maxBytes int) error {
	if maxBytes > 0 && len(s) > maxBytes {
		// Back off to the last newline within budget so we don't cut a
		// line in half — much easier on the eyes.
		cut := maxBytes
		if nl := strings.LastIndexByte(s[:cut], '\n'); nl > 0 {
			cut = nl
		}
		s = s[:cut] + "\n…[truncated]\n"
	}
	_, err := io.WriteString(w, s)
	return err
}

func normalizeRole(r string) string {
	switch strings.ToLower(strings.TrimSpace(r)) {
	case "", "all":
		return ""
	case "user", "u", "human":
		return "user"
	case "assistant", "a", "ai", "asst":
		return "assistant"
	case "thinking", "t", "thnk", "think":
		return "thinking"
	case "tool":
		return "tool"
	case "system", "sys":
		return "system"
	}
	return r
}

func pluralS(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// --- sessions ----------------------------------------------------------

// cmdSessions lists sessions by metadata — no full-text query. This is
// the "what was I working on last week?" entry point. Output mirrors
// search: pretty on a TTY, ndjson when piped, with the same flags.
func cmdSessions(args []string) error {
	fs := flag.NewFlagSet("sessions", flag.ExitOnError)
	agent := fs.String("agent", "", "cc|codex|cursor|pi|opencode|gemini|copilot|aider|cline|roo")
	workspace := fs.String("workspace", "", "exact workspace path")
	since := fs.String("since", "", "7d | 2026-01-01")
	until := fs.String("until", "", "7d | 2026-01-01 — upper bound on session time")
	limit := fs.Int("limit", 50, "max sessions to return")
	offset := fs.Int("offset", 0, "skip this many sessions before returning (pagination)")
	order := fs.String("order", "desc", "asc|desc — by session time")
	endedMidTask := fs.Bool("ended-mid-task", false, "only show sessions whose final message was from user or tool (interrupted / unfinished)")
	jsonOut := fs.Bool("json", false, "emit a single JSON array (all results)")
	ndjsonOut := fs.Bool("ndjson", false, "emit one JSON line per session")
	agentFlag := fs.Bool("agent-mode", false, "force agent-oriented output (default when stdout is piped)")
	pretty := fs.Bool("pretty", false, "force human-readable output even when piped")
	format := fs.String("format", "", "pretty|json|ndjson — alternative spelling of --pretty/--json/--ndjson")
	maxBytes := fs.Int("max-bytes", 0, "soft cap on total output bytes (default: unlimited)")
	fs.Parse(reorderFlags(args))

	warnIfIndexStale()

	sinceUnix, err := parseSince(*since)
	if err != nil {
		return err
	}
	untilUnix, err := parseSince(*until)
	if err != nil {
		return fmt.Errorf("--until: %w", err)
	}

	db, err := store.Open(store.DefaultPath())
	if err != nil {
		return err
	}
	defer db.Close()
	citeDB = db

	items, err := db.ListSessions(store.SessionFilter{
		Agent:        normalizeAgent(*agent),
		Workspace:    resolveWorkspaceFlag(*workspace),
		SinceUnix:    sinceUnix,
		UntilUnix:    untilUnix,
		Limit:        *limit,
		Offset:       *offset,
		Order:        *order,
		EndedMidTask: *endedMidTask,
	})
	if err != nil {
		return err
	}

	mode, err := resolveListFormat(*format, *jsonOut, *ndjsonOut, *pretty, *agentFlag)
	if err != nil {
		return err
	}
	switch mode {
	case "json":
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(items)
	case "ndjson":
		return writeSessionsNDJSON(os.Stdout, items, *offset, *maxBytes)
	default:
		return writeSessionsPretty(os.Stdout, items, *offset, *maxBytes)
	}
}

func writeSessionsPretty(w *os.File, items []store.SessionListItem, offset, maxBytes int) error {
	if len(items) == 0 {
		fmt.Fprintln(w, cMuted("no sessions match"))
		return nil
	}
	var b strings.Builder
	fmt.Fprintln(&b, cMuted(fmt.Sprintf("— %d session%s, newest first —", len(items), pluralS(len(items)))))
	b.WriteString("\n")
	for i, s := range items {
		date := store.FormatTime(s.StartedAt)
		if date == "" {
			date = "—"
		}
		ws := s.Workspace
		if ws == "" {
			ws = "—"
		}
		title := s.Title
		if title == "" {
			title = s.UID
		}
		rank := cMuted(fmt.Sprintf("%2d.", i+1+offset))
		badge := cAgent(s.Agent)
		cite := cMuted(fmt.Sprintf("%s/%s", shortAgent(s.Agent), shortUID(s.UID)))
		dateCol := cMuted(date)
		msgs := cMuted(fmt.Sprintf("· %d msg%s", s.MessageCount, pluralS(int(s.MessageCount))))
		fmt.Fprintf(&b, "%s %s  %s  %s  %s %s %s\n",
			rank, badge, dateCol, cite, cMuted("·"), cHead(truncate(title, 80)), msgs)
		fmt.Fprintf(&b, "     %s %s\n", cMuted("↳"), cAccent(truncate(ws, 100)))
		if sm := strings.TrimSpace(s.Summary); sm != "" {
			fmt.Fprintf(&b, "     %s %s\n", cMuted("▌"), cDim(truncate(sm, 180)))
		}
		b.WriteString("\n")
	}
	return writeCapped(w, b.String(), maxBytes)
}

type ndjsonSession struct {
	Cite         string `json:"cite"`
	Agent        string `json:"agent"`
	UID          string `json:"uid"`
	Title        string `json:"title,omitempty"`
	Summary      string `json:"summary,omitempty"`
	Workspace    string `json:"workspace,omitempty"`
	StartedAt    int64  `json:"started_at,omitempty"`
	EndedAt      int64  `json:"ended_at,omitempty"`
	MessageCount int64  `json:"message_count"`
	Rank         int    `json:"rank"`
}

func writeSessionsNDJSON(w *os.File, items []store.SessionListItem, offset, maxBytes int) error {
	bytesWritten := 0
	skipped := 0
	for i, s := range items {
		row := ndjsonSession{
			Cite:         fmt.Sprintf("%s/%s", shortAgent(s.Agent), shortUID(s.UID)),
			Agent:        s.Agent,
			UID:          s.UID,
			Title:        s.Title,
			Summary:      s.Summary,
			Workspace:    s.Workspace,
			StartedAt:    s.StartedAt,
			EndedAt:      s.EndedAt,
			MessageCount: s.MessageCount,
			Rank:         i + 1 + offset,
		}
		buf, err := json.Marshal(row)
		if err != nil {
			return err
		}
		line := append(buf, '\n')
		if maxBytes > 0 && bytesWritten+len(line) > maxBytes {
			skipped++
			continue
		}
		if _, err := w.Write(line); err != nil {
			return err
		}
		bytesWritten += len(line)
	}
	if skipped > 0 {
		fmt.Fprintf(w, "{\"truncated\":true,\"skipped_rows\":%d}\n", skipped)
	}
	return nil
}

// --- ask ---------------------------------------------------------------

// cmdAsk turns the aii corpus into a personal RAG: pulls the top-k
// sessions matching the question, expands each best hit with ±N
// surrounding messages, assembles a prompt, and pipes it to a
// configured LLM CLI. With --dry-run it prints the prompt and exits,
// which is how you compose with any other tool (`aii ask ... --dry-run
// | llama`, etc.).
func cmdAsk(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("ask", flag.ExitOnError)
	k := fs.Int("k", 6, "number of sessions to retrieve")
	contextN := fs.Int("context", 2, "messages of context to include around each hit (±N)")
	agent := fs.String("agent", "", "cc|codex|cursor|pi|opencode|gemini|copilot|aider|cline|roo")
	workspace := fs.String("workspace", "", "exact workspace path")
	since := fs.String("since", "", "7d | 2026-01-01")
	cmdStr := fs.String("cmd", "", "LLM command to pipe the prompt into (default: $AII_ASK_CMD or `claude -p`)")
	dryRun := fs.Bool("dry-run", false, "print the assembled prompt instead of running the LLM")
	showSources := fs.Bool("show-sources", false, "after the answer, print the session UIDs used")
	maxChars := fs.Int("max-msg-chars", 4000, "truncate any single message to this many chars")
	fs.Parse(reorderFlags(args))
	if fs.NArg() == 0 {
		return errors.New("ask requires a question")
	}
	question := strings.Join(fs.Args(), " ")

	warnIfIndexStale()

	sinceUnix, err := parseSince(*since)
	if err != nil {
		return err
	}

	db, err := store.Open(store.DefaultPath())
	if err != nil {
		return err
	}
	defer db.Close()
	citeDB = db

	results, err := db.Search(store.Query{
		Text:      question,
		Agent:     normalizeAgent(*agent),
		Workspace: resolveWorkspaceFlag(*workspace),
		SinceUnix: sinceUnix,
		Limit:     *k,
	})
	if err != nil {
		return err
	}
	if len(results) == 0 {
		return errors.New("no relevant transcripts found")
	}

	prompt, usedUIDs, err := buildAskPrompt(db, question, results, *contextN, *maxChars)
	if err != nil {
		return err
	}

	if *dryRun {
		fmt.Print(prompt)
		if *showSources {
			fmt.Fprintln(os.Stderr)
			fmt.Fprintln(os.Stderr, "sources:")
			for _, u := range usedUIDs {
				fmt.Fprintln(os.Stderr, " ", u)
			}
		}
		return nil
	}

	shellCmd := resolveAskCmd(*cmdStr)
	if shellCmd == "" {
		return errors.New("no LLM command available: install `claude`, set $AII_ASK_CMD, or pass --cmd (or use --dry-run)")
	}

	// Stream the prompt into `sh -c $cmd` and the response back out.
	fmt.Fprintln(os.Stderr, cMuted(fmt.Sprintf("aii ask: %d sources via `%s`", len(usedUIDs), shellCmd)))
	runner := exec.CommandContext(ctx, "sh", "-c", shellCmd)
	runner.Stdin = strings.NewReader(prompt)
	runner.Stdout = os.Stdout
	runner.Stderr = os.Stderr
	if err := runner.Run(); err != nil {
		return fmt.Errorf("ask command failed: %w", err)
	}
	if *showSources {
		fmt.Fprintln(os.Stderr)
		fmt.Fprintln(os.Stderr, "sources:")
		for _, u := range usedUIDs {
			fmt.Fprintln(os.Stderr, " ", u)
		}
	}
	return nil
}

// buildAskPrompt assembles the full prompt sent to the LLM. For each
// result we pull ±contextN messages around the best-scoring excerpt so
// the model sees both question and answer, not just the matching line.
func buildAskPrompt(db *store.DB, question string, results []store.Result, contextN, maxChars int) (string, []string, error) {
	var b strings.Builder
	b.WriteString("You are helping the user recall details from their own past conversations with AI coding agents (Claude Code, Codex, Cursor, pi, opencode, Gemini CLI, GitHub Copilot Chat, Aider, Cline, Roo Code).\n")
	b.WriteString("Answer the user's question using ONLY the transcript excerpts below. If the excerpts don't contain the answer, say so plainly — do not invent.\n")
	b.WriteString("Cite sources inline as [uid:ordinal] (e.g. [7a3f2b1c:42]). Prefer concrete details (commands run, file paths, exact error text) over paraphrase.\n\n")
	b.WriteString("--- transcript excerpts ---\n\n")

	var uids []string
	for i, r := range results {
		uids = append(uids, shortUID(r.SessionUID))

		// Pick the best-scoring excerpt's ordinal as the anchor.
		anchor := 0
		if len(r.Excerpts) > 0 {
			anchor = r.Excerpts[0].Ordinal
			for _, e := range r.Excerpts[1:] {
				if e.Score < r.Excerpts[0].Score {
					anchor = e.Ordinal
				}
			}
		}
		ctxRows, err := db.ContextRows(r.SessionID, anchor, contextN)
		if err != nil {
			return "", nil, err
		}

		fmt.Fprintf(&b, "## [%s] session %s (%s)\n", r.Agent, shortUID(r.SessionUID), store.FormatTime(r.StartedAt))
		if r.Workspace != "" {
			fmt.Fprintf(&b, "_workspace: %s_\n", r.Workspace)
		}
		if r.Title != "" {
			fmt.Fprintf(&b, "_title: %s_\n", r.Title)
		}
		b.WriteString("\n")
		for _, row := range ctxRows {
			content := row.Content
			if len(content) > maxChars {
				content = content[:maxChars] + "…[truncated]"
			}
			fmt.Fprintf(&b, "### %s:%d [%s]\n%s\n\n",
				shortUID(r.SessionUID), row.Ordinal, row.Role, content)
		}
		if i < len(results)-1 {
			b.WriteString("\n")
		}
	}

	b.WriteString("\n--- question ---\n")
	b.WriteString(question)
	b.WriteString("\n")
	return b.String(), uids, nil
}

// resolveAskCmd picks the LLM shell command to pipe the prompt into.
// Priority: explicit flag > $AII_ASK_CMD > `claude -p` if on PATH >
// `codex exec` if on PATH > "" (caller errors).
func resolveAskCmd(flag string) string {
	if strings.TrimSpace(flag) != "" {
		return flag
	}
	if env := strings.TrimSpace(os.Getenv("AII_ASK_CMD")); env != "" {
		return env
	}
	if _, err := exec.LookPath("claude"); err == nil {
		return "claude -p"
	}
	if _, err := exec.LookPath("codex"); err == nil {
		return "codex exec"
	}
	return ""
}

// --- show --------------------------------------------------------------

func cmdShow(args []string) error {
	fs := flag.NewFlagSet("show", flag.ExitOnError)
	last := fs.Bool("last", false, "show most recent session")
	workspace := fs.String("workspace", "", "scope --last to this workspace ('.' = current directory)")
	includeActive := fs.Bool("include-active", false, "with --last --workspace, also consider sessions whose transcript was touched in the last 30s (default: skip them so a fresh agent doesn't see itself)")
	format := fs.String("format", "", "md|plain|ndjson (default md)")
	ndjsonOut := fs.Bool("ndjson", false, "alias for --format ndjson — matches the search/sessions flag")
	jsonOut := fs.Bool("json", false, "alias for --format ndjson (single-session JSON is line-delimited)")
	prettyOut := fs.Bool("pretty", false, "alias for --format md")
	around := fs.Int("around", -1, "anchor on this ordinal (pairs with --span)")
	span := fs.Int("span", 3, "messages of context to show on each side of --around")
	from := fs.Int("from", -1, "first ordinal to include (inclusive)")
	to := fs.Int("to", -1, "last ordinal to include (inclusive)")
	role := fs.String("role", "", "user|assistant|tool|thinking|system — keep only messages with this role")
	maxMsgChars := fs.Int("max-msg-chars", 0, "truncate each message's content to this many chars (0 = no cap)")
	maxBytes := fs.Int("max-bytes", 0, "soft cap on total output bytes (0 = no cap)")
	fs.Parse(reorderFlags(args))

	resolvedFormat, err := resolveShowFormat(*format, *ndjsonOut, *jsonOut, *prettyOut)
	if err != nil {
		return err
	}

	warnIfIndexStale()

	db, err := store.Open(store.DefaultPath())
	if err != nil {
		return err
	}
	defer db.Close()
	citeDB = db

	ws := resolveWorkspaceFlag(*workspace)
	if ws != "" && !*last {
		return errors.New("--workspace only applies with --last (give a UID for a specific session)")
	}

	var session *store.Session
	if *last {
		if ws != "" {
			session, err = pickLatestInWorkspace(db, ws, *includeActive)
			if err == nil && session == nil {
				hint := ""
				if !*includeActive {
					hint = " (the most recent transcript may still be active — pass --include-active to include it)"
				}
				return fmt.Errorf("no prior indexed sessions found in workspace %s%s", ws, hint)
			}
		} else {
			session, err = db.LatestSession()
		}
	} else {
		if fs.NArg() == 0 {
			return errors.New("show requires a session UID or --last")
		}
		uid, ordFromCite := parseSessionRef(fs.Arg(0))
		// Honor the documented round-trip: a cite token's trailing
		// :<ordinal> becomes the implicit anchor when no slice flag was
		// given explicitly.
		if ordFromCite >= 0 && *around < 0 && *from < 0 && *to < 0 {
			*around = ordFromCite
		}
		session, err = pi.LookupSessionForAgent(db, mcpserver.RefAgent(fs.Arg(0)), uid)
	}
	if err != nil {
		return err
	}
	if session == nil {
		return errors.New("session not found")
	}

	rows, err := fetchSlice(db, session.ID, *around, *span, *from, *to)
	if err != nil {
		return err
	}
	rows = filterRows(rows, normalizeRole(*role), *maxMsgChars)

	return renderSession(os.Stdout, *session, rows, resolvedFormat, *maxBytes)
}

// activeTranscriptWindow is how recently the live JSONL file must have
// been touched for a session to look "still active". Tuned to outlast
// the gap between an agent appending a message and aii running its
// next pick — but short enough that a session that ended a minute ago
// is still findable.
const activeTranscriptWindow = 30 * time.Second

// pickLatestInWorkspace returns the most recent session in ws, optionally
// skipping ones whose source transcript was modified within the last
// activeTranscriptWindow. Skipping is the default because the typical
// caller is a fresh agent asking "what was happening here before me?"
// and doesn't want to see its own in-flight session.
//
// We stat the file at call time rather than trusting the indexed
// source_mtime_ns — that column is only refreshed when the indexer
// runs (potentially minutes ago), so it under-reports activity.
func pickLatestInWorkspace(db *store.DB, ws string, includeActive bool) (*store.Session, error) {
	limit := 1
	if !includeActive {
		// One safety candidate beyond the active one is plenty —
		// two truly-active sessions in the same workspace at once
		// would be unusual, and even then the second-newest is what
		// the caller wants.
		limit = 5
	}
	cands, err := db.LatestSessionsByWorkspace(ws, limit)
	if err != nil {
		return nil, err
	}
	if includeActive {
		if len(cands) == 0 {
			return nil, nil
		}
		return cands[0], nil
	}
	cutoff := time.Now().Add(-activeTranscriptWindow)
	for _, s := range cands {
		if fi, err := os.Stat(s.SourcePath); err == nil && fi.ModTime().After(cutoff) {
			continue
		}
		return s, nil
	}
	return nil, nil
}

// resolveShowFormat folds --format and the boolean aliases (--ndjson,
// --json, --pretty) into one of "md" | "plain" | "ndjson". --format
// wins when set; otherwise the booleans take effect, with the default
// staying "md". We tolerate the search-side vocabulary
// (pretty/json/ndjson) in --format so chained `search → show` works
// regardless of which flag style the agent reaches for.
func resolveShowFormat(format string, ndjsonOut, jsonOut, prettyOut bool) (string, error) {
	switch strings.TrimSpace(format) {
	case "":
		// fall through to boolean resolution below
	case "md", "plain", "ndjson":
		return format, nil
	case "pretty", "human":
		return "md", nil
	case "json":
		return "ndjson", nil
	default:
		return "", fmt.Errorf("invalid --format %q (want md|plain|ndjson)", format)
	}
	switch {
	case ndjsonOut, jsonOut:
		return "ndjson", nil
	case prettyOut:
		return "md", nil
	}
	return "md", nil
}

// fetchSlice returns the subset of a session's messages selected by
// --around/--span or --from/--to. When neither is set it returns the
// whole session, preserving the legacy `aii show <uid>` behavior.
func fetchSlice(db *store.DB, sessionID int64, around, span, from, to int) ([]store.Row, error) {
	switch {
	case around >= 0:
		return db.ContextRows(sessionID, around, span)
	case from >= 0 || to >= 0:
		if from < 0 {
			from = 0
		}
		if to < 0 {
			to = 1 << 30
		}
		// ContextRows takes (anchor, span); we abuse it by centering on
		// (from+to)/2 with half-width span. Simpler: use a direct query.
		return db.RangeRows(sessionID, from, to)
	default:
		return db.SessionMessages(sessionID)
	}
}

// filterRows drops rows whose role doesn't match (if a role filter is
// set) and truncates overly long content when maxMsgChars > 0.
func filterRows(rows []store.Row, role string, maxMsgChars int) []store.Row {
	out := rows[:0]
	for _, r := range rows {
		if role != "" && r.Role != role {
			continue
		}
		if maxMsgChars > 0 && len(r.Content) > maxMsgChars {
			r.Content = r.Content[:maxMsgChars] + "…[truncated]"
		}
		out = append(out, r)
	}
	return out
}

// renderSession emits the session in the requested format, honoring the
// --max-bytes cap. md/plain render everything into a buffer so we can
// cap precisely; ndjson streams, re-checking the budget between rows.
func renderSession(w *os.File, s store.Session, rows []store.Row, format string, maxBytes int) error {
	switch format {
	case "ndjson":
		return writeSessionNDJSON(w, s, rows, maxBytes)
	case "plain":
		var b strings.Builder
		fmt.Fprintf(&b, "%s  %s  %s  %s\n\n", s.Agent, s.UID, store.FormatTime(s.StartedAt), s.Workspace)
		for _, r := range rows {
			fmt.Fprintf(&b, "[%s] %s  %s\n%s\n\n",
				r.Role, store.FormatTime(r.TS),
				fmt.Sprintf("%s/%s:%d", shortAgent(s.Agent), shortUID(s.UID), r.Ordinal),
				r.Content)
		}
		return writeCapped(w, b.String(), maxBytes)
	default: // md
		var b strings.Builder
		fmt.Fprintf(&b, "# %s  %s\n\n", s.Agent, s.UID)
		if s.Workspace != "" {
			fmt.Fprintf(&b, "_%s_\n\n", s.Workspace)
		}
		if s.Title != "" {
			fmt.Fprintf(&b, "> %s\n\n", s.Title)
		}
		for _, r := range rows {
			cite := fmt.Sprintf("%s/%s:%d", shortAgent(s.Agent), shortUID(s.UID), r.Ordinal)
			fmt.Fprintf(&b, "## %s  `%s`  _%s_\n\n%s\n\n", r.Role, cite, store.FormatTime(r.TS), r.Content)
		}
		return writeCapped(w, b.String(), maxBytes)
	}
}

type ndjsonRow struct {
	Cite    string `json:"cite"`
	Agent   string `json:"agent"`
	UID     string `json:"uid"`
	Ordinal int    `json:"ordinal"`
	Role    string `json:"role"`
	TS      int64  `json:"ts,omitempty"`
	Content string `json:"content"`
}

func writeSessionNDJSON(w *os.File, s store.Session, rows []store.Row, maxBytes int) error {
	bytesWritten := 0
	skipped := 0
	for _, r := range rows {
		line, err := json.Marshal(ndjsonRow{
			Cite:    fmt.Sprintf("%s/%s:%d", shortAgent(s.Agent), shortUID(s.UID), r.Ordinal),
			Agent:   s.Agent,
			UID:     s.UID,
			Ordinal: r.Ordinal,
			Role:    r.Role,
			TS:      r.TS,
			Content: r.Content,
		})
		if err != nil {
			return err
		}
		line = append(line, '\n')
		if maxBytes > 0 && bytesWritten+len(line) > maxBytes {
			skipped++
			continue
		}
		if _, err := w.Write(line); err != nil {
			return err
		}
		bytesWritten += len(line)
	}
	if skipped > 0 {
		fmt.Fprintf(w, "{\"truncated\":true,\"skipped_rows\":%d}\n", skipped)
	}
	return nil
}

// --- stats -------------------------------------------------------------

func cmdStats(_ []string) error {
	db, err := store.Open(store.DefaultPath())
	if err != nil {
		return err
	}
	defer db.Close()

	ss, err := db.Stats()
	if err != nil {
		return err
	}
	if len(ss) == 0 {
		fmt.Println(cMuted("no data yet — run `aii index`"))
		return nil
	}
	fmt.Println(cHead("sessions indexed"))
	fmt.Println(cMuted(strings.Repeat("─", 54)))
	fmt.Printf("%s  %s  %s  %s\n",
		cMuted(padRight("agent", 12)),
		cMuted(padLeft("sessions", 10)),
		cMuted(padLeft("messages", 10)),
		cMuted("latest"))
	var totalS, totalM int64
	for _, s := range ss {
		fmt.Printf("%s  %s  %s  %s\n",
			cAgent(s.Agent)+strings.Repeat(" ", max(0, 12-5)),
			padLeft(fmt.Sprintf("%d", s.Sessions), 10),
			padLeft(fmt.Sprintf("%d", s.Messages), 10),
			cMuted(store.FormatTime(s.Latest)))
		totalS += s.Sessions
		totalM += s.Messages
	}
	fmt.Println(cMuted(strings.Repeat("─", 54)))
	fmt.Printf("%s  %s  %s\n",
		cMuted(padRight("total", 12)),
		cBold(padLeft(fmt.Sprintf("%d", totalS), 10)),
		cBold(padLeft(fmt.Sprintf("%d", totalM), 10)))
	return nil
}

func padRight(s string, w int) string {
	if len(s) >= w {
		return s
	}
	return s + strings.Repeat(" ", w-len(s))
}

func padLeft(s string, w int) string {
	if len(s) >= w {
		return s
	}
	return strings.Repeat(" ", w-len(s)) + s
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// --- related -----------------------------------------------------------

// cmdRelated pivots from one session to others covering similar ground.
// We derive a query seed from the session's own metadata — title, then
// summary, then the first substantive user message — and run normal
// hybrid search with the source session filtered out.
func cmdRelated(args []string) error {
	fs := flag.NewFlagSet("related", flag.ExitOnError)
	agent := fs.String("agent", "", "cc|codex|cursor|pi|opencode|gemini|copilot|aider|cline|roo")
	since := fs.String("since", "", "7d | 2026-01-01")
	limit := fs.Int("limit", 10, "max results")
	jsonOut := fs.Bool("json", false, "emit a single JSON array")
	ndjsonOut := fs.Bool("ndjson", false, "emit one JSON line per excerpt")
	agentFlag := fs.Bool("agent-mode", false, "force agent-oriented output")
	pretty := fs.Bool("pretty", false, "force human-readable output")
	format := fs.String("format", "", "pretty|json|ndjson — alternative spelling of --pretty/--json/--ndjson")
	maxBytes := fs.Int("max-bytes", 0, "soft cap on output bytes")
	fs.Parse(reorderFlags(args))
	if fs.NArg() == 0 {
		return errors.New("related requires a session UID")
	}

	warnIfIndexStale()

	db, err := store.Open(store.DefaultPath())
	if err != nil {
		return err
	}
	defer db.Close()
	citeDB = db

	uid, _ := parseSessionRef(fs.Arg(0))
	src, err := pi.LookupSessionForAgent(db, mcpserver.RefAgent(fs.Arg(0)), uid)
	if err != nil {
		return err
	}
	if src == nil {
		return errors.New("session not found")
	}

	seed, err := buildRelatedSeed(db, src)
	if err != nil {
		return err
	}
	if strings.TrimSpace(seed) == "" {
		return errors.New("no title, summary, or user message to pivot on")
	}

	sinceUnix, err := parseSince(*since)
	if err != nil {
		return err
	}

	// Pull extra so we can drop the source session and still hit --limit.
	results, err := db.Search(store.Query{
		Text:      seed,
		Agent:     normalizeAgent(*agent),
		SinceUnix: sinceUnix,
		Limit:     *limit + 1,
	})
	if err != nil {
		return err
	}
	results = excludeSession(results, src.UID)
	if len(results) > *limit {
		results = results[:*limit]
	}

	mode, err := resolveListFormat(*format, *jsonOut, *ndjsonOut, *pretty, *agentFlag)
	if err != nil {
		return err
	}
	switch mode {
	case "json":
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(results)
	case "ndjson":
		return writeSearchNDJSON(os.Stdout, results, 0, *maxBytes)
	default:
		fmt.Fprintln(os.Stderr, cMuted(fmt.Sprintf(
			"pivoting from %s/%s via seed: %s",
			shortAgent(src.Agent), shortUID(src.UID), truncate(seed, 70))))
		return writeSearchPretty(os.Stdout, results, 0, *maxBytes)
	}
}

// buildRelatedSeed picks the best available handle for "what is this
// session about?" — title beats summary beats first user message. We
// strip to alphanumerics so the seed survives the FTS5 normalizer.
func buildRelatedSeed(db *store.DB, s *store.Session) (string, error) {
	candidates := []string{s.Title, s.Summary}
	for _, c := range candidates {
		if c = strings.TrimSpace(c); c != "" {
			return c, nil
		}
	}
	// Fall back to the first non-trivial user message.
	rows, err := db.SessionMessages(s.ID)
	if err != nil {
		return "", err
	}
	for _, r := range rows {
		if r.Role != "user" {
			continue
		}
		c := strings.TrimSpace(r.Content)
		if len(c) < 20 {
			continue
		}
		if len(c) > 300 {
			c = c[:300]
		}
		return c, nil
	}
	return "", nil
}

func excludeSession(rs []store.Result, uid string) []store.Result {
	out := rs[:0]
	for _, r := range rs {
		if r.SessionUID == uid {
			continue
		}
		out = append(out, r)
	}
	return out
}

// --- help --json -------------------------------------------------------

// helpAsJSON returns true if `--json` appears in the help args — kept
// separate so `aii help` still prints prose by default.
func helpAsJSON(args []string) bool {
	for _, a := range args {
		if a == "--json" || a == "-json" {
			return true
		}
	}
	return false
}

// cmdHelpJSON emits a machine-readable schema of aii's surface area so
// an agent (or MCP tool-description generator) can discover commands,
// flags, and the grammar of cite tokens without parsing the prose help.
func cmdHelpJSON() error {
	type flagInfo struct {
		Name    string `json:"name"`
		Default string `json:"default,omitempty"`
		Desc    string `json:"desc"`
	}
	type cmdInfo struct {
		Name    string     `json:"name"`
		Summary string     `json:"summary"`
		Usage   string     `json:"usage"`
		Flags   []flagInfo `json:"flags,omitempty"`
	}
	schema := struct {
		Binary          string    `json:"binary"`
		DBPath          string    `json:"db_path"`
		CiteTokenFormat string    `json:"cite_token_format"`
		CiteTokenExpr   string    `json:"cite_token_regex"`
		AgentCodes      []string  `json:"agent_codes"`
		Roles           []string  `json:"roles"`
		SinceFormats    []string  `json:"since_formats"`
		OutputModes     []string  `json:"output_modes"`
		Env             []string  `json:"environment_vars"`
		Commands        []cmdInfo `json:"commands"`
	}{
		Binary:          "aii",
		DBPath:          store.DefaultPath(),
		CiteTokenFormat: "<agent_code>/<short_uid>:<ordinal>",
		CiteTokenExpr:   `^(cc|cdx|cur|pi|oc|gem|cop|aid|cln|roo)/[0-9A-Za-z_-]{8,}:\d+$`,
		AgentCodes:      []string{"cc", "cdx", "cur", "pi", "oc", "gem", "cop", "aid", "cln", "roo"},
		Roles:           []string{"user", "assistant", "thinking", "tool", "system"},
		SinceFormats:    []string{"7d", "24h", "30m", "1w", "2026-01-01", "RFC3339"},
		OutputModes:     []string{"pretty", "json", "ndjson"},
		Env: []string{"AII_DB", "AII_AGENT", "AII_ASK_CMD", "AII_AIDER_ROOTS", "NO_COLOR", "FORCE_COLOR",
			"AII_SYNC_PASSPHRASE", "AII_SYNC_S3_ACCESS_KEY_ID", "AII_SYNC_S3_SECRET_ACCESS_KEY"},
		Commands: []cmdInfo{
			{"index", "Scan agent directories and update the FTS index", "aii index [--source all|cc|codex|cursor|pi|opencode|gemini|copilot|aider|cline|roo] [--full] [--verbose] [--no-redact] [--redact-sources]", []flagInfo{
				{"--full", "", "wipe index state and reindex every transcript, then merge the full-text indexes so they do not keep the text the reindex replaced; run `aii compact` afterwards to return that space to the filesystem"},
				{"--no-redact", "", "disable the default pass that scrubs API keys, tokens, and PEM blocks from indexed content"},
				{"--redact-sources", "", "also rewrite the original JSONL transcripts in place with redacted content (destructive; JSONL sources only)"},
			}},
			{"search", "Hybrid (porter + trigram) full-text search over all transcripts", "aii search <query> [--agent ..] [--workspace ..] [--role ..] [--since ..] [--limit 20] [--offset 0] [--json|--ndjson|--pretty | --format pretty|json|ndjson] [--max-bytes N]", []flagInfo{
				{"--role", "", "filter messages by speaker role (user|assistant|tool|thinking|system)"},
				{"--offset", "0", "skip N results — use with --limit for pagination"},
				{"--ndjson", "", "stream one JSON object per excerpt — default when stdout is piped"},
				{"--format", "", "pretty|json|ndjson — alternative spelling of --pretty/--json/--ndjson"},
				{"--max-bytes", "0", "stop emitting after this many bytes and add a truncation marker"},
			}},
			{"sessions", "Browse sessions by metadata — no full-text query (use --since/--agent to scope a window)", "aii sessions [--agent ..] [--workspace ..] [--since 7d] [--until ..] [--limit 50] [--offset 0] [--order asc|desc] [--ended-mid-task] [--json|--ndjson|--pretty | --format pretty|json|ndjson] [--max-bytes N]", []flagInfo{
				{"--since", "", "lower bound on session time (7d, 24h, 2026-01-01)"},
				{"--until", "", "upper bound on session time (same formats as --since)"},
				{"--order", "desc", "asc (oldest first) or desc (newest first)"},
				{"--ended-mid-task", "", "only sessions whose final message was from user or tool — interrupted / unfinished"},
				{"--format", "", "pretty|json|ndjson — alternative spelling of --pretty/--json/--ndjson"},
			}},
			{"show", "Print a single session — full, sliced, or as ndjson", "aii show <uid>|--last [--workspace DIR] [--around N --span M] [--from N --to M] [--role ..] [--format md|plain|ndjson | --ndjson | --pretty] [--max-msg-chars N] [--max-bytes N]", []flagInfo{
				{"--last", "", "pick the most recent session (scope to a directory with --workspace)"},
				{"--workspace", "", "with --last, only consider sessions whose workspace matches (use '.' for the current directory)"},
				{"--include-active", "", "with --last --workspace, don't skip sessions whose transcript was touched in the last 30s — by default they're skipped so a fresh agent picking up doesn't see its own in-flight session"},
				{"--around", "", "anchor on an ordinal and include ±span around it"},
				{"--from/--to", "", "inclusive ordinal range"},
				{"--role", "", "keep only messages with this speaker role (user|assistant|tool|thinking|system)"},
				{"--format", "md", "md for humans, ndjson for agents (one message per line)"},
				{"--ndjson", "", "alias for --format ndjson — matches the search/sessions flag"},
				{"--pretty", "", "alias for --format md"},
			}},
			{"ask", "Retrieve top-k transcripts and pipe a grounded prompt into an LLM CLI", "aii ask <question> [--k 6] [--context 2] [--cmd \"claude -p\"] [--dry-run] [--show-sources]", nil},
			{"related", "Find sessions covering similar ground to the given uid", "aii related <uid> [--limit 10] [--agent ..] [--since ..]", nil},
			{"stats", "Row counts by agent + latest session timestamp", "aii stats", nil},
			{"usage", "Token usage (input, output, cache write, cache read) recorded at index time, grouped by day, month, model, agent, workspace, or session. Usage stays in the index after the agent deletes its transcript.", "aii usage [--since ..] [--until ..] [--agent ..] [--workspace ..] [--by day|month|model|agent|workspace|session[,..]] [--limit N] [--json|--ndjson|--pretty | --format pretty|json|ndjson]", []flagInfo{
				{"--since", "", "first day or time to include (30d, 2026-01-01); a bare date is local midnight"},
				{"--until", "", "last day to include (a bare date includes that whole local day) or an exclusive time"},
				{"--by", "day", "comma-separated grouping keys: day, month, model, agent, workspace, session (days and months are local time)"},
				{"--limit", "0", "max rows (0 = all); with a non-time grouping, rows are sorted by total tokens, largest first"},
				{"--format", "", "pretty|json|ndjson — alternative spelling of --pretty/--json/--ndjson"},
			}},
			{"doctor", "Print DB path, source paths, and per-agent counts", "aii doctor", nil},
			{"compact", "Merge the full-text indexes and rewrite the database without the pages that merge frees. Takes the index lock and can run for minutes on a large database; VACUUM can also need up to twice the size of the database in free disk space, part of it in the temporary directory, which may be on another volume.", "aii compact [--no-vacuum] [--quiet]", []flagInfo{
				{"--no-vacuum", "", "merge the full-text indexes but skip the rewrite, leaving the freed pages inside the file for later writes to reuse"},
				{"--quiet", "", "suppress the per-step lines"},
			}},
			{"serve", "HTTP UI bound to localhost", "aii serve [--addr 127.0.0.1:8723]", nil},
			{"ui", "Serve + open browser (alias: web)", "aii ui [--addr 127.0.0.1:8723]", nil},
			{"tui", "Two-pane bubbletea search UI", "aii tui", nil},
			{"mcp", "Run as an MCP server over stdio — callable as a tool from coding agents", "aii mcp", nil},
			{"sync", "End-to-end encrypted sync of indexed sessions across machines, via S3-compatible storage or a synced folder you control", "aii sync [init --remote <s3://bucket[/prefix]|/abs/dir> | status [--json] | push | pull | purge <ref>]", []flagInfo{
				{"--remote", "", "init: s3://bucket[/prefix] or an absolute directory path (Dropbox/Syncthing/NFS)"},
				{"--endpoint", "", "init: S3 endpoint override for R2/B2/MinIO"},
				{"--region", "us-east-1", "init: S3 region ('auto' for R2)"},
				{"--path-style", "", "init: force path-style S3 addressing (default when --endpoint is set)"},
				{"--rebind", "", "init: re-pin the repo id / key fingerprint after an intentional repo change"},
				{"--dry-run", "", "push/pull: show what would transfer without changing anything"},
				{"--recheck", "", "push: recompute every session's chain instead of trusting cached state"},
				{"--local", "", "purge: also delete the session from this machine's index"},
				{"--yes", "", "purge: skip the confirmation prompt"},
			}},
			{"version", "Print the aii version and exit", "aii version", nil},
		},
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(schema)
}

// --- serve -------------------------------------------------------------

func cmdServe(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:8723", "listen address")
	fs.Parse(reorderFlags(args))

	warnIfIndexStale()

	db, err := store.Open(store.DefaultPath())
	if err != nil {
		return err
	}
	defer db.Close()

	return web.Serve(ctx, db, *addr)
}

// --- mcp ---------------------------------------------------------------

// cmdMCP starts a stdio MCP server that exposes aii's search surface as
// tools for coding agents. It never writes to stdout — stdout is the
// MCP transport — so log output goes to stderr.
func cmdMCP(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	fs.Parse(reorderFlags(args))

	warnIfIndexStale()

	db, err := store.Open(store.DefaultPath())
	if err != nil {
		return err
	}
	defer db.Close()

	log.SetOutput(os.Stderr)
	log.Printf("aii mcp: stdio server up, db=%s", store.DefaultPath())
	return mcpserver.Serve(ctx, db, aiiVersion)
}

// --- ui ----------------------------------------------------------------

func cmdUI(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("ui", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:8723", "listen address")
	fs.Parse(reorderFlags(args))

	warnIfIndexStale()

	db, err := store.Open(store.DefaultPath())
	if err != nil {
		return err
	}
	defer db.Close()

	// Open the browser a beat after the server comes up — the handler
	// fires first so we hit a responding page on the first request.
	url := "http://" + *addr
	go func() {
		time.Sleep(250 * time.Millisecond)
		if err := openBrowser(url); err != nil {
			log.Printf("open browser: %v (navigate to %s manually)", err, url)
		}
	}()

	fmt.Printf("aii: serving %s — press ctrl-c to stop\n", url)
	return web.Serve(ctx, db, *addr)
}

// openBrowser dispatches to the platform's "open a URL" command.
func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "linux":
		cmd = exec.Command("xdg-open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		return fmt.Errorf("no browser opener for %s", runtime.GOOS)
	}
	return cmd.Start()
}

// --- tui ---------------------------------------------------------------

func cmdTUI(_ context.Context, _ []string) error {
	warnIfIndexStale()

	db, err := store.Open(store.DefaultPath())
	if err != nil {
		return err
	}
	defer db.Close()
	return tui.Run(db)
}

// --- doctor ------------------------------------------------------------

func cmdDoctor() error {
	home, _ := os.UserHomeDir()
	dbPath := store.DefaultPath()
	fmt.Println("aii", aiiVersion)
	fmt.Println("DB:", dbPath)

	info, err := os.Stat(dbPath)
	if err == nil {
		fmt.Printf("  size: %d bytes, modified %s\n", info.Size(), info.ModTime().Format(time.RFC3339))
	} else {
		fmt.Println("  (not yet created — run `aii index`)")
	}

	fmt.Println("Source paths:")
	fmt.Printf("  claude_code  %s/.claude/projects\n", home)
	fmt.Printf("  codex        %s/.codex/sessions (+ history.jsonl)\n", home)
	fmt.Printf("  cursor       %s/Library/Application Support/Cursor/User/{workspaceStorage,globalStorage}/\n", home)
	fmt.Printf("  pi           %s\n", pi.DefaultRoot())
	fmt.Printf("  opencode     %s/opencode*.db\n", opencode.DefaultDataDir())
	fmt.Printf("  gemini       %s\n", strings.Join(gemini.DefaultRoots(), ", "))
	fmt.Printf("  copilot      %s\n", strings.Join(copilot.DefaultUserDirs(), ", "))
	fmt.Printf("  aider        <project>/.aider.chat.history.md (known workspaces + $%s)\n", aider.RootsEnv)
	fmt.Printf("  cline        %s/{sessions,tasks} + VS Code globalStorage/saoudrizwan.claude-dev/tasks\n", cline.DataDir())
	fmt.Printf("  roo_code     VS Code globalStorage/rooveterinaryinc.roo-cline/tasks + %s/.vscode-mock/global-storage/tasks\n", home)

	if err == nil {
		db, err := store.Open(dbPath)
		if err != nil {
			return err
		}
		defer db.Close()
		ss, err := db.Stats()
		if err != nil {
			return err
		}
		fmt.Println("Row counts:")
		for _, s := range ss {
			fmt.Printf("  %-12s  %d sessions, %d messages\n", s.Agent, s.Sessions, s.Messages)
		}
	}

	fmt.Println("Freshness:")
	if stamp, err := os.Stat(stampPath()); err == nil {
		fmt.Printf("  last indexed %s ago\n", humanDuration(time.Since(stamp.ModTime())))
	} else {
		fmt.Println("  never indexed — run `aii index` to build the database")
	}
	if installed, backend := cronInstallStatus(); installed {
		fmt.Printf("  cron: installed (%s)\n", backend)
	} else {
		fmt.Println("  cron: not installed — run `aii cron install` for automatic updates")
	}

	fmt.Println("Sync:")
	if cfg, err := cloudsync.LoadConfig(dataDir()); err == nil {
		fmt.Printf("  remote: %s\n", cfg.Describe())
		fmt.Printf("  repo:   %s\n", cfg.RepoID)
		if info, err := os.Stat(syncStampPath()); err == nil {
			fmt.Printf("  last synced %s ago\n", humanDuration(time.Since(info.ModTime())))
		} else {
			fmt.Println("  never synced — run `aii sync`")
		}
	} else if errors.Is(err, cloudsync.ErrNotConfigured) {
		fmt.Println("  not configured — run `aii sync init` to sync across machines")
	} else {
		fmt.Printf("  config error: %v\n", err)
	}
	return nil
}

// --- helpers -----------------------------------------------------------

// resolveWorkspaceFlag normalizes a --workspace value the same way a user
// would expect: empty stays empty (no filter), absolute paths pass
// through unchanged, and relatives (including ".") resolve against the
// current working directory. Without this, `--workspace .` silently
// matched nothing because the index stores absolute paths.
func resolveWorkspaceFlag(ws string) string {
	ws = strings.TrimSpace(ws)
	if ws == "" {
		return ""
	}
	if filepath.IsAbs(ws) {
		return filepath.Clean(ws)
	}
	abs, err := filepath.Abs(ws)
	if err != nil {
		return ws
	}
	return abs
}

func normalizeAgent(a string) string {
	switch strings.ToLower(a) {
	case "", "all":
		return ""
	case "cc", "claude", "claude_code":
		return "claude_code"
	case "codex":
		return "codex"
	case "cursor":
		return "cursor"
	case "pi":
		return "pi"
	case "opencode", "oc":
		return "opencode"
	case "gemini", "gem":
		return "gemini"
	case "copilot", "cop":
		return "copilot"
	case "aider", "aid":
		return "aider"
	case "cline", "cln":
		return "cline"
	case "roo", "roo_code":
		return "roo_code"
	default:
		return a
	}
}

func shortAgent(a string) string {
	switch a {
	case "claude_code":
		return "cc"
	case "codex":
		return "cdx"
	case "cursor":
		return "cur"
	case "opencode":
		return "oc"
	case "gemini":
		return "gem"
	case "copilot":
		return "cop"
	case "aider":
		return "aid"
	case "cline":
		return "cln"
	case "roo_code":
		return "roo"
	}
	return a
}

// citeDB is the index the current command opened. shortUID uses it to
// print the shortest unambiguous id prefix in cite tokens.
var citeDB *store.DB

func shortUID(uid string) string { return citeDB.CiteUID(uid) }

// parseSessionRef accepts a bare uid (full or any unique prefix) or a cite
// token like "cc/abc12345:42" and returns (uid, ordinal). Ordinal is
// -1 when the ref didn't carry one. The agent prefix is informational
// only — SessionByUIDAny looks up by uid.
func parseSessionRef(ref string) (string, int) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", -1
	}
	if i := strings.Index(ref, "/"); i >= 0 {
		ref = ref[i+1:]
	}
	// opencode prints session ids as ses_<id>; the index stores <id>.
	ref = opencode.SessionUID(ref)
	ordinal := -1
	if i := strings.LastIndex(ref, ":"); i >= 0 {
		if n, err := strconv.Atoi(ref[i+1:]); err == nil {
			ordinal = n
			ref = ref[:i]
		}
	}
	return ref, ordinal
}

func truncate(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len([]rune(s)) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// reorderFlags sorts args so all flags come before positionals, letting
// users write `aii search foo --json` or `aii search --json foo` — Go's
// stdlib flag parser would otherwise stop at the first positional.
// Bool flags (stored in boolFlags) are allowed to stand alone; all other
// known flags consume the next arg. Unknown flags are passed through.
func reorderFlags(in []string) []string {
	boolFlags := map[string]bool{"--json": true, "-json": true, "--full": true, "-full": true,
		"--verbose": true, "-verbose": true, "--last": true, "-last": true,
		"--dry-run": true, "-dry-run": true, "--show-sources": true, "-show-sources": true,
		"--no-redact": true, "-no-redact": true, "--redact-sources": true, "-redact-sources": true,
		"--quiet": true, "-quiet": true,
		"--ended-mid-task": true, "-ended-mid-task": true,
		"--include-active": true, "-include-active": true,
		"--path-style": true, "-path-style": true,
		"--rebind": true, "-rebind": true,
		"--recheck": true, "-recheck": true,
		"--local": true, "-local": true,
		"--yes": true, "-yes": true}
	var flags, rest []string
	for i := 0; i < len(in); i++ {
		a := in[i]
		if a == "--" {
			rest = append(rest, in[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
			// --key=value pattern keeps value; --key value consumes next
			if !strings.Contains(a, "=") && !boolFlags[a] && i+1 < len(in) && !strings.HasPrefix(in[i+1], "-") {
				flags = append(flags, in[i+1])
				i++
			}
			continue
		}
		rest = append(rest, a)
	}
	return append(flags, rest...)
}

func parseSince(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	// 7d, 24h, 30m
	if len(s) > 1 {
		unit := s[len(s)-1]
		if unit == 'd' || unit == 'h' || unit == 'm' || unit == 'w' {
			var n int
			if _, err := fmt.Sscanf(s[:len(s)-1], "%d", &n); err == nil && n > 0 {
				var dur time.Duration
				switch unit {
				case 'm':
					dur = time.Duration(n) * time.Minute
				case 'h':
					dur = time.Duration(n) * time.Hour
				case 'd':
					dur = time.Duration(n) * 24 * time.Hour
				case 'w':
					dur = time.Duration(n) * 7 * 24 * time.Hour
				}
				return time.Now().Add(-dur).Unix(), nil
			}
		}
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.Unix(), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.Unix(), nil
	}
	return 0, fmt.Errorf("invalid --since %q (expected 7d, 2h, or 2026-01-01)", s)
}
