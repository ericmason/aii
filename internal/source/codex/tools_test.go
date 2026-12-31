package codex

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestToolMessages(t *testing.T) {
	longInput := strings.Repeat("a", 1024)
	longOutput := strings.Repeat("b", 4096)
	for _, tc := range []struct {
		name, payload, want string
	}{
		{"function call", `{"type":"function_call","name":"list","arguments":"{}"}`, "[tool_call name=list] {}"},
		{"function result", `{"type":"function_call_output","output":"ready"}`, "[tool_result] ready"},
		{"function blocks", `{"type":"function_call_output","output":[{"type":"input_text","text":"ready"}]}`, "[tool_result] ready"},
		{"custom call", `{"type":"custom_tool_call","name":"inspect","input":"read file"}`, "[tool_call name=inspect] read file"},
		{"custom string", `{"type":"custom_tool_call_output","output":"ok"}`, "[tool_result] ok"},
		{"custom blocks", `{"type":"custom_tool_call_output","output":[{"type":"input_text","text":"one"},{"type":"input_image","image_url":"data:image/png;base64,AA=="},{"type":"input_text","text":"two"}]}`, "[tool_result] one\ntwo"},
		{"image only", `{"type":"custom_tool_call_output","output":[{"type":"input_image","image_url":"data:image/png;base64,AA=="}]}`, ""},
		{"invalid output", `{"type":"custom_tool_call_output","output":{"text":"bad"}}`, ""},
		{"call limit", `{"type":"custom_tool_call","name":"inspect","input":"` + longInput + `extra"}`, "[tool_call name=inspect] " + longInput},
		{"combined limit", `{"type":"custom_tool_call_output","output":[{"type":"input_text","text":"` + longOutput + `"},{"type":"input_text","text":"extra"}]}`, "[tool_result] " + longOutput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var head responseItemHead
			if err := json.Unmarshal([]byte(tc.payload), &head); err != nil {
				t.Fatal(err)
			}
			got, ok := buildMessage(head, []byte(tc.payload), 123)
			if tc.want == "" {
				if ok {
					t.Errorf("unexpected message %q", got.Content)
				}
				return
			}
			if !ok || got.Role != "tool" || got.TS != 123 || got.Content != tc.want {
				t.Errorf("got ok=%v role=%q ts=%d content=%q, want tool at 123 with %q", ok, got.Role, got.TS, got.Content, tc.want)
			}
		})
	}
}
