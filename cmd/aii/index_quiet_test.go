package main

import (
	"bytes"
	"context"
	"log"
	"path/filepath"
	"testing"

	"github.com/ericmason/aii/internal/indexer"
	"github.com/ericmason/aii/internal/source/aider"
	"github.com/ericmason/aii/internal/store"
)

// The scheduler runs `aii index` every five minutes and keeps its output,
// so an agent that isn't installed must not log anything.
func TestIndexLogsNothingForAgentsNotInstalled(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "APPDATA", "LOCALAPPDATA"} {
		t.Setenv(name, home)
	}
	// These point a source at real sessions, wherever HOME is.
	for _, name := range []string{
		"OPENCODE_DB", "PI_CODING_AGENT_SESSION_DIR", "PI_CODING_AGENT_DIR", "GEMINI_CLI_HOME",
		"VSCODE_PORTABLE", "CLINE_DATA_DIR", "CLINE_DIR", aider.RootsEnv,
	} {
		t.Setenv(name, "")
	}
	db, err := store.OpenForIndex(filepath.Join(home, "aii.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sources, err := selectSources("all")
	if err != nil {
		t.Fatal(err)
	}

	var logged bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logged)
	defer log.SetOutput(prev)
	if _, err := indexer.Run(context.Background(), db, sources, indexer.Options{}); err != nil {
		t.Fatal(err)
	}
	if logged.Len() > 0 {
		t.Errorf("index logged:\n%s", logged.String())
	}
}
