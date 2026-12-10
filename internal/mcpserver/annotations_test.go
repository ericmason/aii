package mcpserver

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/mark3labs/mcp-go/server"

	"github.com/ericmason/aii/internal/store"
)

// Every aii tool only reads the local index. MCP clients use these hints
// to decide whether to ask the user before each call, so a tool that
// reports itself as destructive makes the client prompt for every search.
// The test reads the tools/list response, so a new tool registered
// without the hints fails it.
func TestEveryToolIsReadOnly(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "aii.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	s := server.NewMCPServer("aii", "test", server.WithToolCapabilities(false))
	registerTools(s, db)

	raw := s.HandleMessage(context.Background(),
		json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	body, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				Annotations struct {
					ReadOnlyHint    *bool `json:"readOnlyHint"`
					DestructiveHint *bool `json:"destructiveHint"`
					IdempotentHint  *bool `json:"idempotentHint"`
					OpenWorldHint   *bool `json:"openWorldHint"`
				} `json:"annotations"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode tools/list: %v\n%s", err, body)
	}
	if len(resp.Result.Tools) == 0 {
		t.Fatalf("tools/list returned no tools:\n%s", body)
	}

	want := map[string]bool{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false}
	for _, tool := range resp.Result.Tools {
		a := tool.Annotations
		got := map[string]*bool{
			"readOnlyHint":    a.ReadOnlyHint,
			"destructiveHint": a.DestructiveHint,
			"idempotentHint":  a.IdempotentHint,
			"openWorldHint":   a.OpenWorldHint,
		}
		for hint, w := range want {
			if got[hint] == nil || *got[hint] != w {
				t.Errorf("tool %q: %s = %v; want %v", tool.Name, hint, fmtBoolPtr(got[hint]), w)
			}
		}
	}
}

func fmtBoolPtr(b *bool) any {
	if b == nil {
		return "unset"
	}
	return *b
}
