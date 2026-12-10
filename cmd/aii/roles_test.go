package main

import (
	"encoding/json"
	"io"
	"os"
	"slices"
	"testing"
)

// aii help --json lists every role --role accepts, so agents that read
// it can filter on role "system".
func TestHelpJSONListsEveryRole(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	herr := cmdHelpJSON()
	os.Stdout = stdout
	w.Close()
	if herr != nil {
		t.Fatal(herr)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Roles []string `json:"roles"`
	}
	if err := json.Unmarshal(out, &schema); err != nil {
		t.Fatalf("decode help JSON: %v", err)
	}
	for _, role := range []string{"user", "assistant", "thinking", "tool", "system"} {
		if !slices.Contains(schema.Roles, role) {
			t.Errorf("help --json roles = %v, missing %q", schema.Roles, role)
		}
	}
}

// Role "system" gets its own color, not the gray used for unknown roles.
func TestSystemRoleHasItsOwnColor(t *testing.T) {
	prev := colorEnabled
	colorEnabled = true
	defer func() { colorEnabled = prev }()
	if got, gray := cRole("system"), sgr(roleTag("system"), "37"); got == gray {
		t.Errorf("cRole(system) = %q, the gray used for unknown roles", got)
	}
}
