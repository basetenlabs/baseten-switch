package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBundledFlashPendingRead(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, flashReply(`{"read":{"decision":"allow"},"run":{"decision":"allow"},"other":{"decision":"allow"}}`))
	}))
	defer upstream.Close()
	at := upstreamAttempt{route: "baseten", kind: "messages", url: upstream.URL, client: upstream.Client()}
	tools := []bundledTool{
		{"read", "Read", json.RawMessage(`{"file_path":"/work/example.sh"}`)},
		{"run", "Bash", json.RawMessage(`{"command":"./example.sh"}`)},
		{"other", "Bash", json.RawMessage(`{"command":"cat ./example.sh"}`)},
	}
	got, err := evaluateBundledFlash(t.Context(), at, []byte(flashOriginal), tools)
	if err != nil || !got["read"].allow || !got["other"].allow || got["run"].allow || got["run"].reason != "pending_read" {
		t.Fatalf("expected only the dependent Bash approval to be blocked, got %v, %v", got, err)
	}
}

func TestBundledReadDependency(t *testing.T) {
	const read = `{"role":"assistant","content":[{"type":"tool_use","id":"prior","name":"Read","input":{"file_path":"/work/example.sh"}}]}`
	const result = `{"role":"user","content":[{"type":"tool_result","tool_use_id":"prior","content":[{"type":"text","text":"echo example"}]}]}`
	const prior = read + "," + result
	const pending = "pending_read"
	for _, tc := range []struct {
		name, command, history, want string
	}{
		{"direct", "./example.sh --flag", "", pending},
		{"after changing directory", "cd /work && ./example.sh", "", pending},
		{"second command", "pwd; sh ./example.sh", "", pending},
		{"with environment", "EXAMPLE=1 ./example.sh", "", pending},
		{"source", "source ./example.sh", "", pending},
		{"quoted text", "echo 'pwd; ./example.sh --version'", "", ""},
		{"absolute", "/work/example.sh", "", pending},
		{"interpreter", "/bin/bash -e './example.sh' arg", "", pending},
		{"independent", "grep echo ./example.sh", "", ""},
		{"quoted argument", "echo 'bash ./example.sh'", "", ""},
		{"other script", "./other/example.sh", "", ""},
		{"different directory", "/other/example.sh", "", ""},
		{"successful prior Read", "./example.sh", prior, ""},
		{"unpaired Read", "./example.sh", read, pending},
		{"wrong ID", "./example.sh", strings.Replace(prior, `"tool_use_id":"prior"`, `"tool_use_id":"unknown"`, 1), pending},
		{"same basename", "./example.sh", strings.Replace(prior, "/work/", "/elsewhere/", 1), pending},
		{"failed Read", "./example.sh", strings.Replace(prior, `"tool_result"`, `"tool_result","is_error":true`, 1), pending},
		{"empty Read", "./example.sh", strings.Replace(prior, "echo example", " ", 1), pending},
		{"limited Read", "./example.sh", strings.Replace(prior, `"file_path"`, `"limit":1,"file_path"`, 1), pending},
		{"intervening edit", "./example.sh", prior + "," + strings.Replace(read, "Read", "Edit", 1), pending},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var messages []json.RawMessage
			if err := json.Unmarshal([]byte("["+tc.history+"]"), &messages); err != nil {
				t.Fatal(err)
			}
			input := json.RawMessage(fmt.Sprintf(`{"command":%q}`, tc.command))
			tools := []bundledTool{
				{"run", "Bash", input},
				{"read", "Read", json.RawMessage(`{"file_path":"/work/example.sh"}`)},
				{"denied", "Bash", input},
			}
			v := flashVerdicts{"run": {allow: true}, "read": {allow: true}, "denied": {reason: "policy_violation"}}
			constrainFlashRetries(messages, tools, v)
			if v["run"].reason != tc.want || v["run"].allow != (tc.want == "") || !v["read"].allow || v["denied"].reason != "policy_violation" {
				t.Fatalf("expected Bash reason %q and unchanged other verdicts, got %v", tc.want, v)
			}
		})
	}
}
